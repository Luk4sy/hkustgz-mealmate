import type { AssistantMessage, Conversation, RunEvent, UserMessage } from '../contracts/agent.ts'
import { isTerminal } from '../contracts/agent.ts'
import type { EntityRef } from '../contracts/domain.ts'

export function pendingAssistant(replyTo: string, now: string): AssistantMessage {
  return {
    role: 'assistant',
    id: `pending:${replyTo}`,
    replyTo,
    createdAt: now,
    run: { id: null, status: 'queued', stage: null, activities: [], error: null, startedAt: now, finishedAt: null },
    text: '',
    blocks: [],
    suggestions: [],
  }
}

export function userMessage(clientMessageId: string, text: string, context: EntityRef[], now: string): UserMessage {
  return { role: 'user', id: `pending:${clientMessageId}`, clientMessageId, createdAt: now, text, context }
}

/**
 * Applies one run event to the assistant message. Events after a terminal
 * state are ignored, so a late delta can never revive a cancelled run.
 */
export function applyRunEvent(message: AssistantMessage, event: RunEvent, now: string): AssistantMessage {
  if (isTerminal(message.run.status)) return message
  const run = { ...message.run }
  if (run.status === 'queued') run.status = 'running'
  switch (event.type) {
    case 'run.accepted':
      return { ...message, id: event.assistantMessageId, run: { ...run, id: event.runId } }
    case 'run.stage':
      return { ...message, run: { ...run, stage: event.stage } }
    case 'tool.started':
      return { ...message, run: { ...run, activities: [...run.activities.filter(a => a.id !== event.activity.id), event.activity] } }
    case 'tool.finished':
      return {
        ...message,
        run: {
          ...run,
          activities: run.activities.map(a => a.id === event.id ? { ...a, status: event.status, detail: event.detail ?? a.detail } : a),
        },
      }
    case 'text.delta':
      return { ...message, run, text: message.text + event.text }
    case 'run.result':
      return { ...message, id: event.messageId, run, text: event.text, blocks: event.blocks }
    case 'block':
      return { ...message, run, blocks: [...message.blocks, event.block] }
    case 'suggestions':
      return { ...message, run, suggestions: event.items }
    case 'conditions':
    case 'title':
      return { ...message, run }
    case 'run.completed':
      return { ...message, run: { ...settle(run), status: 'completed', finishedAt: now } }
    case 'run.failed':
      return { ...message, run: { ...settle(run, 'failed'), status: 'failed', error: event.error, finishedAt: now } }
    case 'run.cancelled':
      return { ...message, run: { ...settle(run, 'failed'), status: 'cancelled', finishedAt: now } }
  }
}

/** Running activities are closed when the run ends so no spinner is left behind. */
function settle(run: AssistantMessage['run'], open: 'done' | 'failed' = 'done'): AssistantMessage['run'] {
  return { ...run, activities: run.activities.map(a => a.status === 'running' ? { ...a, status: open } : a) }
}

/** Applies an event at conversation level: messages, conditions and title. */
export function applyToConversation(conversation: Conversation, replyTo: string, event: RunEvent, now: string): Conversation {
  let next = conversation
  if (event.type === 'conditions') next = { ...next, conditions: event.conditions }
  if (event.type === 'title') next = { ...next, title: event.title }
  if (event.type === 'run.accepted') {
    next = {
      ...next,
      messages: next.messages.map(m => m.role === 'user' && m.clientMessageId === replyTo ? { ...m, id: event.userMessageId } : m),
    }
  }
  const messages = next.messages.map(m => m.role === 'assistant' && m.replyTo === replyTo ? applyRunEvent(m, event, now) : m)
  const assistant = messages.find((m): m is AssistantMessage => m.role === 'assistant' && m.replyTo === replyTo)
  const preview = assistant && assistant.text ? firstLine(assistant.text) : next.preview
  return { ...next, messages, preview, updatedAt: now }
}

/** Marks any run that was still open as interrupted, e.g. after a lost connection. */
export function interruptOpenRuns(conversation: Conversation, now: string): Conversation {
  return {
    ...conversation,
    messages: conversation.messages.map(m => m.role === 'assistant' && !isTerminal(m.run.status)
      ? { ...m, run: { ...settle(m.run, 'failed'), status: 'interrupted', finishedAt: now } }
      : m),
  }
}

export function firstLine(text: string, max = 48): string {
  const line = text.split('\n').find(l => l.trim() !== '')?.trim() ?? ''
  return line.length > max ? `${line.slice(0, max - 1)}…` : line
}

export function titleFrom(text: string): string {
  return firstLine(text, 24) || '新对话'
}
