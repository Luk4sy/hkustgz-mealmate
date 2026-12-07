import { createContext, useCallback, useContext, useEffect, useMemo, useReducer, useRef } from 'react'
import type { MealMateAdapter } from '../adapters/types.ts'
import { NotFoundError } from '../adapters/types.ts'
import type { RunEvent } from '../contracts/agent.ts'
import type { EntityRef } from '../contracts/domain.ts'
import { createClientMessageId } from '../features/ids.ts'
import { agentReducer, initialAgentState } from './agentStore.ts'
import type { AgentState } from './agentStore.ts'

export const MAX_MESSAGE_LENGTH = 2000

interface AgentActions {
  refreshList(): void
  loadConversation(id: string): void
  /** Creates a conversation, sends the first message and returns its id. */
  startConversation(text: string, context: EntityRef[]): Promise<string>
  /** Creates an empty conversation and returns its id. */
  createConversation(): Promise<string>
  send(conversationId: string, text: string, context: EntityRef[], retryId?: string): void
  cancel(conversationId: string): Promise<void>
  remove(conversationId: string): Promise<void>
  addContext(ref: EntityRef): void
  removeContext(key: string): void
  clearContext(): void
}

interface AgentContextValue {
  adapter: MealMateAdapter
  state: AgentState
  actions: AgentActions
}

const AgentContext = createContext<AgentContextValue | null>(null)

function message(error: unknown): string {
  return error instanceof Error && error.message ? error.message : String(error)
}

export function AgentProvider({ adapter, children }: { adapter: MealMateAdapter; children: React.ReactNode }): React.JSX.Element {
  const [state, dispatch] = useReducer(agentReducer, initialAgentState)
  const stateRef = useRef(state)
  stateRef.current = state
  const loading = useRef(new Set<string>())
  const subscriptions = useRef(new Map<string, AbortController>())

  useEffect(() => {
    const subs = subscriptions.current
    return () => { for (const controller of subs.values()) controller.abort() }
  }, [])

  const refreshList = useCallback(() => {
    dispatch({ type: 'list/loading' })
    adapter.agent.listConversations()
      .then(items => dispatch({ type: 'list/loaded', items }))
      .catch(error => dispatch({ type: 'list/failed', error: message(error) }))
  }, [adapter])

  const track = useCallback((conversationId: string, clientMessageId: string, run: (onEvent: (event: RunEvent) => void, signal: AbortSignal) => Promise<void>) => {
    const controller = new AbortController()
    subscriptions.current.set(conversationId, controller)
    const onEvent = (event: RunEvent) => dispatch({ type: 'run/event', conversationId, clientMessageId, event, now: new Date().toISOString() })
    void run(onEvent, controller.signal).catch(() => {
      // The outcome remains unknown until the server can be reached again.
    }).finally(() => {
      if (!controller.signal.aborted) dispatch({ type: 'send/lost', conversationId, clientMessageId, now: new Date().toISOString() })
      if (subscriptions.current.get(conversationId) === controller) subscriptions.current.delete(conversationId)
    })
  }, [])

  const loadConversation = useCallback((id: string) => {
    if (subscriptions.current.has(id) || loading.current.has(id)) return
    loading.current.add(id)
    dispatch({ type: 'conv/loading', id })
    adapter.agent.getConversation(id)
      .then(conversation => {
        if (subscriptions.current.has(id)) return
        dispatch({ type: 'conv/loaded', conversation })
        const live = conversation.liveRun
        if (live && adapter.agent.resumeRun) {
          track(id, live.clientMessageId, (event, signal) => adapter.agent.resumeRun!(id, live.runId, event, signal))
        }
      })
      .catch(error => dispatch({ type: 'conv/failed', id, error: message(error), missing: error instanceof NotFoundError }))
      .finally(() => loading.current.delete(id))
  }, [adapter, track])

  const send = useCallback((conversationId: string, text: string, context: EntityRef[], retryId?: string) => {
    if (subscriptions.current.has(conversationId) || stateRef.current.activeRuns[conversationId]) return
    const clientMessageId = retryId ?? createClientMessageId()
    dispatch({ type: 'send/started', conversationId, clientMessageId, text, context, now: new Date().toISOString() })
    track(conversationId, clientMessageId, (event, signal) => adapter.agent.sendMessage({ conversationId, clientMessageId, text, context }, event, signal))
  }, [adapter, track])

  const createConversation = useCallback(async () => {
    const summary = await adapter.agent.createConversation()
    dispatch({ type: 'conv/created', summary })
    return summary.id
  }, [adapter])

  const startConversation = useCallback(async (text: string, context: EntityRef[]) => {
    const id = await createConversation()
    send(id, text, context)
    return id
  }, [createConversation, send])

  const cancel = useCallback(async (conversationId: string) => {
    const run = stateRef.current.activeRuns[conversationId]
    if (run?.runId) await adapter.agent.cancelRun(conversationId, run.runId)
  }, [adapter])

  const remove = useCallback(async (conversationId: string) => {
    subscriptions.current.get(conversationId)?.abort()
    await adapter.agent.deleteConversation(conversationId)
    dispatch({ type: 'conv/removed', id: conversationId })
  }, [adapter])

  const actions = useMemo<AgentActions>(() => ({
    refreshList,
    loadConversation,
    startConversation,
    createConversation,
    send,
    cancel,
    remove,
    addContext: ref => dispatch({ type: 'context/add', ref }),
    removeContext: key => dispatch({ type: 'context/remove', key }),
    clearContext: () => dispatch({ type: 'context/clear' }),
  }), [refreshList, loadConversation, startConversation, createConversation, send, cancel, remove])

  useEffect(() => { refreshList() }, [refreshList])

  const value = useMemo(() => ({ adapter, state, actions }), [adapter, state, actions])
  return <AgentContext.Provider value={value}>{children}</AgentContext.Provider>
}

export function useAgent(): AgentContextValue {
  const value = useContext(AgentContext)
  if (!value) throw new Error('useAgent must be used inside AgentProvider')
  return value
}
