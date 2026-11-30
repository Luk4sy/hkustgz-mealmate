import type { Conversation, ConversationSummary, RunEvent } from '../contracts/agent.ts'
import { entityKey } from '../contracts/domain.ts'
import type { EntityRef } from '../contracts/domain.ts'
import { applyToConversation, interruptOpenRuns, pendingAssistant, titleFrom, userMessage } from './runEvents.ts'

export type LoadStatus = 'idle' | 'loading' | 'ready' | 'error'

export interface ConversationEntry {
  status: 'loading' | 'ready' | 'error' | 'missing'
  data: Conversation | null
  error: string | null
}

export interface ActiveRun {
  clientMessageId: string
  runId: string | null
}

export interface AgentState {
  summaries: ConversationSummary[]
  listStatus: LoadStatus
  listError: string | null
  conversations: Record<string, ConversationEntry>
  /** Entities the user attached for the next message. */
  draftContext: EntityRef[]
  activeRuns: Record<string, ActiveRun>
}

export const initialAgentState: AgentState = {
  summaries: [],
  listStatus: 'idle',
  listError: null,
  conversations: {},
  draftContext: [],
  activeRuns: {},
}

export type AgentAction =
  | { type: 'list/loading' }
  | { type: 'list/loaded'; items: ConversationSummary[] }
  | { type: 'list/failed'; error: string }
  | { type: 'conv/loading'; id: string }
  | { type: 'conv/loaded'; conversation: Conversation }
  | { type: 'conv/failed'; id: string; error: string; missing: boolean }
  | { type: 'conv/created'; summary: ConversationSummary }
  | { type: 'conv/removed'; id: string }
  | { type: 'send/started'; conversationId: string; clientMessageId: string; text: string; context: EntityRef[]; now: string }
  | { type: 'run/event'; conversationId: string; clientMessageId: string; event: RunEvent; now: string }
  | { type: 'send/lost'; conversationId: string; clientMessageId?: string; now: string }
  | { type: 'context/add'; ref: EntityRef }
  | { type: 'context/remove'; key: string }
  | { type: 'context/clear' }

function toSummary(c: Conversation): ConversationSummary {
  return { id: c.id, title: c.title, createdAt: c.createdAt, updatedAt: c.updatedAt, preview: c.preview, demo: c.demo }
}

function upsertSummary(list: ConversationSummary[], item: ConversationSummary): ConversationSummary[] {
  return [item, ...list.filter(s => s.id !== item.id)].sort((a, b) => (b.updatedAt ?? '').localeCompare(a.updatedAt ?? ''))
}

function withConversation(state: AgentState, id: string, fn: (c: Conversation) => Conversation): AgentState {
  const entry = state.conversations[id]
  if (!entry?.data) return state
  const data = fn(entry.data)
  return {
    ...state,
    conversations: { ...state.conversations, [id]: { ...entry, data } },
    summaries: upsertSummary(state.summaries, toSummary(data)),
  }
}

export function agentReducer(state: AgentState, action: AgentAction): AgentState {
  switch (action.type) {
    case 'list/loading':
      return { ...state, listStatus: 'loading', listError: null }
    case 'list/loaded':
      return { ...state, listStatus: 'ready', summaries: action.items }
    case 'list/failed':
      return { ...state, listStatus: 'error', listError: action.error }
    case 'conv/loading': {
      const previous = state.conversations[action.id]
      return { ...state, conversations: { ...state.conversations, [action.id]: { status: 'loading', data: previous?.data ?? null, error: null } } }
    }
    case 'conv/loaded': {
      // A run that is live in this tab is newer than what the server returned.
      if (state.activeRuns[action.conversation.id] && state.conversations[action.conversation.id]?.data) return state
      const { id, liveRun } = action.conversation
      return {
        ...state,
        activeRuns: liveRun ? { ...state.activeRuns, [id]: liveRun } : state.activeRuns,
        conversations: { ...state.conversations, [id]: { status: 'ready', data: action.conversation, error: null } },
      }
    }
    case 'conv/failed':
      return {
        ...state,
        conversations: {
          ...state.conversations,
          [action.id]: { status: action.missing ? 'missing' : 'error', data: state.conversations[action.id]?.data ?? null, error: action.error },
        },
      }
    case 'conv/created':
      return {
        ...state,
        summaries: upsertSummary(state.summaries, action.summary),
        conversations: {
          ...state.conversations,
          [action.summary.id]: { status: 'ready', error: null, data: { ...action.summary, conditions: [], messages: [] } },
        },
      }
    case 'conv/removed': {
      const conversations = { ...state.conversations }
      delete conversations[action.id]
      const activeRuns = { ...state.activeRuns }
      delete activeRuns[action.id]
      return { ...state, conversations, activeRuns, summaries: state.summaries.filter(s => s.id !== action.id) }
    }
    case 'send/started': {
      const next = withConversation(state, action.conversationId, c => ({
        ...c,
        title: c.title || titleFrom(action.text),
        updatedAt: action.now,
        messages: [
          ...c.messages.filter(message => (message.role === 'user' ? message.clientMessageId : message.replyTo) !== action.clientMessageId),
          userMessage(action.clientMessageId, action.text, action.context, action.now),
          pendingAssistant(action.clientMessageId, action.now),
        ],
      }))
      return { ...next, activeRuns: { ...next.activeRuns, [action.conversationId]: { clientMessageId: action.clientMessageId, runId: null } } }
    }
    case 'run/event': {
      const active = state.activeRuns[action.conversationId]
      let next = withConversation(state, action.conversationId, c => applyToConversation(c, action.clientMessageId, action.event, action.now))
      if (active && active.clientMessageId === action.clientMessageId) {
        const { event } = action
        if (event.type === 'run.accepted') {
          next = { ...next, activeRuns: { ...next.activeRuns, [action.conversationId]: { ...active, runId: event.runId } } }
        } else if (event.type === 'run.completed' || event.type === 'run.failed' || event.type === 'run.cancelled') {
          const activeRuns = { ...next.activeRuns }
          delete activeRuns[action.conversationId]
          next = { ...next, activeRuns }
        }
      }
      return next
    }
    case 'send/lost': {
      if (action.clientMessageId && state.activeRuns[action.conversationId]?.clientMessageId !== action.clientMessageId) return state
      const next = withConversation(state, action.conversationId, c => interruptOpenRuns(c, action.now))
      const activeRuns = { ...next.activeRuns }
      delete activeRuns[action.conversationId]
      return { ...next, activeRuns }
    }
    case 'context/add':
      if (state.draftContext.some(r => entityKey(r) === entityKey(action.ref))) return state
      return { ...state, draftContext: [...state.draftContext, action.ref].slice(-4) }
    case 'context/remove':
      return { ...state, draftContext: state.draftContext.filter(r => entityKey(r) !== action.key) }
    case 'context/clear':
      return { ...state, draftContext: [] }
  }
}
