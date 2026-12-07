import { useEffect, useState } from 'react'
import { initHistory, recordHashChange, type HistoryMove } from './history.ts'
import { parseRoute, REPLACE_EVENT } from './routes.ts'
import type { Route } from './routes.ts'

export interface RouteState {
  route: Route
  /** How the current route was reached; `initial` for the first render or a reload. */
  move: HistoryMove | 'initial'
}

export function useRoute(): RouteState {
  const [state, setState] = useState<RouteState>(() => {
    initHistory()
    return { route: parseRoute(globalThis.location?.hash ?? ''), move: 'initial' }
  })
  useEffect(() => {
    const onHash = () => setState({ route: parseRoute(globalThis.location.hash), move: recordHashChange(false) })
    const onReplace = () => setState({ route: parseRoute(globalThis.location.hash), move: recordHashChange(true) })
    globalThis.addEventListener('hashchange', onHash)
    globalThis.addEventListener(REPLACE_EVENT, onReplace)
    return () => {
      globalThis.removeEventListener('hashchange', onHash)
      globalThis.removeEventListener(REPLACE_EVENT, onReplace)
    }
  }, [])
  return state
}
