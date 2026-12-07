import { NotFoundError, type AgentAdapter } from '../types.ts'
import type { AssistantMessage, ChatMessage, ConversationSummary, RunError, RunEvent, RunStage, UserMessage } from '../../contracts/agent.ts'
import type { Locale } from '../../contracts/domain.ts'
import { ApiError, HttpClient, NetworkError, ProtocolError, isAbortError } from '../../services/http.ts'
import type { createPendingSubmissions } from './v2Pending.ts'
import { readSseEvents } from '../../services/sse.ts'
import { asArray, asObject, nullableString, readRecommendation, requiredString, type JsonObject } from './v2Results.ts'

const conversationsPath = '/api/v2/conversations'
const conversationPath = (id: string) => `${conversationsPath}/${encodeURIComponent(id)}`
const runPath = (id: string) => `/api/v2/runs/${encodeURIComponent(id)}`
const firstInput = (runId: string) => `${runId}-1`
const terminalStatuses = ['completed', 'failed', 'cancelled'] as const
type Status = 'running' | typeof terminalStatuses[number]
type EventSink = (event: RunEvent) => void

interface Snapshot {
  id: string
  status: Status
  data: JsonObject
}

function readStatus(value: unknown): Status {
  if (value === 'running' || value === 'completed' || value === 'failed' || value === 'cancelled') return value
  throw new ProtocolError()
}

function readSummary(data: JsonObject): ConversationSummary {
  return {
    id: requiredString(data.id),
    title: typeof data.title === 'string' ? data.title : '',
    createdAt: null,
    updatedAt: null,
    preview: null,
    demo: false,
  }
}

function readSnapshot(value: unknown, conversationId: string, expectedRunId?: string): Snapshot {
  const data = asObject(value)
  const id = requiredString(data.run_id)
  if (data.conversation_id !== conversationId || (expectedRunId && id !== expectedRunId)) throw new ProtocolError()
  return { id, status: readStatus(data.status), data }
}

function readRunError(data: JsonObject, locale: Locale): RunError {
  return {
    code: nullableString(data.code ?? data.error_code) ?? 'run_failed',
    message: nullableString(data.message) ?? (locale === 'en' ? 'MealMate could not complete this reply.' : 'MealMate 未能完成这次回答。'),
    retryable: data.retryable === true,
  }
}

function readResult(data: JsonObject, source: 'event' | 'snapshot' | 'history'): Extract<RunEvent, { type: 'run.result' }> {
  const recommendation = source === 'event' && data.schema_version ? data : data.recommendation_result
  const result = recommendation == null
    ? { text: requiredString(data.text), blocks: [] }
    : readRecommendation(recommendation)
  return { type: 'run.result', messageId: requiredString(source === 'history' ? data.id : data.message_id), ...result }
}

function assistant(replyTo: string, snapshot: Snapshot, locale: Locale): AssistantMessage {
  const { id, status, data } = snapshot
  const result = status === 'completed' ? readResult(data, 'snapshot') : null
  return {
    role: 'assistant',
    id: result?.messageId ?? `assistant:${id}`,
    replyTo,
    createdAt: null,
    run: { id, status, stage: null, activities: [], error: status === 'failed' ? readRunError(data, locale) : null, startedAt: null, finishedAt: null },
    text: result?.text ?? '',
    blocks: result?.blocks ?? [],
    suggestions: [],
  }
}

function historyUser(id: string, clientMessageId: string, text: string): UserMessage {
  return { role: 'user', id, clientMessageId, createdAt: null, text, context: [] }
}

function readMessages(value: unknown): ChatMessage[] {
  return asArray(asObject(value).messages).map(entry => {
    const data = asObject(entry)
    const id = requiredString(data.id)
    const runId = requiredString(data.run_id)
    if (data.role === 'user') {
      return historyUser(id, id, requiredString(data.text))
    }
    if (data.role !== 'assistant') throw new ProtocolError()
    const result = readResult(data, 'history')
    return {
      role: 'assistant', id, replyTo: firstInput(runId), createdAt: null,
      run: { id: runId, status: 'completed', stage: null, activities: [], error: null, startedAt: null, finishedAt: null },
      text: result.text, blocks: result.blocks, suggestions: [],
    }
  })
}

