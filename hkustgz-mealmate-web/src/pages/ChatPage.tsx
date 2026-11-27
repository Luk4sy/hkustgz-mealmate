import { useEffect, useRef, useState } from 'react'
import type { FormEvent, KeyboardEvent } from 'react'
import type { Api } from '../services/api.ts'
import type { HttpClient } from '../services/http.ts'
import {
  ApiError,
  UnauthorizedError,
  abortError,
  isAbortError,
} from '../services/http.ts'
import { submitChatMessage } from '../services/chat.ts'
import type { Accepted } from '../services/chat.ts'
import { parseCards } from '../services/contracts.ts'
import { recoverTurn } from '../features/recovery.ts'
import { findRetrySource, hasLiveTurn } from '../features/history.ts'
import { loadHistory, loadNewer } from '../features/historyLoader.ts'
import type { PageFetcher } from '../features/historyLoader.ts'
import { createClientMessageId } from '../features/ids.ts'
import { describeError } from '../features/errors.ts'
import { formatClock, formatDateTime } from '../features/format.ts'
import { FoodActionsContext, useFoodActions } from '../features/useFoodActions.ts'
import type {
  CardRef,
  ChatError,
  ChatResult,
  Conversation,
  Message,
  Profile,
  Turn,
} from '../types/api.ts'
import type { PendingSend } from '../features/localState.ts'
import type { StorageLike } from '../features/storage.ts'
import {
  clearConversationId,
  clearPendingSend,
  loadConversationId,
  loadPendingSend,
  saveConversationId,
  savePendingSend,
} from '../features/localState.ts'
import { ResultView } from '../components/ResultView.tsx'
import { FoodDetail } from '../components/FoodDetail.tsx'
import { MenuSearch } from '../components/MenuSearch.tsx'
import { Sheet } from '../components/Sheet.tsx'
import { choiceLabelText } from '../components/FoodControls.tsx'
import { BrandMark, Icon } from '../components/Icon.tsx'
import type { IconName } from '../components/Icon.tsx'
import { MealContext } from '../components/MealContext.tsx'
import { composeMessage, conditionPhrase, groupConversations, hasConditions } from '../features/dining.ts'
import type { MealConditions } from '../features/dining.ts'

interface ChatPageProps {
  api: Api
  http: HttpClient
  token: string
  username: string
  profile: Profile
  storage: StorageLike | null
  onUnauthorized: () => void
  onOpenProfile: () => void
  onLogout: () => void
}

type LivePhase = 'submitting' | 'streaming' | 'recovering' | 'unconfirmed' | 'failed' | 'completed'

interface LiveTurn {
  conversationId: string
  clientMessageId: string
  text: string
  cardRef?: CardRef
  phase: LivePhase
  accepted: Accepted | null
  result: ChatResult | null
  error: ChatError | null
  processSteps: string[]
  draftText: string
  reason: 'not_found' | 'query_failed' | 'timeout' | null
  notice: string | null
}

const EMPTY_HISTORY: Message[] = []
const MAX_TEXT = 4000
/** Example phrasings only; tapping one fills the composer for editing. */
const STARTERS: { text: string; hint: string; icon: IconName }[] = [
  { text: '午饭 15 元以内吃面', hint: '时段、预算和品类一句说完', icon: 'wallet' },
  { text: '晚上想吃饭，最多十二块', hint: '口语也能听懂', icon: 'clock' },
  { text: '想喝点热汤，清淡一些', hint: '按口味来挑', icon: 'leaf' },
]
const NO_CONDITIONS: MealConditions = {}
const UNREADABLE_NOTE = '这条消息的部分内容无法识别，只显示了可读的正文。'

function isBlockingPhase(phase: LivePhase): boolean {
  return phase === 'submitting' || phase === 'streaming' || phase === 'recovering' || phase === 'unconfirmed'
}

function sleep(milliseconds: number, signal?: AbortSignal): Promise<void> {
  return new Promise((resolve, reject) => {
    if (signal?.aborted) {
      reject(abortError())
      return
    }
    const timer = window.setTimeout(() => {
      signal?.removeEventListener('abort', onAbort)
      resolve()
    }, milliseconds)
    function onAbort(): void {
      window.clearTimeout(timer)
      reject(abortError())
    }
    signal?.addEventListener('abort', onAbort, { once: true })
  })
}

function genericError(message: string): ChatError {
  return { code: 'agent_error', message, retryable: true }
}

function ProcessPanel({ steps, live }: { steps: string[]; live: boolean }): React.JSX.Element | null {
  if (steps.length === 0) return null
  return (
    <details className="process">
      <summary>
        <Icon name="sparkle" size={14} />
        <span>{live ? '正在处理' : '处理过程'} · {steps.length} 步</span>
        {live ? <span className="process-now">{steps[steps.length - 1]}</span> : null}
      </summary>
      <ol>
        {steps.map((step, index) => <li key={`${index}-${step}`}>{step}</li>)}
      </ol>
    </details>
  )
}

function ErrorView({ error }: { error: ChatError }): React.JSX.Element {
  return (
    <div className="alert" role="alert">
      <p>{error.message}</p>
      <p className="micro-status">{error.retryable ? '可以再试一次。' : '请调整后重新发送。'}</p>
    </div>
  )
}

