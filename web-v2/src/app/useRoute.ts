import { useEffect, useState } from 'react'
import { parseRoute } from './routes.ts'
import type { Route } from './routes.ts'

export function useRoute(): Route {
  const [route, setRoute] = useState<Route>(() => parseRoute(globalThis.location?.hash ?? ''))
  useEffect(() => {
    const onChange = () => setRoute(parseRoute(globalThis.location.hash))
    globalThis.addEventListener('hashchange', onChange)
    return () => globalThis.removeEventListener('hashchange', onChange)
  }, [])
  return route
}
