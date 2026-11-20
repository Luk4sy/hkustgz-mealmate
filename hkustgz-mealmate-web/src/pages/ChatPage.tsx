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
import { recoverTurn } from '../features/recovery.ts'
import { hasLiveTurn, mergeMessages } from '../features/history.ts'
import { createClientMessageId } from '../features/ids.ts'
import { describeError } from '../features/errors.ts'
import type {
  ChatError,
  ChatResult,
  Conversation,
  Message,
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

interface ChatPageProps {
  api: Api
  http: HttpClient
  token: string
  username: string
  storage: StorageLike | null
  onUnauthorized: () => void
}

type LivePhase = 'submitting' | 'streaming' | 'recovering' | 'unconfirmed' | 'failed' | 'completed'

interface LiveTurn {
  conversationId: string
  clientMessageId: string
  text: string
  phase: LivePhase
  accepted: Accepted | null
  result: ChatResult | null
  error: ChatError | null
  processSteps: string[]
  draftText: string
  reason: 'not_found' | 'query_failed' | 'timeout' | null
  notice: string | null
}

const PAGE_SIZE = 50
const MAX_TEXT = 4000

function isBlockingPhase(phase: LivePhase): boolean {
  return phase === 'submitting' || phase === 'streaming' || phase === 'recovering' || phase === 'unconfirmed'
}

function kindLabel(kind: string): string {
  switch (kind) {
    case 'recommendation': return '推荐'
    case 'clarification': return '需要确认'
    case 'answer': return '回答'
    case 'no_results': return '没有结果'
    default: return kind
  }
}

function formatTime(value: string): string {
  const date = new Date(value)
  if (Number.isNaN(date.getTime())) return value
  return date.toLocaleString('zh-CN', {
    month: '2-digit',
    day: '2-digit',
    hour: '2-digit',
    minute: '2-digit',
  })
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

function ProcessPanel({ steps, emptyText }: { steps: string[]; emptyText: string }): React.JSX.Element {
  return (
    <details className="process-panel">
      <summary>
        <span>处理过程</span>
        <span className="process-count">{steps.length > 0 ? `${steps.length} 条` : '展开'}</span>
      </summary>
      {steps.length > 0 ? (
        <ol className="process-list">
          {steps.map((step, index) => <li key={`${index}-${step}`}>{step}</li>)}
        </ol>
      ) : <p className="process-empty">{emptyText}</p>}
    </details>
  )
}

function textField(value: unknown): string | null {
  return typeof value === 'string' && value.trim() ? value : null
}

interface DisplayCard {
  key: string
  foodName: string
  variantName: string | null
  price: string
  restaurantName: string | null
  location: string | null
  reason: string | null
}

function toDisplayCard(value: unknown, index: number): DisplayCard | null {
  if (typeof value !== 'object' || value === null) return null
  const card = value as Record<string, unknown>
  const foodName = textField(card.food_name)
  if (!foodName) return null
  const price = typeof card.price_yuan === 'number' && Number.isFinite(card.price_yuan)
    ? `${card.currency === 'CNY' ? '¥' : ''}${card.price_yuan.toFixed(2)}`
    : '价格未知'
  return {
    key: textField(card.card_id) ?? String(index),
    foodName,
    variantName: textField(card.variant_name),
    price,
    restaurantName: textField(card.restaurant_name),
    location: textField(card.location),
    reason: textField(card.reason),
  }
}

function ResultCards({ cards }: { cards: unknown[] }): React.JSX.Element | null {
  const displayCards = cards.map(toDisplayCard).filter((card): card is DisplayCard => card !== null)
  if (displayCards.length === 0) return null
  return (
    <ul className="result-cards" aria-label="菜品卡片">
      {displayCards.map((card) => (
        <li key={card.key} className="food-card">
          <div className="card-image-placeholder" aria-hidden="true">暂无图片</div>
          <div className="card-body">
            <div className="card-heading">
              <strong>{card.foodName}</strong>
              <span className="card-price">{card.price}</span>
            </div>
            <p className="card-meta">
              {card.variantName ? `${card.variantName} · ` : ''}
              {card.restaurantName ?? '餐厅未知'}
              {card.location ? ` · ${card.location}` : ' · 位置未知'}
            </p>
            {card.reason ? <p className="card-reason">{card.reason}</p> : null}
          </div>
        </li>
      ))}
    </ul>
  )
}

function ResultDetails({ result }: { result: ChatResult }): React.JSX.Element {
  return (
    <div className="result-details">
      <div className="result-meta">
        <span className="kind-chip">{kindLabel(result.kind)}</span>
        {result.partial ? <span className="kind-chip partial">部分结果</span> : null}
      </div>
      {result.warnings.length > 0 ? (
        <ul className="warning-list">
          {result.warnings.map((warning, index) => <li key={index}>{warning}</li>)}
        </ul>
      ) : null}
      <ResultCards cards={result.cards} />
    </div>
  )
}

function ErrorDetails({ error }: { error: ChatError }): React.JSX.Element {
  return (
    <div className="inline-error">
      <strong>{error.code}</strong>
      <span>{error.message}</span>
    </div>
  )
}

export function ChatPage({ api, http, token, username, storage, onUnauthorized }: ChatPageProps): React.JSX.Element {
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
  const [messages, setMessages] = useState<Message[]>([])
  const [nextCursor, setNextCursor] = useState<string | null>(null)
  const [historyLoading, setHistoryLoading] = useState(false)
  const [historyError, setHistoryError] = useState<string | null>(null)
  const [historyAttempt, setHistoryAttempt] = useState(0)
  const [loadingOlder, setLoadingOlder] = useState(false)
  const [input, setInput] = useState('')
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
      setMessages([])
      setNextCursor(null)
      setHistoryLoading(false)
      setHistoryError(null)
      return
    }
    const controller = new AbortController()
    const seq = historySeqRef.current + 1
    historySeqRef.current = seq
    setHistoryLoading(true)
    setHistoryError(null)
    setMessages([])
    setNextCursor(null)
    api.listMessages(token, activeId, { limit: PAGE_SIZE }, controller.signal)
      .then((page) => {
        if (controller.signal.aborted || seq !== historySeqRef.current) return
        setMessages(page.items)
        setNextCursor(page.next_cursor)
        setHistoryLoading(false)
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

  useEffect(() => {
    const element = messageListRef.current
    if (!element) return
    element.scrollTop = element.scrollHeight
  }, [messages.length, live?.phase, live?.result, live?.error, historyLoading])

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

  function recoveryNote(reason: 'not_found' | 'query_failed' | 'timeout'): string {
    if (reason === 'not_found') return '服务端没有找到这条消息。你可以用原编号重试，或重新查询。'
    if (reason === 'query_failed') return '暂时无法查询服务端。请检查网络后重新查询，不要直接发送新消息。'
    return '查询次数或时间已达上限，消息可能仍在处理中。请稍后重新查询。'
  }

  async function refreshAfterTerminal(conversationId: string, clientMessageId: string): Promise<void> {
    try {
      const page = await api.listMessages(token, conversationId, { limit: PAGE_SIZE })
      if (!mountedRef.current) return
      if (activeIdRef.current === conversationId) {
        setMessages((current) => mergeMessages(current, page.items))
        setHistoryError(null)
      }
      const found = page.items.some((message) => message.client_message_id === clientMessageId)
      if (found) {
        setLive((current) => (current?.clientMessageId === clientMessageId ? null : current))
        if (activeIdRef.current === conversationId) {
          setNextCursor((current) => current ?? page.next_cursor)
        }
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

  async function sendMessage(text: string, existing?: PendingSend): Promise<void> {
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

    setLive({
      conversationId: record.conversationId,
      clientMessageId: record.clientMessageId,
      text: record.text,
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
        signal: controller.signal,
        handlers: {
          onAccepted: (accepted) => {
            requestIdByClientRef.current[record.clientMessageId] = accepted.request_id
            updateLive(record.clientMessageId, { phase: 'streaming', accepted })
            setInput((current) => (current === record.text ? '' : current))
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
      const page = await api.listMessages(token, activeId, { limit: PAGE_SIZE })
      if (activeIdRef.current !== activeId) return
      setMessages(page.items)
      setNextCursor(page.next_cursor)
      setHistoryError(null)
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

  async function handleLoadOlder(): Promise<void> {
    if (!activeId || !nextCursor || loadingOlder) return
    setLoadingOlder(true)
    try {
      const page = await api.listMessages(token, activeId, { limit: PAGE_SIZE, cursor: nextCursor })
      if (activeIdRef.current !== activeId) return
      setMessages((current) => mergeMessages(page.items, current))
      setNextCursor(page.next_cursor)
    } catch (error) {
      if (error instanceof UnauthorizedError) {
        onUnauthorizedRef.current()
        return
      }
      setNotice(`加载更早消息失败：${describeError(error)}`)
    } finally {
      setLoadingOlder(false)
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
    void sendMessage(current.text)
  }

  function retryHistoryMessage(index: number): void {
    for (let cursor = index - 1; cursor >= 0; cursor -= 1) {
      if (messages[cursor]?.role === 'user') {
        void sendMessage(messages[cursor].text)
        return
      }
    }
  }

  function handleSubmit(event: FormEvent<HTMLFormElement>): void {
    event.preventDefault()
    if (!canSend) return
    void sendMessage(input)
  }

  function handleKeyDown(event: KeyboardEvent<HTMLTextAreaElement>): void {
    if (event.key === 'Enter' && !event.shiftKey && !event.nativeEvent.isComposing && canSend) {
      event.preventDefault()
      void sendMessage(input)
    }
  }

  const liveForActive = live && live.conversationId === activeId ? live : null
  const liveLinkedRequestId = liveForActive
    ? messages.find((message) => message.role === 'user' && message.client_message_id === liveForActive.clientMessageId)?.request_id ?? null
    : null
  const crossConversationLive = live && live.conversationId !== activeId ? live : null
  const inputCount = Array.from(input).length
  const overLimit = inputCount > MAX_TEXT
  const blocking = liveForActive !== null && isBlockingPhase(liveForActive.phase)
  const canSend = storage !== null
    && activeId !== null
    && !blocking
    && !overLimit
    && input.trim().length > 0

  function liveStatusText(current: LiveTurn): string {
    if (current.phase === 'submitting') return '正在发送…'
    if (current.phase === 'streaming') {
      const latestStep = current.processSteps[current.processSteps.length - 1]
      return latestStep ? `正在回复：${latestStep}` : '正在回复…'
    }
    if (current.phase === 'recovering') return '正在确认结果…'
    if (current.phase === 'unconfirmed') return '暂时无法确认结果'
    if (current.phase === 'failed') return '这条消息处理失败'
    return '已收到结果'
  }

  return (
    <div className="chat-layout">
      <aside className="conversation-sidebar" aria-label="会话列表">
        <div className="sidebar-heading">
          <h2>会话</h2>
          <button type="button" className="button small primary" onClick={() => void handleCreateConversation()} disabled={creating}>
            {creating ? '新建中…' : '＋ 新会话'}
          </button>
        </div>
        {conversationsLoading ? <p className="muted">正在加载会话…</p> : null}
        {conversationsError ? (
          <div className="inline-error-block">
            <p className="form-error" role="alert">{conversationsError}</p>
            <button type="button" className="button small ghost" onClick={() => setConversationsAttempt((value) => value + 1)}>
              重试
            </button>
          </div>
        ) : null}
        {!conversationsLoading && !conversationsError && conversations.length === 0 ? (
          <p className="muted">还没有会话。新建一个，开始问今天吃什么。</p>
        ) : null}
        <ul className="conversation-list">
          {conversations.map((conversation) => (
            <li key={conversation.conversation_id}>
              <button
                type="button"
                className={conversation.conversation_id === activeId ? 'conversation-item active' : 'conversation-item'}
                onClick={() => selectConversation(conversation.conversation_id)}
                aria-current={conversation.conversation_id === activeId ? 'true' : undefined}
              >
                <span>{formatTime(conversation.created_at)}</span>
                <small>{conversation.conversation_id.slice(0, 8)}</small>
              </button>
            </li>
          ))}
        </ul>
      </aside>

      <section className="chat-panel" aria-labelledby="chat-title">
        <div className="chat-topbar">
          <div>
            <p className="eyebrow">MealMate 对话</p>
            <h1 id="chat-title">今天吃什么？</h1>
          </div>
          <div className="button-row compact">
            <button type="button" className="button small ghost" onClick={() => void handleRefreshHistory()} disabled={!activeId || refreshing}>
              {refreshing ? '刷新中…' : '刷新历史'}
            </button>
            <button type="button" className="button small primary" onClick={() => void handleCreateConversation()} disabled={creating}>
              {creating ? '新建中…' : '新会话'}
            </button>
          </div>
        </div>

        <div className="mobile-conversation-picker">
          <label className="field inline-field">
            <span>当前会话</span>
            <select
              value={activeId ?? ''}
              onChange={(event) => selectConversation(event.target.value)}
              disabled={conversationsLoading}
            >
              {activeId && !conversations.some((item) => item.conversation_id === activeId) ? (
                <option value={activeId}>{formatTime(initialConversation ?? '') || '已保存的会话'}</option>
              ) : null}
              {conversations.map((conversation) => (
                <option key={conversation.conversation_id} value={conversation.conversation_id}>
                  {formatTime(conversation.created_at)} · {conversation.conversation_id.slice(0, 8)}
                </option>
              ))}
              {!activeId && conversations.length === 0 ? <option value="">还没有会话</option> : null}
            </select>
          </label>
        </div>

        {notice ? (
          <div className="notice-banner" role="status">
            <span>{notice}</span>
            <button type="button" className="link-button" onClick={() => setNotice(null)}>关闭</button>
          </div>
        ) : null}

        {crossConversationLive ? (
          <div className="notice-banner attention" role="status">
            <span>
              {crossConversationLive.phase === 'unconfirmed'
                ? '另一个会话有未确认的消息。'
                : crossConversationLive.phase === 'failed'
                  ? '另一个会话有一条失败的消息。'
                  : '另一个会话还有一条消息待处理。'}
            </span>
            <button type="button" className="link-button" onClick={() => selectConversation(crossConversationLive.conversationId)}>
              回到该会话
            </button>
          </div>
        ) : null}

        {!activeId ? (
          <div className="chat-empty">
            <h2>先创建一个会话</h2>
            <p>创建后就可以描述口味、预算和忌口，向 MealMate 提问。</p>
            <button type="button" className="button primary" onClick={() => void handleCreateConversation()} disabled={creating}>
              {creating ? '正在创建…' : '新建会话'}
            </button>
          </div>
        ) : (
          <>
            <div className="message-list" ref={messageListRef} aria-live="polite">
              {historyLoading ? (
                <div className="history-loading" role="status">
                  <div className="spinner" aria-hidden="true" />
                  正在加载历史…
                </div>
              ) : null}
              {historyError ? (
                <div className="inline-error-block">
                  <p className="form-error" role="alert">{historyError}</p>
                  <button type="button" className="button small ghost" onClick={() => setHistoryAttempt((value) => value + 1)}>
                    重新加载
                  </button>
                </div>
              ) : null}
              {!historyLoading && !historyError && nextCursor ? (
                <button type="button" className="load-older" onClick={() => void handleLoadOlder()} disabled={loadingOlder}>
                  {loadingOlder ? '加载中…' : '加载更早消息'}
                </button>
              ) : null}
              {!historyLoading && !historyError && messages.length === 0 && !liveForActive ? (
                <div className="chat-empty inline">
                  <p>还没有消息。可以先说说想吃什么、预算多少，以及有哪些忌口。</p>
                </div>
              ) : null}

              {messages.map((message, index) => {
                // After a refresh the pending assistant row is already in history.
                // Keep the live assistant panel (it carries the recovery status)
                // instead of rendering both placeholders.
                if (liveLinkedRequestId && message.role === 'assistant' && message.status === 'pending'
                  && message.request_id === liveLinkedRequestId) return null
                const isUser = message.role === 'user'
                const shownText = !isUser && message.result?.text ? message.result.text : message.text
                return (
                  <article key={message.message_id} className={isUser ? 'message-row user' : 'message-row assistant'}>
                    <div className="message-meta">
                      <span>{isUser ? '我' : 'MealMate'}</span>
                      <time dateTime={message.created_at}>{formatTime(message.created_at)}</time>
                    </div>
                    <div className={isUser ? 'message-bubble user-bubble' : 'message-bubble assistant-bubble'}>
                      {isUser ? <p>{shownText}</p> : (
                        <>
                          <ProcessPanel
                            steps={message.request_id ? processByRequest[message.request_id] ?? [] : []}
                            emptyText="历史记录未保留本轮处理过程。"
                          />
                          {shownText ? <p className="message-text">{shownText}</p> : null}
                        </>
                      )}
                      {message.result ? <ResultDetails result={message.result} /> : null}
                      {message.error ? <ErrorDetails error={message.error} /> : null}
                      {message.status === 'pending' ? <p className="pending-note">正在处理…</p> : null}
                      {!isUser && message.status === 'failed' && message.error?.retryable && !blocking ? (
                        <button type="button" className="button small ghost" onClick={() => retryHistoryMessage(index)}>
                          再次尝试
                        </button>
                      ) : null}
                    </div>
                  </article>
                )
              })}

              {liveForActive ? (
                <>
                  {!hasLiveTurn(messages, liveForActive.clientMessageId) ? (
                    <article className="message-row user">
                      <div className="message-meta"><span>我</span><time>{formatTime(new Date().toISOString())}</time></div>
                      <div className="message-bubble user-bubble"><p>{liveForActive.text}</p></div>
                    </article>
                  ) : null}
                  <article className="message-row assistant">
                    <div className="message-meta">
                      <span>MealMate</span>
                      <span className={`live-status phase-${liveForActive.phase}`}>{liveStatusText(liveForActive)}</span>
                    </div>
                    <div className="message-bubble assistant-bubble">
                      <ProcessPanel steps={liveForActive.processSteps} emptyText="等待服务端返回处理步骤…" />
                      {liveForActive.draftText ? (
                        <p className="stream-text">{liveForActive.draftText}</p>
                      ) : null}
                      {(liveForActive.phase === 'submitting' || liveForActive.phase === 'streaming' || liveForActive.phase === 'recovering')
                        && !liveForActive.draftText && !liveForActive.result && !liveForActive.error ? (
                          <div className="working" role="status">
                            <div className="spinner" aria-hidden="true" />
                            <span>
                              {liveForActive.notice
                                ?? liveForActive.processSteps[liveForActive.processSteps.length - 1]
                                ?? '正在等待服务端回复…'}
                            </span>
                          </div>
                        ) : null}
                      {liveForActive.result ? <ResultDetails result={liveForActive.result} /> : null}
                      {liveForActive.error ? <ErrorDetails error={liveForActive.error} /> : null}
                      {liveForActive.notice && (liveForActive.phase === 'unconfirmed' || liveForActive.phase === 'completed') ? (
                        <p className="recovery-note">{liveForActive.notice}</p>
                      ) : null}
                      {liveForActive.phase === 'unconfirmed' ? (
                        <div className="button-row compact">
                          {liveForActive.reason === 'not_found' ? (
                            <button type="button" className="button small primary" onClick={retryOriginal}>
                              用原编号重试
                            </button>
                          ) : null}
                          <button
                            type="button"
                            className="button small ghost"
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
                        <div className="button-row compact">
                          {liveForActive.error?.retryable ? (
                            <button type="button" className="button small primary" onClick={retryNew}>
                              再次尝试
                            </button>
                          ) : null}
                          <button
                            type="button"
                            className="button small ghost"
                            onClick={() => void refreshAfterTerminal(liveForActive.conversationId, liveForActive.clientMessageId)}
                          >
                            刷新历史
                          </button>
                        </div>
                      ) : null}
                      {liveForActive.phase === 'completed' && liveForActive.notice ? (
                        <button
                          type="button"
                          className="button small ghost"
                          onClick={() => void refreshAfterTerminal(liveForActive.conversationId, liveForActive.clientMessageId)}
                        >
                          刷新历史
                        </button>
                      ) : null}
                    </div>
                  </article>
                </>
              ) : null}
            </div>

            <form className="composer" onSubmit={handleSubmit} aria-label="发送消息">
              <label className="sr-only" htmlFor="composer-input">消息内容</label>
              <textarea
                id="composer-input"
                name="message"
                rows={2}
                value={input}
                onChange={(event) => setInput(event.target.value)}
                onKeyDown={handleKeyDown}
                placeholder="说说你想吃什么，例如：预算 20 元，不吃辣，想吃面。"
                aria-describedby="composer-help"
              />
              <div className="composer-footer">
                <span id="composer-help" className={overLimit ? 'field-help error' : 'field-help'}>
                  {inputCount}/{MAX_TEXT} · Enter 发送，Shift+Enter 换行
                </span>
                <button type="submit" className="button primary" disabled={!canSend}>
                  发送
                </button>
              </div>
            </form>
          </>
        )}
      </section>
    </div>
  )
}
