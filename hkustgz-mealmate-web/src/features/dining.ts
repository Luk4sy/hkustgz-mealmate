import type { Conversation } from '../types/api.ts'
import { shanghaiDate } from './format.ts'

/**
 * Client-only dining context. Nothing here is server state: the meal period is
 * read from the campus clock, and conditions are words the user adds to the
 * next message. The server only ever sees the composed message text.
 */

export type MealWord = '早餐' | '午饭' | '下午茶' | '晚饭' | '夜宵'

export const MEAL_WORDS: readonly MealWord[] = ['早餐', '午饭', '下午茶', '晚饭', '夜宵']
export const BUDGET_STEPS: readonly number[] = [12, 15, 20, 30]

/** Minutes since midnight on the campus clock (Asia/Shanghai, UTC+8, no DST). */
export function campusMinutes(now: Date): number {
  const shifted = new Date(now.getTime() + 8 * 60 * 60 * 1000)
  return shifted.getUTCHours() * 60 + shifted.getUTCMinutes()
}

/** The meal a student most likely means right now, by campus time. */
export function mealWordAt(now: Date): MealWord {
  const minutes = campusMinutes(now)
  if (minutes >= 5 * 60 && minutes < 10 * 60 + 30) return '早餐'
  if (minutes < 14 * 60 && minutes >= 10 * 60 + 30) return '午饭'
  if (minutes >= 14 * 60 && minutes < 16 * 60 + 30) return '下午茶'
  if (minutes >= 16 * 60 + 30 && minutes < 21 * 60) return '晚饭'
  return '夜宵'
}

export function campusClock(now: Date): string {
  const minutes = campusMinutes(now)
  return `${String(Math.floor(minutes / 60)).padStart(2, '0')}:${String(minutes % 60).padStart(2, '0')}`
}

export interface MealConditions {
  meal?: MealWord
  budgetYuan?: number
}

export function hasConditions(conditions: MealConditions): boolean {
  return conditions.meal !== undefined || conditions.budgetYuan !== undefined
}

/** Plain words, as a student would type them: "午饭，15 元以内". */
export function conditionPhrase(conditions: MealConditions): string {
  const parts: string[] = []
  if (conditions.meal) parts.push(conditions.meal)
  if (conditions.budgetYuan !== undefined) parts.push(`${conditions.budgetYuan} 元以内`)
  return parts.join('，')
}

/**
 * The exact text that will be sent. The conditions are visible in the composer
 * before sending and appear verbatim in the user's bubble afterwards.
 */
export function composeMessage(conditions: MealConditions, text: string): string {
  const phrase = conditionPhrase(conditions)
  const body = text.trim()
  if (!phrase) return text
  if (!body) return phrase
  return `${phrase}，${body}`
}

/** A short, single-line preview of free-text preferences. */
export function preview(text: string | null, max = 18): string | null {
  if (!text) return null
  const line = text.replace(/\s+/g, ' ').trim()
  if (!line) return null
  const chars = Array.from(line)
  return chars.length > max ? `${chars.slice(0, max).join('')}…` : line
}

export interface ConversationGroup {
  label: string
  items: Conversation[]
}

function dayLabel(day: string, today: string, yesterday: string): string {
  if (day === today) return '今天'
  if (day === yesterday) return '昨天'
  const [year, month, date] = day.split('-').map(Number)
  const [thisYear] = today.split('-').map(Number)
  return year === thisYear ? `${month} 月 ${date} 日` : `${year} 年 ${month} 月 ${date} 日`
}

/** Groups conversations by campus day, keeping the server order inside and across groups. */
export function groupConversations(items: readonly Conversation[], now: Date): ConversationGroup[] {
  const today = shanghaiDate(now)
  const yesterday = shanghaiDate(new Date(now.getTime() - 24 * 60 * 60 * 1000))
  const groups: ConversationGroup[] = []
  const byLabel = new Map<string, ConversationGroup>()
  for (const item of items) {
    const created = new Date(item.created_at)
    const label = Number.isNaN(created.getTime()) ? '时间未知' : dayLabel(shanghaiDate(created), today, yesterday)
    let group = byLabel.get(label)
    if (!group) {
      group = { label, items: [] }
      byLabel.set(label, group)
      groups.push(group)
    }
    group.items.push(item)
  }
  return groups
}
