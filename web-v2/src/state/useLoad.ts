import { useCallback, useEffect, useState } from 'react'

export type Load<T> =
  | { status: 'loading'; data: T | null; error: null }
  | { status: 'ready'; data: T; error: null }
  | { status: 'error'; data: T | null; error: unknown }

/** Runs `fn` whenever `key` changes; aborts the previous call. */
export function useLoad<T>(fn: (signal: AbortSignal) => Promise<T>, key: string): Load<T> & { reload: () => void } {
  const [state, setState] = useState<Load<T>>({ status: 'loading', data: null, error: null })
  const [attempt, setAttempt] = useState(0)
  useEffect(() => {
    const controller = new AbortController()
    setState(s => ({ status: 'loading', data: s.data, error: null }))
    fn(controller.signal)
      .then(data => { if (!controller.signal.aborted) setState({ status: 'ready', data, error: null }) })
      .catch(error => { if (!controller.signal.aborted) setState(s => ({ status: 'error', data: s.data, error })) })
    return () => controller.abort()
    // `fn` is recreated each render; `key` captures its inputs.
  }, [key, attempt])
  const reload = useCallback(() => setAttempt(n => n + 1), [])
  return { ...state, reload }
}

export function errorText(error: unknown): string {
  return error instanceof Error && error.message ? error.message : String(error)
}
