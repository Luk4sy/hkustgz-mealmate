import { useEffect, useRef, useState } from 'react'
import { navigate } from '../app/routes.ts'
import type { UserMessage } from '../contracts/agent.ts'
import { useI18n } from '../i18n/I18n.tsx'
import { useAgent } from '../state/AgentProvider.tsx'
import { EmptyState, ErrorState, LoadingState } from '../components/common/Bits.tsx'
import { Mascot } from '../components/common/BrandArt.tsx'
import { Icon } from '../components/common/Icon.tsx'
import { Composer } from '../components/agent/Composer.tsx'
import { ConditionBar } from '../components/agent/ConditionBar.tsx'
import { MessageStream } from '../components/agent/MessageStream.tsx'

export function AgentPage({ conversationId }: { conversationId: string | null }): React.JSX.Element {
  const { t } = useI18n()
  const { adapter, state, actions } = useAgent()
  const [draft, setDraft] = useState('')
  const [starting, setStarting] = useState(false)
  const [startError, setStartError] = useState<string | null>(null)
  const inputRef = useRef<HTMLTextAreaElement | null>(null)
  const endRef = useRef<HTMLDivElement | null>(null)
  const entry = conversationId ? state.conversations[conversationId] : undefined
  const conversation = entry?.data ?? null
  const active = conversationId ? state.activeRuns[conversationId] : undefined
  const running = Boolean(active)
  const lastMessage = conversation?.messages.at(-1)
  const resolving = adapter.mode === 'http' && lastMessage?.role === 'assistant' && lastMessage.run.status === 'interrupted'
  const scrollKey = lastMessage ? `${conversation?.messages.length}:${lastMessage.role === 'assistant' ? `${lastMessage.text.length}:${lastMessage.blocks.length}:${lastMessage.run.status}:${lastMessage.run.activities.length}` : ''}` : ''

  useEffect(() => {
    if (conversationId && !entry) actions.loadConversation(conversationId)
  }, [conversationId, entry, actions])

  useEffect(() => {
    endRef.current?.scrollIntoView({ block: 'end', behavior: 'smooth' })
  }, [scrollKey])

  useEffect(() => { setDraft(''); setStartError(null) }, [conversationId])

  async function submit(text = draft): Promise<void> {
    const message = text.trim()
    if (!message) return
    const context = state.draftContext
    if (!conversationId) {
      setStarting(true)
      setStartError(null)
      try {
        const id = await actions.startConversation(message, context)
        actions.clearContext()
        setDraft('')
        navigate({ name: 'agent', conversationId: id })
      } catch (error) {
        setStartError(t('home.startFailed', { error: error instanceof Error ? error.message : String(error) }))
      } finally {
        setStarting(false)
      }
      return
    }
    if (running || resolving || entry?.status === 'loading') return
    actions.send(conversationId, message, context)
    actions.clearContext()
    setDraft('')
  }

  function recover(): void {
    if (conversationId && !running) actions.loadConversation(conversationId)
  }

  function retry(source: UserMessage, originalId = false): void {
    if (!conversationId || running) return
    actions.send(conversationId, source.text, source.context, originalId ? source.clientMessageId : undefined)
  }

  const composer = (
    <Composer
      inputRef={inputRef}
      value={draft}
      onChange={setDraft}
      onSubmit={() => { void submit() }}
      placeholder={conversation?.messages.length ? t('composer.placeholder') : t('composer.placeholderNew')}
      context={state.draftContext}
      onRemoveContext={actions.removeContext}
      running={running}
      onStop={active?.runId && conversationId ? () => {
        void actions.cancel(conversationId).catch(error => setStartError(t('agent.cancelFailed', { error: error instanceof Error ? error.message : String(error) })))
      } : undefined}
      disabled={starting || resolving || entry?.status === 'loading'}
      autoFocus
    />
  )

  if (!conversationId || (conversation && conversation.messages.length === 0 && !running)) {
    return (
      <div className="page agent-page is-empty">
        <div className="agent-empty">
          <Mascot width={168} className="agent-empty-mascot" />
          <h1 className="agent-empty-title">{t('agent.emptyTitle')}</h1>
          <p className="agent-empty-lead">{t('agent.emptyLead')}</p>
          <div className="agent-empty-composer">
            {composer}
            {startError ? <ErrorState message={startError} /> : null}
          </div>
          <div className="suggestions is-centered">
            {(['home.s1', 'home.s2', 'home.s3'] as const).map(key => (
              <button key={key} type="button" className="suggestion" disabled={starting} onClick={() => { void submit(t(key)) }}>{t(key)}</button>
            ))}
          </div>
        </div>
      </div>
    )
  }

  if (!conversation) {
    if (entry?.status === 'missing') {
      return (
        <div className="page agent-page">
          <EmptyState title={t('agent.notFound')}>
            <a className="btn btn-ghost" href="#/"><Icon name="back" size={15} /> {t('agent.back')}</a>
          </EmptyState>
        </div>
      )
    }
    if (entry?.status === 'error') {
      return <div className="page agent-page"><ErrorState message={t('agent.loadFailed', { error: entry.error ?? '' })} onRetry={() => actions.loadConversation(conversationId)} /></div>
    }
    return <div className="page agent-page"><LoadingState label={t('agent.loading')} /></div>
  }

  return (
    <div className="page agent-page">
      <header className="agent-header">
        <div className="agent-header-row">
          <h1 className="agent-title">{conversation.title || t('nav.untitled')}</h1>
          <span className={`run-pill${running ? ' is-live' : ''}`} aria-live="polite">
            {running ? <><span className="live-dot" aria-hidden="true" />{t('run.running')}</> : null}
          </span>
        </div>
        <ConditionBar conditions={conversation.conditions} disabled={running} onSay={(text) => { void submit(text) }} />
      </header>
      <div className="agent-scroll">
        <div className="thread">
          <MessageStream messages={conversation.messages} onSuggestion={(text) => { void submit(text) }} onRetry={retry} onRecover={adapter.mode === 'http' ? recover : undefined} />
          <div ref={endRef} />
        </div>
      </div>
      <div className="agent-dock">
        <div className="thread">{composer}{startError ? <ErrorState message={startError} /> : null}</div>
      </div>
    </div>
  )
}
