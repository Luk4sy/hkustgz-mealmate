export function createClientMessageId(): string {
  const cryptoObject = globalThis.crypto
  if (cryptoObject && typeof cryptoObject.randomUUID === 'function') {
    return `cm_${cryptoObject.randomUUID()}`
  }
  const random = Math.random().toString(36).slice(2, 12)
  return `cm_${Date.now().toString(36)}_${random}`
}
