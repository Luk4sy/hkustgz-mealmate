import { href } from '../../app/routes.ts'
import type { Comparison } from '../../contracts/domain.ts'
import { useI18n } from '../../i18n/I18n.tsx'
import { Icon } from '../common/Icon.tsx'

/**
 * Structured comparison. Rows whose values differ are emphasised; the
 * favoured cell in a row is highlighted; the suggested subject is marked.
 */
export function ComparisonTable({ comparison }: { comparison: Comparison }): React.JSX.Element {
  const { t } = useI18n()
  const { subjects, rows, pick } = comparison
  return (
    <section className="block block-compare" aria-label={`${t('compare.title')} · ${comparison.title}`}>
      <div className="compare-scroll">
        <table className="compare" style={{ ['--cols' as string]: subjects.length }}>
          <caption className="sr-only">{comparison.title}</caption>
          <thead>
            <tr>
              <th scope="col" className="compare-corner">{t('compare.item')}</th>
              {subjects.map((s, i) => (
                <th key={s.ref.id} scope="col" className={i === pick ? 'is-pick' : ''}>
                  {i === pick ? <span className="pick-tag"><Icon name="sparkle" size={12} /> {t('compare.pick')}</span> : null}
                  <a className="compare-subject" href={href(s.ref.kind === 'dish' ? { name: 'dish', id: s.ref.id } : { name: 'restaurant', id: s.ref.id })}>{s.label}</a>
                  {s.sublabel ? <span className="compare-sub">{s.sublabel}</span> : null}
                </th>
              ))}
            </tr>
          </thead>
          <tbody>
            {rows.map(row => (
              <tr key={row.label} className={row.differs ? 'differs' : 'same'}>
                <th scope="row">
                  {row.label}
                  {row.differs ? <span className="sr-only">（{t('compare.differs')}）</span> : null}
                </th>
                {row.values.map((value, i) => (
                  <td key={i} className={`${i === row.best ? 'is-best' : ''}${i === pick ? ' in-pick' : ''}${value === null ? ' is-unknown' : ''}`}>
                    {value ?? t('compare.unknown')}
                  </td>
                ))}
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      {comparison.summary ? (
        <div className="compare-summary">
          <p className="mini-label">{t('compare.summary')}</p>
          <p>{comparison.summary}</p>
        </div>
      ) : null}
    </section>
  )
}
