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
