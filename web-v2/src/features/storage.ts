export interface StorageLike {
  getItem(key: string): string | null
  setItem(key: string, value: string): void
  removeItem(key: string): void
}

export class StorageError extends Error {
  constructor(message = '浏览器本地存储不可用') {
    super(message)
    this.name = 'StorageError'
  }
}

const PROBE_KEY = 'mealmate.v1.storage-probe'

export function getBrowserStorage(): StorageLike | null {
  if (typeof window === 'undefined') return null
  try {
    const storage = window.localStorage
    // A full store can still restore sessions. Each write handles its own failure.
    storage.getItem(PROBE_KEY)
    return storage
  } catch {
    return null
  }
}

export function setItemOrThrow(storage: StorageLike, key: string, value: string): void {
  try {
    storage.setItem(key, value)
  } catch {
    throw new StorageError('无法保存本地记录，请检查浏览器存储空间或隐私设置')
  }
}

export function removeItemQuietly(storage: StorageLike, key: string): void {
  try {
    storage.removeItem(key)
  } catch {
    // Removing a best-effort key must not break the page.
  }
}
