import type { AssistantMessage, Conversation, ConversationSummary, RunEvent } from '../../contracts/agent.ts'
import type { Locale } from '../../contracts/domain.ts'
import { applyToConversation, pendingAssistant, userMessage } from '../../state/runEvents.ts'
import { NotFoundError } from '../types.ts'
import type { AgentAdapter } from '../types.ts'
import { planRun } from './script.ts'
import { abortError, wait } from './wait.ts'

export interface DemoStore {
  load(): Conversation[]
  save(items: Conversation[]): void
}

export const memoryStore = (): DemoStore => {
  let items: Conversation[] = []
  return { load: () => items, save: (next) => { items = next } }
}

const STORE_KEY = 'mealmate.v2.demo.conversations'

/** Browser storage for demo conversations only. Failures fall back to memory. */
export function browserStore(): DemoStore {
  const fallback = memoryStore()
  return {
    load() {
      try {
        const raw = globalThis.localStorage?.getItem(STORE_KEY)
        if (!raw) return fallback.load()
        const parsed = JSON.parse(raw) as Conversation[]
        return Array.isArray(parsed) ? parsed : fallback.load()
      } catch {
        return fallback.load()
      }
    },
    save(items) {
      fallback.save(items)
      try { globalThis.localStorage?.setItem(STORE_KEY, JSON.stringify(items.slice(0, 30))) } catch { /* demo only */ }
    },
  }
}

function summary(c: Conversation): ConversationSummary {
  return { id: c.id, title: c.title, createdAt: c.createdAt, updatedAt: c.updatedAt, preview: c.preview, demo: c.demo }
}

let counter = 0
function nextId(prefix: string): string {
  counter += 1
  const random = globalThis.crypto?.randomUUID?.().slice(0, 8) ?? Math.random().toString(36).slice(2, 10)
  return `${prefix}_${random}${counter}`
}

export interface DemoAgentOptions {
  store?: DemoStore
  /** Multiplies every scripted delay. 0 runs instantly (tests). */
  speed?: number
  locale?: () => Locale
  now?: () => string
}

/**
 * In-browser demo of the agent API. It behaves like a server: a run keeps
 * going when the subscriber disconnects, and only `cancelRun` stops it.
 */
export function createDemoAgent(options: DemoAgentOptions = {}): AgentAdapter {
  const store = options.store ?? browserStore()
  const speed = options.speed ?? 1
  const locale = options.locale ?? (() => 'zh')
  const now = options.now ?? (() => new Date().toISOString())
  let conversations: Conversation[] = store.load()
  const cancellers = new Map<string, AbortController>()

  const persist = () => store.save(conversations)
  const find = (id: string) => conversations.find(c => c.id === id)
  const update = (id: string, fn: (c: Conversation) => Conversation) => {
    conversations = conversations.map(c => c.id === id ? fn(c) : c)
    persist()
  }

  return {
    async listConversations(signal) {
      await wait(60 * speed, signal)
      return [...conversations].sort((a, b) => (b.updatedAt ?? '').localeCompare(a.updatedAt ?? '')).map(summary)
    },
    async getConversation(id, signal) {
      await wait(80 * speed, signal)
      const c = find(id)
      if (!c) throw new NotFoundError(`conversation ${id}`)
      return structuredClone(c)
    },
    async createConversation(signal) {
      await wait(60 * speed, signal)
      const stamp = now()
      const c: Conversation = {
        id: nextId('conv'), title: '', createdAt: stamp, updatedAt: stamp, preview: null, demo: true, conditions: [], messages: [],
      }
      conversations = [c, ...conversations]
      persist()
      return summary(c)
    },
    async deleteConversation(id) {
      cancellers.get(id)?.abort()
      conversations = conversations.filter(c => c.id !== id)
      persist()
    },
    async cancelRun(conversationId, runId) {
      const controller = cancellers.get(`${conversationId}:${runId}`)
      if (controller) controller.abort()
    },
    async sendMessage(input, onEvent, signal) {
      const conversation = find(input.conversationId)
      if (!conversation) throw new NotFoundError(`conversation ${input.conversationId}`)
      if (signal?.aborted) throw abortError()
      const stamp = now()
      const assistants = conversation.messages.filter((m): m is AssistantMessage => m.role === 'assistant')
      const dishBlocks = assistants.flatMap(m => m.blocks).filter(b => b.type === 'dishes')
      const ids = { runId: nextId('run'), userMessageId: nextId('msg'), assistantMessageId: nextId('msg') }
      const steps = planRun({
        text: input.text,
        context: input.context,
        conditions: conversation.conditions,
        shownDishIds: dishBlocks.flatMap(b => b.items.map(i => i.dish.id)),
        lastDishIds: dishBlocks.at(-1)?.items.map(i => i.dish.id) ?? [],
        batch: dishBlocks.length,
        firstMessage: conversation.messages.length === 0,
        locale: locale(),
      }, ids)

      update(input.conversationId, c => ({
        ...c,
        messages: [
          ...c.messages,
          userMessage(input.clientMessageId, input.text, input.context, stamp),
          pendingAssistant(input.clientMessageId, stamp),
        ],
      }))

      const cancel = new AbortController()
      const key = `${input.conversationId}:${ids.runId}`
      cancellers.set(key, cancel)
      let listening = !signal?.aborted
      signal?.addEventListener('abort', () => { listening = false }, { once: true })
      const emit = (event: RunEvent) => {
        if (find(input.conversationId)) update(input.conversationId, c => applyToConversation(c, input.clientMessageId, event, now()))
        if (listening) onEvent(event)
      }

      try {
        for (const step of steps) {
          await wait(step.delayMs * speed, cancel.signal)
          emit(step.event)
        }
      } catch {
        emit({ type: 'run.cancelled' })
      } finally {
        cancellers.delete(key)
      }
    },
  }
}