function terminal(status: typeof terminalStatuses[number], onEvent: EventSink, error: RunError): void {
  if (status === 'completed') onEvent({ type: 'run.completed' })
  if (status === 'cancelled') onEvent({ type: 'run.cancelled' })
  if (status === 'failed') onEvent({ type: 'run.failed', error })
}

function settle(snapshot: Snapshot, onEvent: EventSink, locale: Locale): boolean {
  const { status, data } = snapshot
  if (status === 'running') return false
  if (status === 'completed') onEvent(readResult(data, 'snapshot'))
  terminal(status, onEvent, readRunError(data, locale))
  return true
}

function accept(id: string, onEvent: EventSink): void {
  onEvent({ type: 'run.accepted', runId: id, userMessageId: firstInput(id), assistantMessageId: `assistant:${id}` })
}

const publicToolStages = {
  search_foods: 'searching',
  search_restaurants: 'searching',
  get_restaurant_menu: 'searching',
  get_dish_details: 'checking',
  finish: 'checking',
} as const

export function createV2Agent(
  http: HttpClient,
  locale: () => Locale,
  pending: ReturnType<typeof createPendingSubmissions>,
): Pick<AgentAdapter, 'listConversations' | 'getConversation' | 'createConversation' | 'sendMessage' | 'cancelRun' | 'resumeRun'> {
  const snapshot = (conversationId: string, id: string, signal?: AbortSignal) =>
    http.json(runPath(id), { signal }, value => readSnapshot(value, conversationId, id))
  const locate = (conversationId: string, clientMessageId: string, signal?: AbortSignal) =>
    http.json(`${conversationPath(conversationId)}/requests/${encodeURIComponent(clientMessageId)}`, { signal }, value => readSnapshot(value, conversationId))


  async function subscribe(conversationId: string, id: string, onEvent: EventSink, signal?: AbortSignal): Promise<void> {
    let cursor = 0
    let streamError: RunError | undefined
    let hasResult = false
    let currentStage: RunStage | null = null

    // Resume a bounded number of times, each time checking committed state before the next subscription.
    for (let attempt = 0; attempt < 3; attempt++) {
      try {
        const response = await http.request(`${runPath(id)}/events`, {
          signal,
          accept: 'text/event-stream',
          headers: cursor > 0 ? { 'Last-Event-ID': String(cursor) } : undefined,
        })
        if (!response.body || !response.headers.get('content-type')?.startsWith('text/event-stream')) throw new ProtocolError()
        for await (const frame of readSseEvents(response.body, signal)) {
          const data = asObject(JSON.parse(frame.data))
          const seq = data.seq
          if (data.run_id !== id || data.conversation_id !== conversationId ||
            typeof seq !== 'number' || !Number.isSafeInteger(seq) || seq <= 0 || frame.id !== String(seq)) throw new ProtocolError()
          if (seq <= cursor) continue
          if (seq !== cursor + 1) throw new ProtocolError()
          const tool = data.tool as keyof typeof publicToolStages
          const publicStage: RunStage | null = frame.event === 'progress' && data.stage === 'model_request' && !currentStage
            ? 'understanding'
            : frame.event === 'tool_activity' && data.state === 'executed' && Object.hasOwn(publicToolStages, tool)
              ? publicToolStages[tool] : null
          if (publicStage && publicStage !== currentStage) {
            onEvent({ type: 'run.stage', stage: publicStage })
            currentStage = publicStage
          }
          if (frame.event === 'result') {
            onEvent({ type: 'run.stage', stage: 'composing' })
            onEvent(readResult(data, 'event'))
            hasResult = true
          }
          if (frame.event === 'error') streamError = readRunError(data, locale())
          if (frame.event === 'done') {
            const status = readStatus(data.status)
            if (status === 'running' || (status === 'completed' && !hasResult)) break
            terminal(status, onEvent, streamError ?? readRunError(data, locale()))
            return
          }
          cursor = seq
        }
      } catch (error) {
        if (isAbortError(error) || signal?.aborted) throw error
      }

      const current = await snapshot(conversationId, id, signal)
      if (settle(current, onEvent, locale())) return
    }
    throw new NetworkError()
  }

  return {
    async listConversations(signal) {
      return http.json(conversationsPath, { signal }, value => asArray(asObject(value).conversations).map(entry => readSummary(asObject(entry))))
    },
    async getConversation(id, signal) {
      const path = conversationPath(id)
      try {
        const [detail, messages] = await Promise.all([
          http.json(path, { signal }, asObject),
          http.json(`${path}/messages`, { signal }, readMessages),
        ])
        const summary = readSummary(detail)
        const unconfirmed = pending.get(id)
        let located: Snapshot | undefined
        if (unconfirmed) {
          try {
            located = await locate(id, unconfirmed.clientMessageId, signal)
            pending.clear(id)
            const userId = firstInput(located.id)
            if (!messages.some(message => message.id === userId)) {
              messages.push(historyUser(userId, userId, unconfirmed.text))
            }
          } catch (error) {
            if (signal?.aborted || isAbortError(error)) throw error
          }
        }
        const summaryRun = nullableString(detail.latest_run_id)
        const latestRun = located && !messages.some(message => message.role === 'assistant' && message.run.id === located.id)
          ? located.id
          : summaryRun
        let liveRun: { runId: string; clientMessageId: string } | undefined
        if (latestRun && !messages.some(m => m.role === 'assistant' && m.run.id === latestRun)) {
          const current = located?.id === latestRun ? located : await snapshot(id, latestRun, signal)
          const clientMessageId = firstInput(latestRun)
          messages.push(assistant(clientMessageId, current, locale()))
          if (current.status === 'running') liveRun = { runId: latestRun, clientMessageId }
        }
        if (unconfirmed && !located) {
          const { clientMessageId, text } = unconfirmed
          messages.push(historyUser(`pending:${clientMessageId}`, clientMessageId, text), {
            role: 'assistant', id: `assistant:${clientMessageId}`, replyTo: clientMessageId, createdAt: null,
            run: { id: null, status: 'interrupted', stage: null, activities: [], error: null, startedAt: null, finishedAt: null },
            text: '', blocks: [], suggestions: [],
          })
        }
        return { ...summary, messages, conditions: [], ...(liveRun && { liveRun }) }
      } catch (error) {
        if (error instanceof ApiError && error.status === 404) throw new NotFoundError()
        throw error
      }
    },
    createConversation(signal) {
      return http.json(conversationsPath, { method: 'POST', signal }, value => readSummary(asObject(value)))
    },
    async sendMessage(input, onEvent, signal) {
      const path = conversationPath(input.conversationId)
      let id: string
      pending.set(input.conversationId, { clientMessageId: input.clientMessageId, text: input.text })
      try {
        id = await http.json(`${path}/runs`, {
          method: 'POST', signal, body: { client_message_id: input.clientMessageId, text: input.text },
        }, value => requiredString(asObject(value).run_id))
      } catch (error) {
        if (signal?.aborted || isAbortError(error)) throw error
        if (error instanceof ApiError && error.status < 500) {
          pending.clear(input.conversationId)
          onEvent({ type: 'run.failed', error: { code: error.code, message: error.message, retryable: false } })
          return
        }
        // The POST may have committed. Look it up with the very same client ID.
        const current = await locate(input.conversationId, input.clientMessageId, signal)
        pending.clear(input.conversationId)
        id = current.id
        accept(id, onEvent)
        if (settle(current, onEvent, locale())) return
        return subscribe(input.conversationId, id, onEvent, signal)
      }
      pending.clear(input.conversationId)
      accept(id, onEvent)
      return subscribe(input.conversationId, id, onEvent, signal)
    },
    resumeRun(conversationId, id, onEvent, signal) {
      return subscribe(conversationId, id, onEvent, signal)
    },
    async cancelRun(conversationId, id) {
      await http.json(runPath(id) + '/cancel', { method: 'POST', body: {} }, value => readSnapshot(value, conversationId, id))
    },
  }
}
