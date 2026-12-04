import { entityKey } from '../../contracts/domain.ts'
import type { ResultBlock } from '../../contracts/domain.ts'
import type { AssistantMessage, ChatMessage, UserMessage } from '../../contracts/agent.ts'
import { isTerminal } from '../../contracts/agent.ts'
import { useI18n } from '../../i18n/I18n.tsx'
import { AgentMark, Icon } from '../common/Icon.tsx'
import { ComparisonTable } from '../recommendation/ComparisonTable.tsx'
import { DishBatch } from '../recommendation/DishCard.tsx'
import { RestaurantList } from '../recommendation/RestaurantList.tsx'
import { ContextChip } from './ContextChip.tsx'
import { RunProgress } from './RunProgress.tsx'

/** `historical`: the block was restored from saved history, not produced in this tab. */
export function BlockView({ block, historical = false }: { block: ResultBlock; historical?: boolean }): React.JSX.Element {
  switch (block.type) {
    case 'dishes':
      return <DishBatch items={block.items} batch={block.batch} alternative={block.alternative} />
    case 'restaurants':
      return <RestaurantList items={block.items} alternative={block.alternative} historical={historical} />
    case 'comparison':
      return <ComparisonTable comparison={block.comparison} />
    case 'notice':
      return (
        <p className={`notice is-${block.tone}`}>
          <Icon name={block.tone === 'warning' ? 'alert' : 'info'} size={15} />
          <span>{block.text}</span>
        </p>
      )
  }
}

function UserBubble({ message }: { message: UserMessage }): React.JSX.Element {
  const { t } = useI18n()
  return (
    <li className="turn turn-user">
      <div className="user-bubble">
        <span className="sr-only">{t('agent.you')}：</span>
        {message.context.length ? (
          <ul className="bubble-context" aria-label={t('agent.context')}>
            {message.context.map(ref => <li key={entityKey(ref)}><ContextChip entity={ref} /></li>)}
          </ul>
        ) : null}
        <p className="user-text">{message.text}</p>
      </div>
    </li>
  )
}

function AssistantTurn({ message, isLast, onSuggestion, onRetry, onRecover }: {
  message: AssistantMessage
  isLast: boolean
  onSuggestion: (text: string) => void
  onRetry: (originalId?: boolean) => void
  onRecover?: () => void
}): React.JSX.Element {
  const { t } = useI18n()
  const { run } = message
  const terminal = isTerminal(run.status)
  const typing = !terminal && message.text === '' && run.stage === 'composing'
  return (
    <li className={`turn turn-agent status-${run.status}`}>
      <div className="agent-avatar"><AgentMark size={28} /></div>
      <div className="agent-body">
        <p className="agent-name">{t('agent.assistant')}</p>
        <RunProgress run={run} />
        {message.text ? (
          <p className="agent-text" aria-live={terminal ? undefined : 'polite'}>
            {message.text}
            {!terminal ? <span className="caret" aria-hidden="true" /> : null}
          </p>
        ) : typing ? <span className="typing" aria-hidden="true"><i /><i /><i /></span> : null}
        {/* Runs started in this tab carry a start time; restored history does not. */}
        {message.blocks.map((block, i) => <BlockView key={i} block={block} historical={run.startedAt === null} />)}
        {run.status === 'failed' ? (
          <div className="run-alert" role="alert">
            <Icon name="alert" size={16} />
            <span>{run.error?.message ?? t('run.failed')}</span>
            {run.error?.retryable !== false ? <button type="button" className="btn btn-ghost btn-sm" onClick={() => onRetry()}>{t('agent.retry')}</button> : null}
          </div>
        ) : null}
        {run.status === 'cancelled' ? (
          <p className="run-note">
            <span>{t('agent.stopped')}</span>
            {isLast ? <button type="button" className="btn btn-link btn-sm" onClick={() => onRetry()}>{t('agent.resend')}</button> : null}
          </p>
        ) : null}
        {run.status === 'interrupted' ? (
          <div className="run-alert is-soft" role="status">
            <Icon name="info" size={16} />
            <span>{t(onRecover ? 'agent.recoverHint' : 'agent.interrupted')}</span>
            <button type="button" className="btn btn-ghost btn-sm" onClick={onRecover ?? (() => onRetry())}>{t(onRecover ? 'agent.recover' : 'agent.resend')}</button>
            {onRecover && run.id === null ? (
              <button type="button" className="btn btn-ghost btn-sm" onClick={() => onRetry(true)}>{t('agent.retryOriginal')}</button>
            ) : null}
          </div>
        ) : null}
        {isLast && run.status === 'completed' && message.suggestions.length > 0 ? (
          <div className="suggestions" role="group" aria-label={t('agent.followUps')}>
            {message.suggestions.map(s => (
              <button key={s} type="button" className="suggestion" onClick={() => onSuggestion(s)}>{s}</button>
            ))}
          </div>
        ) : null}
      </div>
    </li>
  )
}

export function MessageStream({ messages, onSuggestion, onRetry, onRecover }: {
  messages: ChatMessage[]
  onSuggestion: (text: string) => void
  onRetry: (message: UserMessage, originalId?: boolean) => void
  onRecover?: () => void
}): React.JSX.Element {
  const lastAssistant = [...messages].reverse().find(m => m.role === 'assistant')
  return (
    <ol className="stream">
      {messages.map((m) => {
        if (m.role === 'user') return <UserBubble key={m.clientMessageId} message={m} />
        const source = messages.find((u): u is UserMessage => u.role === 'user' && u.clientMessageId === m.replyTo)
        return (
          <AssistantTurn
            key={`a:${m.replyTo}`}
            message={m}
            isLast={m === lastAssistant}
            onSuggestion={onSuggestion}
            onRecover={onRecover}
            onRetry={originalId => { if (source) onRetry(source, originalId) }}
          />
        )
      })}
    </ol>
  )
}
