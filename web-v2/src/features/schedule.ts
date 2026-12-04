import type { Locale, Restaurant, ScheduleEntry } from '../contracts/domain.ts'

const DAYS: Record<Locale, string[]> = {
  zh: ['周一', '周二', '周三', '周四', '周五', '周六', '周日'],
  en: ['Mon', 'Tue', 'Wed', 'Thu', 'Fri', 'Sat', 'Sun'],
}
const WORDS: Record<Locale, { daily: string; through: string; list: string; rows: string; closed: (days: string) => string }> = {
  zh: { daily: '每天', through: '至', list: '、', rows: '；', closed: days => `${days}休息` },
  en: { daily: 'Daily', through: '–', list: ', ', rows: '; ', closed: days => `Closed ${days}` },
}

const isDay = (d: number) => Number.isSafeInteger(d) && d >= 1 && d <= 7
const isMinute = (m: number | null): m is number => m !== null && Number.isSafeInteger(m) && m >= 0 && m <= 1440

/** Only parsed rows with known weekdays and a real time span are an established schedule. */
export function establishedRows(rows: ScheduleEntry[]): ScheduleEntry[] {
  return rows.filter(r => r.parseStatus === 'parsed' && r.weekdays.length > 0 && r.weekdays.every(isDay) &&
    isMinute(r.startMinute) && isMinute(r.endMinute) && r.startMinute !== r.endMinute)
}

function clock(minute: number): string {
  return `${String(Math.floor(minute / 60)).padStart(2, '0')}:${String(minute % 60).padStart(2, '0')}`
}

/** "周一至周五", "周六、周日", "每天". Weekdays are Monday 1 … Sunday 7. */
export function weekdayText(days: number[], locale: Locale): string {
  const words = WORDS[locale]
  const sorted = [...new Set(days.filter(isDay))].sort((a, b) => a - b)
  if (sorted.length === 7) return words.daily
  const runs: number[][] = []
  for (const d of sorted) {
    const last = runs.at(-1)
    if (last && d === last[last.length - 1] + 1) last.push(d)
    else runs.push([d])
  }
  return runs.map(run => run.length >= 3
    ? `${DAYS[locale][run[0] - 1]}${words.through}${DAYS[locale][run[run.length - 1] - 1]}`
    : run.map(d => DAYS[locale][d - 1]).join(words.list)).join(words.list)
}

/**
 * Recorded weekly hours as one line, e.g. "每天 08:00–21:00" or
 * "周一至周五 10:30–14:00、16:30–20:00；周三休息". `null` when nothing is established.
 */
export function scheduleText(rows: ScheduleEntry[], closedWeekdays: number[], locale: Locale): string | null {
  const words = WORDS[locale]
  const groups = new Map<string, { days: number[]; spans: string[] }>()
  for (const row of establishedRows(rows)) {
    const days = [...new Set(row.weekdays)].sort((a, b) => a - b)
    const key = days.join(',')
    const span = `${clock(row.startMinute as number)}–${clock(row.endMinute as number)}${row.daypart ? (locale === 'zh' ? `（${row.daypart}）` : ` (${row.daypart})`) : ''}`
    const group = groups.get(key) ?? { days, spans: [] }
    group.spans.push(span)
    groups.set(key, group)
  }
  const parts = [...groups.values()].map(g => `${weekdayText(g.days, locale)} ${g.spans.join(words.list)}`)
  const closed = closedWeekdays.filter(isDay)
  if (closed.length) parts.push(words.closed(weekdayText(closed, locale)))
  return parts.length && groups.size ? parts.join(words.rows) : null
}

/** Recorded hours as text: the stored string, else the formatted weekly schedule. */
export function hoursText(r: Restaurant, locale: Locale): string | null {
  return r.hours ?? (r.schedule ? scheduleText(r.schedule, r.closedWeekdays ?? [], locale) : null)
}
