import { ProtocolError, isAbortError } from './http.ts'
import type { HttpClient } from './http.ts'
import { parseChatError, parseChatResult, parseTurn } from './contracts.ts'
import { readSseEvents } from './sse.ts'
import type { CardRef, ChatError, ChatResult, Turn } from '../types/api.ts'

export interface Accepted {
  request_id: string
  user_message_id: string
  assistant_message_id: string
}

export interface ChatStreamHandlers {
  onAccepted?: (accepted: Accepted) => void
  onProgress?: (text: string) => void
  onTextDelta?: (text: string) => void
  onResult?: (result: ChatResult) => void
  onError?: (error: ChatError) => void
  onDone?: (status: 'completed' | 'failed') => void
}

export interface ChatSseOutcome {
  transport: 'sse'
  accepted: Accepted | null
  result: ChatResult | null
  error: ChatError | null
  doneStatus: 'completed' | 'failed' | null
  needsRecovery: boolean
  interrupted: boolean
  protocolIssue: string | null
}

export interface ChatJsonOutcome {
  transport: 'json'
  turn: Turn
}

export type ChatSubmitOutcome = ChatSseOutcome | ChatJsonOutcome

function parseAccepted(value: unknown): Accepted {
  if (typeof value !== 'object' || value === null) {
    throw new ProtocolError('accepted 事件格式不正确')
  }
  const obj = value as Record<string, unknown>
  if (typeof obj.request_id !== 'string'
    || typeof obj.user_message_id !== 'string'
    || typeof obj.assistant_message_id !== 'string') {
    throw new ProtocolError('accepted 事件字段不完整')
  }
  return {
    request_id: obj.request_id,
    user_message_id: obj.user_message_id,
    assistant_message_id: obj.assistant_message_id,
  }
}

function parseEventText(value: unknown, eventName: string): string {
  if (typeof value === 'object' && value !== null) {
    const text = (value as Record<string, unknown>).text
    if (typeof text === 'string') return text
  }
  throw new ProtocolError(`${eventName} 事件缺少 text`)
}

function parseDone(value: unknown): 'completed' | 'failed' {
  if (typeof value !== 'object' || value === null) {
    throw new ProtocolError('done 事件格式不正确')
  }
  const status = (value as Record<string, unknown>).status
  if (status !== 'completed' && status !== 'failed') {
    throw new ProtocolError('done 事件状态不正确')
  }
  return status
}

function parseEventData(data: string): unknown {
  try {
    return JSON.parse(data) as unknown
  } catch {
    throw new ProtocolError('事件数据不是合法 JSON')
  }
}

export async function submitChatMessage(options: {
  http: HttpClient
  token: string
  conversationId: string
  clientMessageId: string
  text: string
  cardRef?: CardRef
  signal?: AbortSignal
  handlers?: ChatStreamHandlers
}): Promise<ChatSubmitOutcome> {
  const { http, token, conversationId, clientMessageId, text, signal, handlers } = options
  const response = await http.request(
    `/api/v1/conversations/${encodeURIComponent(conversationId)}/messages`,
    {
      method: 'POST',
      token,
      body: { client_message_id: clientMessageId, text, card_ref: options.cardRef },
      signal,
      accept: 'text/event-stream, application/json',
    },
  )

  const contentType = (response.headers.get('content-type') ?? '').toLowerCase()
  if (contentType.includes('application/json')) {
    const turn = parseTurn(await response.json())
    return { transport: 'json', turn }
  }
  if (!contentType.includes('text/event-stream')) {
    throw new ProtocolError('消息接口返回了未知的 Content-Type')
  }
  if (!response.body) {
    throw new ProtocolError('事件流为空')
  }

  const outcome: ChatSseOutcome = {
    transport: 'sse',
    accepted: null,
    result: null,
    error: null,
    doneStatus: null,
    needsRecovery: false,
    interrupted: false,
    protocolIssue: null,
  }

  try {
    for await (const event of readSseEvents(response.body, signal)) {
      if (event.event === 'accepted') {
        const accepted = parseAccepted(parseEventData(event.data))
        outcome.accepted = accepted
        handlers?.onAccepted?.(accepted)
      } else if (event.event === 'progress') {
        const progress = parseEventText(parseEventData(event.data), 'progress')
        handlers?.onProgress?.(progress)
      } else if (event.event === 'text_delta') {
        const delta = parseEventText(parseEventData(event.data), 'text_delta')
        handlers?.onTextDelta?.(delta)
      } else if (event.event === 'result') {
        if (outcome.result !== null) continue
        const result = parseChatResult(parseEventData(event.data))
        outcome.result = result
        handlers?.onResult?.(result)
      } else if (event.event === 'error') {
        const error = parseChatError(parseEventData(event.data))
        outcome.error = error
        handlers?.onError?.(error)
      } else if (event.event === 'done') {
        const status = parseDone(parseEventData(event.data))
        if (outcome.doneStatus !== null) {
          outcome.protocolIssue = '收到重复的结束事件'
          continue
        }
        outcome.doneStatus = status
        handlers?.onDone?.(status)
      }
    }
  } catch (error) {
    if (isAbortError(error)) throw error
    outcome.interrupted = true
    outcome.needsRecovery = true
    outcome.protocolIssue = error instanceof Error ? error.message : '事件流读取中断'
    return outcome
  }

  if (outcome.doneStatus === null) {
    outcome.needsRecovery = true
    outcome.protocolIssue = outcome.protocolIssue ?? '事件流未收到结束事件'
  } else if (outcome.doneStatus === 'completed') {
    if (outcome.result === null) {
      outcome.needsRecovery = true
      outcome.protocolIssue = outcome.protocolIssue ?? '完成事件缺少结果'
    } else {
      outcome.needsRecovery = false
    }
  } else if (outcome.doneStatus === 'failed') {
    if (outcome.error === null) {
      outcome.needsRecovery = true
      outcome.protocolIssue = outcome.protocolIssue ?? '失败事件缺少错误信息'
    } else {
      outcome.needsRecovery = false
    }
  }

  return outcome
}