/** The newest completed recommendation with cards in this conversation, if any. */
function latestRecommendation(messages: Message[], live: LiveTurn | null): ChatResult | null {
  if (live?.phase === 'completed' && live.result?.kind === 'recommendation' && parseCards(live.result.cards).length > 0) {
    return live.result
  }
  for (let index = messages.length - 1; index >= 0; index -= 1) {
    const result = messages[index].result
    if (messages[index].role === 'assistant' && result?.kind === 'recommendation' && parseCards(result.cards).length > 0) {
      return result
    }
  }
  return null
}
export function ChatPage({ api, http, token, username, profile, storage, onUnauthorized, onOpenProfile, onLogout }: ChatPageProps): React.JSX.Element {
  const onUnauthorizedRef = useRef(onUnauthorized)
  onUnauthorizedRef.current = onUnauthorized

  const [initialPending] = useState<PendingSend | null>(() => (storage ? loadPendingSend(storage, username) : null))
  const [initialConversation] = useState<string | null>(() => (storage ? loadConversationId(storage, username) : null))
  const [pending, setPending] = useState<PendingSend | null>(initialPending)
  const [activeId, setActiveId] = useState<string | null>(
    initialPending?.conversationId ?? initialConversation,
  )
  const [conversations, setConversations] = useState<Conversation[]>([])
  const [conversationsLoading, setConversationsLoading] = useState(true)
  const [conversationsError, setConversationsError] = useState<string | null>(null)
  const [conversationsAttempt, setConversationsAttempt] = useState(0)
  const [creating, setCreating] = useState(false)
  const [history, setHistory] = useState<{ conversationId: string; items: Message[] } | null>(null)
  const messages = history && history.conversationId === activeId ? history.items : EMPTY_HISTORY
  const [historyLoading, setHistoryLoading] = useState(false)
  const [historyError, setHistoryError] = useState<string | null>(null)
  const [historyAttempt, setHistoryAttempt] = useState(0)
  const [historyProgress, setHistoryProgress] = useState(0)
  const [input, setInput] = useState('')
  const inputRef = useRef(input)
  inputRef.current = input
  // Client-only words for the next message, and what was last sent per conversation.
  const [draftConditions, setDraftConditions] = useState<MealConditions>(NO_CONDITIONS)
  const draftConditionsRef = useRef(draftConditions)
  draftConditionsRef.current = draftConditions
  const [appliedConditions, setAppliedConditions] = useState<Record<string, MealConditions>>({})
  const [reference, setReference] = useState<{ ref: CardRef; name: string } | null>(null)
  const [live, setLive] = useState<LiveTurn | null>(null)
  const [processByRequest, setProcessByRequest] = useState<Record<string, string[]>>({})
  const [notice, setNotice] = useState<string | null>(null)
  const [refreshing, setRefreshing] = useState(false)

  const activeIdRef = useRef<string | null>(activeId)
  const liveRef = useRef<LiveTurn | null>(live)
  liveRef.current = live
  const pendingRef = useRef<PendingSend | null>(pending)
  pendingRef.current = pending
  const mountedRef = useRef(true)
  const historySeqRef = useRef(0)
  const recoveryAbortRef = useRef<AbortController | null>(null)
  const sendAbortRef = useRef<AbortController | null>(null)
  const sendInFlightRef = useRef(false)
  const requestIdByClientRef = useRef<Record<string, string>>({})
  const messageListRef = useRef<HTMLDivElement | null>(null)
  const historyRef = useRef(history)
  historyRef.current = history

  /** History pages run oldest → newest (§5.1); callers follow the cursor to the end. */
  function pagesOf(conversationId: string, signal?: AbortSignal): PageFetcher {
    return (cursor, limit) => api.listMessages(token, conversationId, { limit, cursor }, signal)
  }

  useEffect(() => {
    mountedRef.current = true
    return () => {
      mountedRef.current = false
      recoveryAbortRef.current?.abort()
      sendAbortRef.current?.abort()
    }
  }, [])

  useEffect(() => {
    activeIdRef.current = activeId
    if (activeId && storage) saveConversationId(storage, username, activeId)
  }, [activeId, storage, username])

  useEffect(() => {
    const controller = new AbortController()
    setConversationsLoading(true)
    setConversationsError(null)
    api.listConversations(token, { limit: 100 }, controller.signal)
      .then((page) => {
        if (controller.signal.aborted) return
        setConversations(page.items)
        setConversationsLoading(false)
        setActiveId((current) => {
          if (current) return current
          if (initialConversation) return initialConversation
          return page.items[0]?.conversation_id ?? null
        })
      })
      .catch((error: unknown) => {
        if (controller.signal.aborted) return
        if (error instanceof UnauthorizedError) {
          onUnauthorizedRef.current()
          return
        }
        setConversationsError(describeError(error))
        setConversationsLoading(false)
      })
    return () => controller.abort()
  }, [api, token, initialConversation, conversationsAttempt])

  useEffect(() => {
    if (!activeId) {
      setHistory(null)
      setHistoryLoading(false)
      setHistoryError(null)
      return
    }
    const controller = new AbortController()
    const seq = historySeqRef.current + 1
    historySeqRef.current = seq
    setHistoryLoading(true)
    setHistoryError(null)
    setHistory(null)
    setHistoryProgress(0)
    loadHistory(pagesOf(activeId, controller.signal), {
      onProgress: (count) => {
        if (!controller.signal.aborted && seq === historySeqRef.current) setHistoryProgress(count)
      },
    })
      .then((loaded) => {
        if (controller.signal.aborted || seq !== historySeqRef.current) return
        setHistory({ conversationId: activeId, items: loaded.items })
        setHistoryLoading(false)
        noteDropped(loaded)
      })
      .catch((error: unknown) => {
        if (controller.signal.aborted || seq !== historySeqRef.current) return
        if (error instanceof UnauthorizedError) {
          onUnauthorizedRef.current()
          return
        }
        if (error instanceof ApiError && error.status === 404) {
          setHistoryError('这个会话不存在或已被删除。请新建会话。')
          if (storage) clearConversationId(storage, username)
        } else {
          setHistoryError(describeError(error))
        }
        setHistoryLoading(false)
      })
    return () => controller.abort()
  }, [api, token, activeId, historyAttempt, storage, username])

  useEffect(() => {
    const current = pending
    if (!current || current.conversationId !== activeId) return
    // Sending sets pending before the POST starts; do not race the live request.
    if (sendInFlightRef.current) return
    // StrictMode runs effects twice in development. beginRecovery aborts any
    // earlier controller, so a second run must restart recovery rather than
    // skip it through a mount-lifetime guard.
    if (liveRef.current?.clientMessageId === current.clientMessageId
      && (liveRef.current.phase === 'submitting' || liveRef.current.phase === 'streaming' || liveRef.current.phase === 'recovering')) return
    void beginRecovery(current)
  }, [pending, activeId])

  // Follow new content only while the reader is already at the bottom, so
  // scrolling up to re-read an earlier batch is not interrupted.
  const stickToBottomRef = useRef(true)
  useEffect(() => {
    const element = messageListRef.current
    if (!element || !stickToBottomRef.current) return
    element.scrollTop = element.scrollHeight
  }, [messages.length, live?.phase, live?.result, live?.error, live?.draftText, live?.processSteps.length, historyLoading])

  useEffect(() => {
    stickToBottomRef.current = true
  }, [activeId])

  function updateLive(clientMessageId: string, patch: Partial<LiveTurn>): void {
    setLive((current) => {
      if (!current || current.clientMessageId !== clientMessageId) return current
      return { ...current, ...patch }
    })
  }

  function rememberProcessStep(clientMessageId: string, step: string): void {
    const requestId = requestIdByClientRef.current[clientMessageId]
    if (!requestId) return
    setProcessByRequest((current) => ({
      ...current,
      [requestId]: [...(current[requestId] ?? []), step],
    }))
  }

  function appendProcessStep(clientMessageId: string, step: string): void {
    setLive((current) => {
      if (!current || current.clientMessageId !== clientMessageId) return current
      return { ...current, processSteps: [...current.processSteps, step] }
    })
    rememberProcessStep(clientMessageId, step)
  }

  function appendDraftText(clientMessageId: string, delta: string): void {
    setLive((current) => {
      if (!current || current.clientMessageId !== clientMessageId || current.result !== null) return current
      return { ...current, draftText: current.draftText + delta }
    })
  }

  function clearPendingRecord(record: PendingSend): void {
    if (storage) clearPendingSend(storage, username, record.clientMessageId)
    setPending((current) => (current?.clientMessageId === record.clientMessageId ? null : current))
  }

  function noteDropped(page: { dropped?: number }): void {
    if (page.dropped) setNotice(`有 ${page.dropped} 条历史消息缺少编号，无法显示。`)
  }

  function recoveryNote(reason: 'not_found' | 'query_failed' | 'timeout'): string {
    if (reason === 'not_found') return '服务端没有找到这条消息。你可以用原编号重试，或重新查询。'
    if (reason === 'query_failed') return '暂时无法查询服务端。请检查网络后重新查询，不要直接发送新消息。'
    return '查询次数或时间已达上限，消息可能仍在处理中。请稍后重新查询。'
  }

  async function refreshAfterTerminal(conversationId: string, clientMessageId: string): Promise<void> {
    try {
      // Only messages after the last settled one are re-read (see refreshAnchor).
      const prior = historyRef.current
      const shown = activeIdRef.current === conversationId && prior?.conversationId === conversationId
        ? prior.items : EMPTY_HISTORY
      const update = await loadNewer(pagesOf(conversationId), shown)
      if (!mountedRef.current) return
      if (activeIdRef.current === conversationId) {
        setHistory((current) => ({
          conversationId,
          items: update.apply(current?.conversationId === conversationId ? current.items : EMPTY_HISTORY),
        }))
        noteDropped(update)
        setHistoryError(null)
      }
      const found = update.apply(shown).some((message) => message.client_message_id === clientMessageId)
      if (found) {
        setLive((current) => (current?.clientMessageId === clientMessageId ? null : current))
      } else {
        setLive((current) => (current?.clientMessageId === clientMessageId
          ? { ...current, notice: '服务端已结束处理，正在等待历史更新。' }
          : current))
      }
    } catch (error) {
      if (!mountedRef.current) return
      if (error instanceof UnauthorizedError) {
        onUnauthorizedRef.current()
        return
      }
      setLive((current) => (current?.clientMessageId === clientMessageId
        ? { ...current, notice: '结果已返回，但历史刷新失败。可以点击「刷新历史」重试。' }
        : current))
    }
  }

  async function beginRecovery(record: PendingSend): Promise<void> {
    recoveryAbortRef.current?.abort()
    const controller = new AbortController()
    recoveryAbortRef.current = controller
    setLive((current) => {
      if (current?.clientMessageId === record.clientMessageId) {
        return {
          ...current,
          phase: 'recovering',
          reason: null,
          notice: '正在向服务端确认这条消息的结果…',
        }
      }
      return {
        conversationId: record.conversationId,
        clientMessageId: record.clientMessageId,
        text: record.text,
        cardRef: record.cardRef,
        phase: 'recovering',
        accepted: null,
        result: null,
        error: null,
        processSteps: [],
        draftText: '',
        reason: null,
        notice: '正在向服务端确认这条消息的结果…',
      }
    })
    try {
      const outcome = await recoverTurn({
        locate: (signal) => api.getTurn(token, record.conversationId, record.clientMessageId, signal),
        sleep: (milliseconds, signal) => sleep(milliseconds, signal),
        now: () => Date.now(),
      }, {
        signal: controller.signal,
        maxQueries: 15,
        intervalMs: 2000,
        maxDurationMs: 30_000,
        onPending: () => {
          updateLive(record.clientMessageId, {
            phase: 'recovering',
            notice: '服务端仍在处理这条消息，正在等待结果…',
          })
        },
      })
      if (!mountedRef.current || controller.signal.aborted) return
      if (outcome.status === 'completed') {
        clearPendingRecord(record)
        const recoveredResult = outcome.turn?.result ?? null
        updateLive(record.clientMessageId, {
          phase: 'completed',
          result: recoveredResult,
          draftText: recoveredResult?.text ?? '',
          error: null,
          reason: null,
          notice: null,
        })
        await refreshAfterTerminal(record.conversationId, record.clientMessageId)
        return
      }
      if (outcome.status === 'failed') {
        clearPendingRecord(record)
        updateLive(record.clientMessageId, {
          phase: 'failed',
          result: null,
          draftText: '',
          error: outcome.turn?.error ?? genericError('处理失败，请稍后再试。'),
          reason: null,
          notice: null,
        })
        await refreshAfterTerminal(record.conversationId, record.clientMessageId)
        return
      }
      updateLive(record.clientMessageId, {
        phase: 'unconfirmed',
        reason: outcome.reason,
        notice: recoveryNote(outcome.reason ?? 'query_failed'),
      })
    } catch (error) {
      if (isAbortError(error) || !mountedRef.current) return
      if (error instanceof UnauthorizedError) {
        onUnauthorizedRef.current()
        return
      }
      updateLive(record.clientMessageId, {
        phase: 'unconfirmed',
        reason: 'query_failed',
        notice: describeError(error),
      })
    } finally {
      if (recoveryAbortRef.current === controller) recoveryAbortRef.current = null
    }
  }

  async function sendMessage(text: string, existing?: PendingSend, cardRef?: CardRef): Promise<void> {
    if (!storage) {
      setNotice('浏览器本地存储不可用，无法安全保存待确认消息，因此暂时不能发送。')
      return
    }
    if (sendInFlightRef.current) return
    const conversationId = activeIdRef.current
    if (!conversationId) return
    const currentLive = liveRef.current
    if (!existing && currentLive?.conversationId === conversationId && isBlockingPhase(currentLive.phase)) {
      return
    }
    if (!text.trim()) {
      setNotice('消息不能为空。')
      return
    }
    if (Array.from(text).length > MAX_TEXT) {
      setNotice('消息不能超过 4000 个字符。')
      return
    }

    let record: PendingSend
    if (existing) {
      record = existing
    } else {
      record = {
        conversationId,
        clientMessageId: createClientMessageId(),
        cardRef,
        text,
        createdAt: new Date().toISOString(),
      }
      try {
        savePendingSend(storage, username, record)
      } catch (error) {
        setNotice(`未能保存待确认记录，消息没有发送：${describeError(error)}`)
        return
      }
      setPending(record)
    }

    stickToBottomRef.current = true
    setLive({
      conversationId: record.conversationId,
      clientMessageId: record.clientMessageId,
      text: record.text,
      cardRef: record.cardRef,
      phase: 'submitting',
      accepted: null,
      result: null,
      error: null,
      processSteps: [],
      draftText: '',
      reason: null,
      notice: null,
    })
    setNotice(null)
    sendInFlightRef.current = true
    const controller = new AbortController()
    sendAbortRef.current = controller

    try {
      const outcome = await submitChatMessage({
        http,
        token,
        conversationId: record.conversationId,
        clientMessageId: record.clientMessageId,
        text: record.text,
        cardRef: record.cardRef,
        signal: controller.signal,
        handlers: {
          onAccepted: (accepted) => {
            requestIdByClientRef.current[record.clientMessageId] = accepted.request_id
            updateLive(record.clientMessageId, { phase: 'streaming', accepted })
            setReference(null)
            const draft = draftConditionsRef.current
            if (hasConditions(draft) && composeMessage(draft, inputRef.current) === record.text) {
              setAppliedConditions((current) => ({ ...current, [record.conversationId]: { ...current[record.conversationId], ...draft } }))
              setDraftConditions(NO_CONDITIONS)
              setInput((current) => (composeMessage(draft, current) === record.text ? '' : current))
            } else {
              setInput((current) => (current === record.text ? '' : current))
            }
          },
          onProgress: (step) => appendProcessStep(record.clientMessageId, step),
          onTextDelta: (delta) => appendDraftText(record.clientMessageId, delta),
          onResult: (result) => updateLive(record.clientMessageId, { result, draftText: result.text }),
          onError: (error) => updateLive(record.clientMessageId, { error, draftText: '' }),
        },
      })
      if (!mountedRef.current || controller.signal.aborted) return

      if (outcome.transport === 'json') {
        const turn: Turn = outcome.turn
        if (turn.status === 'pending') {
          await beginRecovery(record)
          return
        }
        clearPendingRecord(record)
        updateLive(record.clientMessageId, turn.status === 'completed'
          ? {
            phase: 'completed',
            result: turn.result,
            draftText: turn.result?.text ?? '',
            error: null,
            notice: null,
          }
          : {
            phase: 'failed',
            result: null,
            draftText: '',
            error: turn.error ?? genericError('处理失败，请稍后再试。'),
            notice: null,
          })
        await refreshAfterTerminal(record.conversationId, record.clientMessageId)
        return
      }

      if (outcome.needsRecovery) {
        await beginRecovery(record)
        return
      }
      if (outcome.doneStatus === 'completed') {
        clearPendingRecord(record)
        updateLive(record.clientMessageId, {
          phase: 'completed',
          result: outcome.result,
          draftText: outcome.result?.text ?? '',
          error: null,
          notice: null,
        })
        await refreshAfterTerminal(record.conversationId, record.clientMessageId)
        return
      }
      if (outcome.doneStatus === 'failed') {
        clearPendingRecord(record)
        updateLive(record.clientMessageId, {
          phase: 'failed',
          result: null,
          draftText: '',
          error: outcome.error ?? genericError('处理失败，请稍后再试。'),
          notice: null,
        })
        await refreshAfterTerminal(record.conversationId, record.clientMessageId)
        return
      }
      await beginRecovery(record)
    } catch (error) {
      if (isAbortError(error) || !mountedRef.current) return
      if (error instanceof UnauthorizedError) {
        onUnauthorizedRef.current()
        return
      }
      if (error instanceof ApiError && (error.status === 400 || error.status === 404 || error.status === 409)) {
        clearPendingRecord(record)
        setLive((current) => (current?.clientMessageId === record.clientMessageId
          ? {
            ...current,
            phase: 'failed',
            draftText: '',
            error: { code: error.code, message: error.message, retryable: false },
            notice: null,
          }
          : current))
        setNotice(`消息未被受理：${error.message}`)
        return
      }
      setNotice('发送结果暂时无法确认，正在向服务端查询…')
      await beginRecovery(record)
    } finally {
      sendInFlightRef.current = false
      if (sendAbortRef.current === controller) sendAbortRef.current = null
    }
  }

  function pauseLiveForNavigation(nextConversationId: string): void {
    const current = liveRef.current
    if (!current || current.conversationId === nextConversationId) return
    if (current.phase === 'submitting' || current.phase === 'streaming' || current.phase === 'recovering') {
      recoveryAbortRef.current?.abort()
      sendAbortRef.current?.abort()
      sendInFlightRef.current = false
      setLive((value) => {
        if (!value || value.conversationId !== current.conversationId) return value
        if (value.phase !== 'submitting' && value.phase !== 'streaming' && value.phase !== 'recovering') return value
        return {
          ...value,
          phase: 'unconfirmed',
          reason: value.reason ?? 'query_failed',
          notice: '已离开会话，查询已暂停。返回该会话后可以重新查询。',
        }
      })
    }
  }

  function selectConversation(conversationId: string): void {
    if (!conversationId || conversationId === activeIdRef.current) return
    pauseLiveForNavigation(conversationId)
    activeIdRef.current = conversationId
    setActiveId(conversationId)
    setInput('')
    setReference(null)
    setDraftConditions(NO_CONDITIONS)
    setNotice(null)
  }

  async function handleCreateConversation(): Promise<void> {
    if (creating) return
    setCreating(true)
    setNotice(null)
    try {
      const conversation = await api.createConversation(token)
      pauseLiveForNavigation(conversation.conversation_id)
      setConversations((items) => [conversation, ...items.filter((item) => item.conversation_id !== conversation.conversation_id)])
      activeIdRef.current = conversation.conversation_id
      setActiveId(conversation.conversation_id)
      setInput('')
      setReference(null)
      setDraftConditions(NO_CONDITIONS)
      if (storage) saveConversationId(storage, username, conversation.conversation_id)
    } catch (error) {
      if (error instanceof UnauthorizedError) {
        onUnauthorizedRef.current()
        return
      }
      setNotice(`新建会话失败：${describeError(error)}`)
    } finally {
      setCreating(false)
    }
  }

  async function handleRefreshHistory(): Promise<void> {
    if (!activeId || refreshing) return
    setRefreshing(true)
    setNotice(null)
    try {
      const loaded = await loadHistory(pagesOf(activeId))
      if (!mountedRef.current || activeIdRef.current !== activeId) return
      setHistory({ conversationId: activeId, items: loaded.items })
      setHistoryError(null)
      noteDropped(loaded)
    } catch (error) {
      if (error instanceof UnauthorizedError) {
        onUnauthorizedRef.current()
        return
      }
      setNotice(`刷新历史失败：${describeError(error)}`)
    } finally {
      setRefreshing(false)
    }
  }

  function retryOriginal(): void {
    const record = pendingRef.current
    if (!record) {
      setNotice('待确认记录已不存在，无法用原编号重试。')
      return
    }
    void sendMessage(record.text, record)
  }

  function retryNew(): void {
    const current = liveRef.current
    if (!current) return
    void sendMessage(current.text, undefined, current.cardRef)
  }

  function retryHistoryMessage(failed: Message): void {
    if (!mountedRef.current || !activeId || activeIdRef.current !== activeId || history?.conversationId !== activeId) return
    const source = findRetrySource(history.items, failed)
    if (!source) {
      setNotice('无法读取原消息或卡片引用，消息未发送。请刷新历史后再试。')
      return
    }
    void sendMessage(source.text, undefined, source.card_ref)
  }

  function handleSubmit(event: FormEvent<HTMLFormElement>): void {
    event.preventDefault()
    if (!canSend) return
    void sendMessage(outgoing, undefined, reference?.ref)
  }

  function handleKeyDown(event: KeyboardEvent<HTMLTextAreaElement>): void {
    if (event.key === 'Enter' && !event.shiftKey && !event.nativeEvent.isComposing && canSend) {
      event.preventDefault()
      void sendMessage(outgoing, undefined, reference?.ref)
    }
  }

  const liveForActive = live && live.conversationId === activeId ? live : null
  const liveLinkedRequestId = liveForActive
    ? messages.find((message) => message.role === 'user' && message.client_message_id === liveForActive.clientMessageId)?.request_id ?? null
    : null
  const crossConversationLive = live && live.conversationId !== activeId ? live : null
  // The exact text that will be sent: the user's words, led by any drafted conditions.
  const outgoing = composeMessage(draftConditions, input)
  const inputCount = Array.from(outgoing).length
  const overLimit = inputCount > MAX_TEXT
  const blocking = liveForActive !== null && isBlockingPhase(liveForActive.phase)
  const canSend = storage !== null
    && activeId !== null
    && !blocking
    && !overLimit
    && outgoing.trim().length > 0

  const foodActions = useFoodActions({ api, token, username, storage, onUnauthorized: () => onUnauthorizedRef.current() })
  const [drawerOpen, setDrawerOpen] = useState(false)
  const [searchOpen, setSearchOpen] = useState(false)
  const composerRef = useRef<HTMLTextAreaElement | null>(null)

  useEffect(() => {
    const element = composerRef.current
    if (!element) return
    element.style.height = 'auto'
    element.style.height = `${Math.min(element.scrollHeight, 160)}px`
  }, [input])

  function sendQuick(text: string): void {
    if (blocking || !activeId) return
    void sendMessage(text)
  }

  function askCard(ref: CardRef, name: string) {
    if (blocking) return
    setReference({ref, name})
    composerRef.current?.focus()
  }

  function applyStarter(text: string): void {
    setReference(null)
    setInput(text)
    window.requestAnimationFrame(() => {
      const element = composerRef.current
      if (!element) return
      element.focus()
      element.setSelectionRange(text.length, text.length)
    })
  }

  const activeConversation = conversations.find((item) => item.conversation_id === activeId) ?? null
  const latestRec = activeId && !historyLoading ? latestRecommendation(messages, liveForActive) : null
  const latestRecCards = latestRec ? parseCards(latestRec.cards).length : 0
  const pendingChoices = foodActions.book.pending
  const confirmedChoices = foodActions.book.confirmed

  function liveStatusText(current: LiveTurn): string {
    if (current.phase === 'submitting') return '正在发送…'
    if (current.phase === 'streaming') return '正在回复…'
    if (current.phase === 'recovering') return '正在确认结果…'
    if (current.phase === 'unconfirmed') return '结果待确认'
    if (current.phase === 'failed') return '处理失败'
    return ''
  }


  const conversationGroups = groupConversations(conversations, new Date())
  const appliedForActive = (activeId ? appliedConditions[activeId] : undefined) ?? NO_CONDITIONS
  const draftPhrase = conditionPhrase(draftConditions)
  const accountInitial = Array.from(username.trim())[0]?.toUpperCase() ?? '我'

  function removeDraft(key: keyof MealConditions): void {
    setDraftConditions((current) => {
      const next = { ...current }
      delete next[key]
      return next
    })
  }

  const sidebar = (
    <div className="rail-inner">
      <div className="brand">
        <BrandMark />
        <div className="brand-text">
          <span className="brand-name">MealMate</span>
          <span className="brand-sub">港科广 · AI 用餐助手</span>
        </div>
      </div>
      <div className="rail-actions">
        <button
          type="button"
          className="button primary block new-chat"
          onClick={() => { setDrawerOpen(false); void handleCreateConversation() }}
          disabled={creating}
        >
          <Icon name="plus" /> {creating ? '新建中…' : '开始新的一餐'}
        </button>
        <button type="button" className="button ghost block" onClick={() => { setDrawerOpen(false); setSearchOpen(true) }}>
          <Icon name="search" /> 搜公开菜单
        </button>
      </div>

      <nav className="rail-section rail-history" aria-label="会话">
        <h2 className="section-label">最近会话</h2>
        {conversationsLoading ? <p className="muted small rail-hint">正在加载…</p> : null}
        {conversationsError ? (
          <div className="alert small" role="alert">
            <p>{conversationsError}</p>
            <button type="button" className="text-button" onClick={() => setConversationsAttempt((value) => value + 1)}>重试</button>
          </div>
        ) : null}
        {!conversationsLoading && !conversationsError && conversations.length === 0 ? (
          <p className="muted small rail-hint">还没有会话。开始新的一餐吧。</p>
        ) : null}
        {conversationGroups.map((group) => (
          <div key={group.label} className="conv-group">
            <p className="conv-day">{group.label}</p>
            <ul className="conversations">
              {group.items.map((conversation) => {
                const active = conversation.conversation_id === activeId
                const flagged = live && live.conversationId === conversation.conversation_id && live.phase !== 'completed'
                return (
                  <li key={conversation.conversation_id}>
                    <button
                      type="button"
                      className={active ? 'conversation is-active' : 'conversation'}
                      aria-current={active ? 'page' : undefined}
                      onClick={() => { setDrawerOpen(false); selectConversation(conversation.conversation_id) }}
                    >
                      <Icon name="chat" size={16} />
                      <span className="conversation-text">
                        <span className="conversation-title">{formatClock(conversation.created_at)} 开始的会话</span>
                        {flagged ? <span className="conversation-flag">{liveStatusText(live)}</span> : null}
                      </span>
                    </button>
                  </li>
                )
              })}
            </ul>
          </div>
        ))}
      </nav>

      <section className="rail-section" aria-label="我的选择">
        <div className="rail-section-head">
          <h2 className="section-label">我的选择</h2>
          <button type="button" className="text-button" onClick={foodActions.refreshChoices}>刷新</button>
        </div>
        {foodActions.listNotice ? <p className="muted small" role="status">{foodActions.listNotice}</p> : null}
        {pendingChoices.length === 0 && confirmedChoices.length === 0 && !foodActions.listNotice ? (
          <p className="muted small rail-hint">点卡片上的“就吃这个”，选择会记在这里。</p>
        ) : null}
        <ul className="my-choices">
          {pendingChoices.map((item) => (
            <li key={item.clientChoiceId} className="my-choice pending">
              <p className="my-choice-name">{choiceLabelText(item.label)}</p>
              <p className="micro-status warn">{item.localStatus === 'conflict' ? '记录冲突，已停止重试' : '待确认'}</p>
              <div className="row">
                {item.localStatus !== 'conflict' ? (
                  <button type="button" className="text-button" disabled={foodActions.busyChoice.has(item.foodId)} onClick={() => foodActions.resume(item)}>确认</button>
                ) : null}
                <button
                  type="button"
                  className="text-button quiet"
                  onClick={() => {
                    if (window.confirm('清除后本机将无法再确认这条选择；服务器上若已记录不会被删除。确定清除？')) foodActions.discard(item)
                  }}
                >
                  清除本地记录
                </button>
              </div>
              {foodActions.choiceMessage[item.foodId] ? <p className="micro-status">{foodActions.choiceMessage[item.foodId]}</p> : null}
            </li>
          ))}
          {confirmedChoices.slice().reverse().map((item) => (
            <li key={item.choiceId} className="my-choice">
              <p className="my-choice-name">{choiceLabelText(item.label)}</p>
              <div className="my-choice-meta">
                <span className="micro-status">{item.undoUnconfirmed ? '撤销待确认' : `已选 · ${formatDateTime(item.createdAt)}`}</span>
                <button type="button" className="text-button" disabled={!foodActions.canPersist || foodActions.busyChoice.has(item.foodId)} onClick={() => foodActions.undo(item)}>
                  {item.undoUnconfirmed ? '再次撤销' : '撤销'}
                </button>
              </div>
            </li>
          ))}
        </ul>
      </section>

      <div className="rail-footer">
        <button type="button" className="account-card" onClick={() => { setDrawerOpen(false); onOpenProfile() }}>
          <span className="avatar" aria-hidden="true">{accountInitial}</span>
          <span className="account-text">
            <span className="account" title={username}>{username}</span>
            <span className="account-sub">口味与忌口</span>
          </span>
          <Icon name="chevron" size={16} />
        </button>
        <button type="button" className="icon-button" onClick={onLogout} aria-label="退出登录" title="退出登录">
          <Icon name="logout" />
        </button>
      </div>
    </div>
  )

  function assistantHead(createdAt?: string): React.JSX.Element {
    return (
      <p className="turn-meta">
        <span className="turn-name">MealMate</span>
        {createdAt ? <time className="stamp" dateTime={createdAt}>{formatClock(createdAt)}</time> : null}
      </p>
    )
  }

  return (
    <FoodActionsContext.Provider value={foodActions}>
      <div className="chat-app">
        <aside className="rail" aria-label="导航">{sidebar}</aside>

        <section className="chat" aria-labelledby="chat-title">
          <header className="chat-bar">
            <button type="button" className="icon-button only-mobile" onClick={() => setDrawerOpen(true)} aria-label="打开会话与菜单">
              <Icon name="menu" />
            </button>
            <div className="chat-bar-title">
              <h1 id="chat-title">今天吃什么</h1>
              <p className="muted small">{activeConversation ? `${formatDateTime(activeConversation.created_at)} 开始` : activeId ? '当前会话' : '还没有会话'}</p>
            </div>
            <button type="button" className="icon-button" onClick={() => void handleRefreshHistory()} disabled={!activeId || refreshing} aria-label="刷新历史" title="刷新历史">
              <Icon name="refresh" />
            </button>
            <button type="button" className="icon-button only-mobile" onClick={() => setSearchOpen(true)} aria-label="搜菜单">
              <Icon name="search" />
            </button>
          </header>

          {activeId ? (
            <MealContext
              draft={draftConditions}
              applied={appliedForActive}
              preferences={profile.preferences_text}
              disabled={storage === null}
              onChange={setDraftConditions}
              onOpenProfile={onOpenProfile}
            />
          ) : null}

          {storage === null ? <p className="banner warn" role="status">浏览器本地存储不可用：无法安全保存待确认消息和选择，发送与“就吃这个”已停用。</p> : null}
          {notice ? (
            <div className="banner" role="status">
              <span>{notice}</span>
              <button type="button" className="text-button" onClick={() => setNotice(null)}>关闭</button>
            </div>
          ) : null}
          {crossConversationLive ? (
            <div className="banner warn" role="status">
              <span>另一个会话有一条{crossConversationLive.phase === 'failed' ? '失败的' : crossConversationLive.phase === 'unconfirmed' ? '未确认的' : '处理中的'}消息。</span>
              <button type="button" className="text-button" onClick={() => selectConversation(crossConversationLive.conversationId)}>回到该会话</button>
            </div>
          ) : null}
          {pendingChoices.length > 0 ? (
            <div className="banner warn" role="status">
              <span>有 {pendingChoices.length} 条用餐选择待确认：{choiceLabelText(pendingChoices[0].label)}</span>
              {pendingChoices[0].localStatus !== 'conflict' ? (
                <button type="button" className="text-button" disabled={foodActions.busyChoice.has(pendingChoices[0].foodId)} onClick={() => foodActions.resume(pendingChoices[0])}>确认</button>
              ) : null}
            </div>
          ) : null}

          <div
            className="scroll"
            ref={messageListRef}
            onScroll={(event) => {
              const element = event.currentTarget
              stickToBottomRef.current = element.scrollHeight - element.scrollTop - element.clientHeight < 80
            }}
          >
            <div className="thread" aria-live="polite">
              {!activeId && !conversationsLoading ? (
                <div className="welcome">
                  <BrandMark size={56} />
                  <h2>先开一个会话</h2>
                  <p>说出时段、预算和想吃的，MealMate 会从校园真实菜单里挑几道给你。</p>
                  <button type="button" className="button primary" onClick={() => void handleCreateConversation()} disabled={creating}>
                    <Icon name="plus" /> {creating ? '正在创建…' : '开始新的一餐'}
                  </button>
                </div>
              ) : null}
              {historyLoading ? (
                <div className="history-loading" role="status">
                  <span className="typing" aria-hidden="true"><i /><i /><i /></span>
                  正在加载历史…{historyProgress > 0 ? `（已读 ${historyProgress} 条）` : ''}
                </div>
              ) : null}
              {historyError ? (
                <div className="alert" role="alert">
                  <p>{historyError}</p>
                  <button type="button" className="button secondary small" onClick={() => setHistoryAttempt((value) => value + 1)}>重新加载</button>
                </div>
              ) : null}
              {activeId && !historyLoading && !historyError && messages.length === 0 && !liveForActive ? (
                <div className="welcome">
                  <BrandMark size={56} />
                  <h2>这餐想怎么吃？</h2>
                  <p>说说时段、预算和想吃的，我会从校园真实菜单里挑几道，并按你资料里的忌口核对。</p>
                  <ul className="starters" aria-label="问法示例">
                    {STARTERS.map((starter) => (
                      <li key={starter.text}>
                        <button type="button" className="starter" onClick={() => applyStarter(starter.text)}>
                          <span className="starter-icon"><Icon name={starter.icon} size={18} /></span>
                          <span className="starter-text">{starter.text}</span>
                          <span className="starter-hint">{starter.hint}</span>
                        </button>
                      </li>
                    ))}
                  </ul>
                  <p className="muted small">点一下会先填进输入框，可以改完再发。</p>
                </div>
              ) : null}

              {messages.map((message) => {
                if (liveLinkedRequestId && message.role === 'assistant' && message.status === 'pending'
                  && message.request_id === liveLinkedRequestId) return null
                if (message.role === 'user') {
                  return (
                    <article key={message.message_id} className="turn user">
                      <p className="bubble">{message.text}</p>
                      {message.unreadable ? <p className="micro-status warn">{UNREADABLE_NOTE}</p> : null}
                      <time className="stamp" dateTime={message.created_at}>{formatClock(message.created_at)}</time>
                    </article>
                  )
                }
                return (
                  <article key={message.message_id} className="turn assistant">
                    <BrandMark size={32} />
                    <div className="turn-body">
                      {assistantHead(message.created_at)}
                      <ProcessPanel steps={message.request_id ? processByRequest[message.request_id] ?? [] : []} live={false} />
                      {message.result ? (
                        <ResultView api={api} onAsk={askCard} result={message.result} messageId={message.message_id} />
                      ) : message.text ? <p className="reply-text">{message.text}</p> : null}
                      {message.unreadable ? <p className="micro-status warn">{UNREADABLE_NOTE}</p> : null}
                      {message.error ? <ErrorView error={message.error} /> : null}
                      {message.status === 'pending' ? <p className="muted small" role="status">正在处理…</p> : null}
                      {message.status === 'failed' && message.error?.retryable && !blocking ? (
                        <div className="row">
                          <button type="button" className="button secondary small" onClick={() => retryHistoryMessage(message)}>再试一次</button>
                        </div>
                      ) : null}
                    </div>
                  </article>
                )
              })}

              {liveForActive ? (
                <>
                  {!hasLiveTurn(messages, liveForActive.clientMessageId) ? (
                    <article className="turn user">
                      <p className="bubble">{liveForActive.text}</p>
                    </article>
                  ) : null}
                  <article className={`turn assistant phase-${liveForActive.phase}`} aria-busy={isBlockingPhase(liveForActive.phase) && liveForActive.phase !== 'unconfirmed'}>
                    <BrandMark size={32} />
                    <div className="turn-body">
                      {assistantHead()}
                      {liveForActive.phase !== 'completed' ? (
                        <p className={`live-status phase-${liveForActive.phase}`} role="status">
                          {(liveForActive.phase === 'submitting' || liveForActive.phase === 'streaming' || liveForActive.phase === 'recovering')
                            ? <span className="typing" aria-hidden="true"><i /><i /><i /></span> : null}
                          {liveStatusText(liveForActive)}
                        </p>
                      ) : null}
                      <ProcessPanel steps={liveForActive.processSteps} live={liveForActive.phase === 'streaming' && !liveForActive.result} />
                      {liveForActive.result ? (
                        <ResultView api={api} onAsk={askCard} result={liveForActive.result} messageId={liveForActive.accepted?.assistant_message_id ?? null} />
                      ) : liveForActive.draftText ? <p className="reply-text streaming">{liveForActive.draftText}</p> : null}
                      {liveForActive.error ? <ErrorView error={liveForActive.error} /> : null}
                      {liveForActive.notice ? (
                        <p className="muted small">{liveForActive.notice}</p>
                      ) : null}
                      {liveForActive.phase === 'unconfirmed' ? (
                        <div className="row">
                          {liveForActive.reason === 'not_found' ? (
                            <button type="button" className="button primary small" onClick={retryOriginal}>用原编号重试</button>
                          ) : null}
                          <button
                            type="button"
                            className="button secondary small"
                            onClick={() => {
                              const record = pendingRef.current
                              if (record) void beginRecovery(record)
                            }}
                          >
                            重新查询
                          </button>
                        </div>
                      ) : null}
                      {liveForActive.phase === 'failed' ? (
                        <div className="row">
                          {liveForActive.error?.retryable ? (
                            <button type="button" className="button primary small" onClick={retryNew}>再试一次</button>
                          ) : null}
                          <button type="button" className="button secondary small" onClick={() => void refreshAfterTerminal(liveForActive.conversationId, liveForActive.clientMessageId)}>刷新历史</button>
                        </div>
                      ) : null}
                      {liveForActive.phase === 'completed' && liveForActive.notice ? (
                        <button type="button" className="button secondary small" onClick={() => void refreshAfterTerminal(liveForActive.conversationId, liveForActive.clientMessageId)}>刷新历史</button>
                      ) : null}
                    </div>
                  </article>
                </>
              ) : null}
            </div>
          </div>

          {activeId ? (
            <form className="composer" onSubmit={handleSubmit} aria-label="发送消息">
              {latestRec ? (
                <div className="quick" role="group" aria-label="接着最近一批推荐">
                  <span className="quick-label">接着这批</span>
                  {latestRecCards >= 2 ? (
                    <button type="button" className="chip-button" disabled={blocking || storage === null} onClick={() => sendQuick('第二个在哪？')}>第二个在哪？</button>
                  ) : null}
                  <button type="button" className="chip-button" disabled={blocking || storage === null} onClick={() => sendQuick('换一批')}>
                    <Icon name="refresh" size={14} /> 换一批
                  </button>
                </div>
              ) : null}
              <div className="composer-box">
                {reference || hasConditions(draftConditions) ? (
                  <div className="composer-tokens">
                    {draftConditions.meal ? (
                      <span className="token">
                        <Icon name="clock" size={14} /> {draftConditions.meal}
                        <button type="button" className="token-remove" onClick={() => removeDraft('meal')} aria-label={`去掉「${draftConditions.meal}」`}><Icon name="close" size={12} /></button>
                      </span>
                    ) : null}
                    {draftConditions.budgetYuan !== undefined ? (
                      <span className="token">
                        <Icon name="wallet" size={14} /> {draftConditions.budgetYuan} 元以内
                        <button type="button" className="token-remove" onClick={() => removeDraft('budgetYuan')} aria-label="去掉预算"><Icon name="close" size={12} /></button>
                      </span>
                    ) : null}
                    {reference ? (
                      <span className="token token-ref">
                        <Icon name="chat" size={14} /> 正在问「{reference.name}」
                        <button type="button" className="token-remove" onClick={() => setReference(null)} aria-label="取消引用"><Icon name="close" size={12} /></button>
                      </span>
                    ) : null}
                  </div>
                ) : null}
                <div className="composer-row">
                  <label className="sr-only" htmlFor="composer-input">消息内容</label>
                  <textarea
                    id="composer-input"
                    ref={composerRef}
                    name="message"
                    rows={1}
                    value={input}
                    onChange={(event) => setInput(event.target.value)}
                    onKeyDown={handleKeyDown}
                    placeholder={reference ? '想问这道菜什么？' : draftPhrase ? '还想补充什么？也可以直接发送' : '今天想吃什么？'}
                    aria-describedby="composer-help"
                    enterKeyHint="send"
                  />
                  <button type="submit" className="send-button" disabled={!canSend} aria-label="发送">
                    <Icon name="send" />
                  </button>
                </div>
              </div>
              <p id="composer-help" className={overLimit ? 'composer-help error' : draftPhrase ? 'composer-help preview' : 'composer-help'}>
                {overLimit
                  ? `已超过 ${MAX_TEXT} 字（${inputCount}）`
                  : draftPhrase
                    ? `将发送：${outgoing.trim() ? outgoing : draftPhrase}`
                    : 'Enter 发送 · Shift+Enter 换行 · 推荐按资料里的忌口核对'}
              </p>
            </form>
          ) : null}
        </section>

        <Sheet open={drawerOpen} onClose={() => setDrawerOpen(false)} labelledBy="drawer-title" side="left" className="drawer">
          <h2 id="drawer-title" className="sr-only">会话与菜单</h2>
          {sidebar}
        </Sheet>
        <Sheet open={searchOpen} onClose={() => setSearchOpen(false)} labelledBy="search-title">
          <MenuSearch api={api} onClose={() => setSearchOpen(false)} />
        </Sheet>
        <Sheet open={foodActions.detail !== null} onClose={foodActions.closeDetail} labelledBy="detail-title">
          {foodActions.detail ? (
            <FoodDetail
              key={`${foodActions.detail.foodId}:${foodActions.detail.snapshot?.messageId ?? ''}:${foodActions.detail.snapshot?.card.card_id ?? ''}`}
              api={api}
              foodId={foodActions.detail.foodId}
              snapshot={foodActions.detail.snapshot}
              onClose={foodActions.closeDetail}
            />
          ) : null}
        </Sheet>
      </div>
    </FoodActionsContext.Provider>
  )
}
