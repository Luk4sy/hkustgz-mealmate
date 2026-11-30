import { useState } from 'react'
import { RUN_STAGES, isTerminal } from '../../contracts/agent.ts'
import type { Run } from '../../contracts/agent.ts'
import { useI18n } from '../../i18n/I18n.tsx'
import { Spinner } from '../common/Bits.tsx'
import { Icon } from '../common/Icon.tsx'

/**
 * Execution progress: user-facing stages and safe tool summaries only.
 * While running it is expanded; once finished it folds into one line.
 */
export function RunProgress({ run }: { run: Run }): React.JSX.Element | null {
  const { t } = useI18n()
  const [expanded, setExpanded] = useState(false)
  const done = isTerminal(run.status)
  if (run.status === 'completed' && run.activities.length === 0) return null

  const stageIndex = run.stage ? RUN_STAGES.indexOf(run.stage) : -1
  const seconds = run.finishedAt && run.startedAt ? Math.max(0.1, (Date.parse(run.finishedAt) - Date.parse(run.startedAt)) / 1000) : null
  const open = !done || expanded

  return (
    <section className={`progress status-${run.status}${open ? ' is-open' : ''}`} aria-label={t('run.progressLabel')}>
      {done ? (
        <button type="button" className="progress-summary" aria-expanded={expanded} onClick={() => setExpanded(v => !v)}>
          <Icon name={run.status === 'completed' ? 'check' : run.status === 'cancelled' ? 'stop' : 'alert'} size={14} />
          <span>{t(`run.${run.status}`)}</span>
          {run.activities.length ? <span className="muted">· {t('run.steps', { count: run.activities.length })}</span> : null}
          {seconds !== null ? <span className="muted">· {t('run.seconds', { seconds: seconds.toFixed(1) })}</span> : null}
          <Icon name="chevronDown" size={14} className={expanded ? 'is-flipped' : ''} />
          <span className="sr-only">{expanded ? t('run.hideSteps') : t('run.showSteps')}</span>
        </button>
      ) : (
        <ol className="stages" aria-live="polite">
          {RUN_STAGES.map((stage, i) => {
            const state = i < stageIndex ? 'done' : i === stageIndex ? 'current' : 'todo'
            return (
              <li key={stage} className={`stage is-${state}`} aria-current={state === 'current' ? 'step' : undefined}>
                <span className="stage-dot" aria-hidden="true">{state === 'done' ? <Icon name="check" size={11} /> : null}</span>
                <span className="stage-label">{t(`stage.${stage}`)}</span>
              </li>
            )
          })}
        </ol>
      )}
      {open && run.activities.length > 0 ? (
        <ul className="activities">
          {run.activities.map(activity => (
            <li key={activity.id} className={`activity is-${activity.status}`}>
              <span className="activity-icon" aria-hidden="true">
                {activity.status === 'running' ? <Spinner /> : <Icon name={activity.status === 'done' ? 'check' : 'close'} size={13} />}
              </span>
              <span className="activity-label">{activity.label}</span>
              {activity.detail ? <span className="activity-detail">{activity.detail}</span> : null}
            </li>
          ))}
        </ul>
      ) : null}
      {!done && run.status === 'queued' ? <p className="progress-queued">{t('run.queued')}</p> : null}
    </section>
  )
}
