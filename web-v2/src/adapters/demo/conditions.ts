import type { Condition } from '../../contracts/domain.ts'
import { TASTE_EN } from '../../i18n/messages.ts'

/**
 * Demo-only condition reading. The real assistant understands language on
 * the server; this keyword reader only exists so the demo can show how
 * conditions appear, change and carry over in the conversation header.
 */

const MEALS: Array<[RegExp, string]> = [
  [/早餐|早饭|breakfast/i, 'breakfast'],
  [/午饭|午餐|中午|lunch/i, 'lunch'],
  [/晚饭|晚餐|晚上|dinner/i, 'dinner'],
  [/夜宵|宵夜|late[- ]night|midnight/i, 'late'],
]

const TASTES: Array<[RegExp, string]> = [
  [/清淡|light|mild/i, '清淡'],
  [/热乎|热的|暖和|warm|hot food/i, '热食'],
  [/(?<!不)辣|spicy/i, '辣'],
  [/素食|吃素|vegetarian|veggie/i, '素'],
  [/(?<!不想吃)面(?!包)|noodle/i, '面食'],
  [/米饭|盖饭|rice/i, '米饭'],
  [/饺子|dumpling/i, '饺子'],
  [/轻食|salad|沙拉/i, '轻食'],
]

const AVOIDS: Array<[RegExp, string]> = [
  [/不辣|不要辣|不吃辣|no spice|not spicy|non-spicy/i, '辣'],
  [/不想吃面|不要面|no noodles?/i, '面食'],
  [/不吃猪肉|no pork/i, '猪肉'],
  [/不吃牛肉|no beef/i, '牛肉'],
]

const AREAS: Array<[RegExp, string]> = [
  [/北区|north/i, '北区'],
  [/南区|south/i, '南区'],
  [/学生中心|student cent/i, '学生中心'],
  [/宿舍|dorm/i, '宿舍区'],
]

export function readBudget(text: string): number | null {
  const patterns = [
    /(\d+(?:\.\d+)?)\s*(?:元|块|rmb|yuan|cny)/i,
    /[¥￥]\s*(\d+(?:\.\d+)?)/,
    /(?:预算|budget)\s*(?:改成|改为|调到|调整到|放宽到|to|of|is)?\s*(\d+(?:\.\d+)?)/i,
    /(?:under|below|within)\s*(\d+(?:\.\d+)?)/i,
  ]
  for (const pattern of patterns) {
    const match = text.match(pattern)
    if (match) {
      const value = Number(match[1])
      if (Number.isFinite(value) && value > 0) return value
    }
  }
  return null
}

/** Merges conditions read from `text` into `previous`. Newer values win per key. */
export function readConditions(text: string, previous: Condition[]): Condition[] {
  let next = [...previous]
  const set = (key: Condition['key'], value: string): void => {
    const index = next.findIndex(c => c.key === key)
    next = index === -1 ? [...next, { key, value }] : next.map((c, i) => i === index ? { key, value } : c)
  }
  const add = (key: Condition['key'], value: string): void => {
    if (!next.some(c => c.key === key && c.value === value)) next = [...next, { key, value }]
  }
  // "X 不是必须的 / X is optional" drops a taste; "X 也可以 / X is fine" drops an avoid.
  const lower = text.toLowerCase()
  const said = (value: string, zh: string, en: string) =>
    text.includes(`${value}${zh}`) || (TASTE_EN[value] !== undefined && lower.includes(`${TASTE_EN[value].toLowerCase()} ${en}`))
  const known = [...new Set([...TASTES, ...AVOIDS].map(([, v]) => v))]
  const anyTaste = /不限口味|口味不限|any taste/i.test(text)
  const dropTaste = new Set(known.filter(v => anyTaste || said(v, '不是必须', 'is optional')))
  const dropAvoid = new Set(known.filter(v => anyTaste || said(v, '也可以', 'is fine')))
  const budget = readBudget(text)
  if (budget !== null) set('budget', String(budget))
  for (const [pattern, value] of MEALS) if (pattern.test(text)) { set('meal', value); break }
  for (const [pattern, value] of AREAS) if (pattern.test(text)) { set('area', value); break }
  for (const [pattern, value] of AVOIDS) {
    if (pattern.test(text) && !dropAvoid.has(value)) {
      next = next.filter(c => !(c.key === 'taste' && c.value === value))
      add('avoid', value)
    }
  }
  for (const [pattern, value] of TASTES) {
    if (pattern.test(text) && !dropTaste.has(value) && !dropAvoid.has(value) && !AVOIDS.some(([a, v]) => v === value && a.test(text))) {
      next = next.filter(c => !(c.key === 'avoid' && c.value === value))
      add('taste', value)
    }
  }
  return next.filter(c => !(c.key === 'taste' && dropTaste.has(c.value)) && !(c.key === 'avoid' && dropAvoid.has(c.value)))
}

export function conditionValue(conditions: Condition[], key: Condition['key']): string | undefined {
  return conditions.find(c => c.key === key)?.value
}

export function conditionValues(conditions: Condition[], key: Condition['key']): string[] {
  return conditions.filter(c => c.key === key).map(c => c.value)
}
