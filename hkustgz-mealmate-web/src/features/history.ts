import type { Message } from '../types/api.ts'

export function mergeMessages(current: Message[], incoming: Message[]): Message[] {
  const merged: Message[] = []
  const indexById = new Map<string, number>()
  for (const message of current) {
    if (indexById.has(message.message_id)) {
      merged[indexById.get(message.message_id) as number] = message
      continue
    }
    indexById.set(message.message_id, merged.length)
    merged.push(message)
  }
  for (const message of incoming) {
    const index = indexById.get(message.message_id)
    if (index !== undefined) {
      merged[index] = message
    } else {
      indexById.set(message.message_id, merged.length)
      merged.push(message)
    }
  }
  return merged
}

export function hasLiveTurn(messages: Message[], clientMessageId: string): boolean {
  return messages.some((message) => message.client_message_id === clientMessageId)
}

export function findRetrySource(messages: readonly Message[], failed: Message): Message | undefined {
  if (failed.role !== 'assistant' || failed.status !== 'failed' || !failed.error?.retryable || failed.unreadable) return
  const users = messages.filter((message) => message.role === 'user')
  const sameRequest = failed.request_id ? users.filter((message) => message.request_id === failed.request_id) : []
  const candidates = sameRequest.length > 0 ? sameRequest : users.filter((message) =>
    failed.client_message_id && message.client_message_id === failed.client_message_id,
  )
  if (candidates.length !== 1) return
  const [source] = candidates
  if (failed.request_id && source.request_id && source.request_id !== failed.request_id) return
  // An unknown reference must not be retried as a plain message (AF-R04).
  if (source.unreadable || source.card_ref_unknown || !source.text.trim()) return
  return source
}
