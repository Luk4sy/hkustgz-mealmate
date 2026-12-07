import type { StorageLike } from '../../features/storage.ts'

interface Submission {
  clientMessageId: string
  text: string
}

export function browserSessionStorage(): StorageLike | null {
  try {
    return typeof window === 'undefined' ? null : window.sessionStorage
  } catch {
    return null
  }
}

/** Pending admission for the single local-developer principal, scoped to this tab and conversation. */
export function createPendingSubmissions(storage: StorageLike | null) {
  const memory = new Map<string, Submission>()
  const key = (id: string) => `mealmate.v2.local-developer.pending.v1.${id}`

  return {
    get(id: string): Submission | undefined {
      const current = memory.get(id)
      if (current) return current
      try {
        const value = JSON.parse(storage?.getItem(key(id)) ?? 'null') as Partial<Submission> | null
        if (typeof value?.clientMessageId === 'string' && value.clientMessageId.length > 0 &&
          typeof value.text === 'string' && value.text.length > 0) {
          return { clientMessageId: value.clientMessageId, text: value.text }
        }
      } catch {
        // An unavailable tab store only prevents recovery after a full reload.
      }
    },
    set(id: string, submission: Submission) {
      memory.set(id, submission)
      try {
        storage?.setItem(key(id), JSON.stringify(submission))
      } catch {
        // Keep the request available in this tab's running app.
      }
    },
    clear(id: string) {
      memory.delete(id)
      try {
        storage?.removeItem(key(id))
      } catch {
        // A stale ID can only be looked up after reload.
      }
    },
  }
}
