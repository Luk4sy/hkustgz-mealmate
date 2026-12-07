import type { Source } from '../types/api.ts'

/** Two-decimal yuan. null stays unknown and is never shown as zero. */
export function formatPrice(price: number | null, currency: string | null = 'CNY'): string {
  if (price === null || !Number.isFinite(price)) return '价格未知'
  const prefix = currency === null || currency === 'CNY' ? '¥' : `${currency} `
  return `${prefix}${price.toFixed(2)}`
}

function httpUrl(value: string | null): URL | null {
  if (!value) return null
  let url: URL
  try {
    url = new URL(value)
  } catch {
    return null
  }
  return url.protocol === 'https:' || url.protocol === 'http:' ? url : null
}

/**
 * The menu stores notes such as "商品图在小程序中可见，未导出" in image_url, and one
 * vendor serves a generic "nopic" placeholder. Neither is a picture of the dish,
 * so only a real http(s) image URL is returned.
 */
export function usableImageUrl(value: string | null): string | null {
  const url = httpUrl(value)
  if (!url) return null
  if (/\/nopic\//i.test(url.pathname)) return null
  return url.toString()
}

export function sourceLink(source: Source): string | null {
  return httpUrl(source.url)?.toString() ?? null
}

const SCOPE_LABEL: Record<string, string> = {
  food: '菜品',
  restaurant: '餐厅',
  variant: '规格',
}

const TYPE_LABEL: Record<string, string> = {
  workbook: '整理工作簿',
  web: '网页',
  miniprogram: '小程序',
}

export function sourceScopeLabel(source: Source): string | null {
  if (!source.scope) return null
  return SCOPE_LABEL[source.scope] ?? source.scope
}

export function sourceTypeLabel(source: Source): string | null {
  if (!source.type) return null
  return TYPE_LABEL[source.type] ?? source.type
}

export type BudgetCheck = { ok: true; value: string } | { ok: false; message: string }

/** Mirrors the server rule (non-negative decimal yuan, at most two decimals) for early hints only. */
export function checkBudget(raw: string): BudgetCheck {
  const value = raw.trim()
  if (!value) return { ok: false, message: '请填写预算上限。' }
  if (!/^\d+(\.\d{1,2})?$/.test(value)) return { ok: false, message: '预算须为非负元价，最多两位小数。' }
  return { ok: true, value }
}

export type MealSlot = 'now' | 'breakfast' | 'lunch' | 'dinner'

const SLOT_TIME: Record<Exclude<MealSlot, 'now'>, string> = {
  breakfast: '08:00:00',
  lunch: '12:00:00',
  dinner: '18:00:00',
}

/** Campus-local (Asia/Shanghai, UTC+8) date for the given instant. */
export function shanghaiDate(now: Date): string {
  const shifted = new Date(now.getTime() + 8 * 60 * 60 * 1000)
  return shifted.toISOString().slice(0, 10)
}

/** RFC3339 with +08:00 for a meal slot today; undefined lets the server use its current time. */
export function mealSlotTime(slot: MealSlot, now: Date): string | undefined {
  if (slot === 'now') return undefined
  return `${shanghaiDate(now)}T${SLOT_TIME[slot]}+08:00`
}

export function formatClock(value: string): string {
  const date = new Date(value)
  if (Number.isNaN(date.getTime())) return value
  return date.toLocaleTimeString('zh-CN', { hour: '2-digit', minute: '2-digit' })
}

export function formatDateTime(value: string): string {
  const date = new Date(value)
  if (Number.isNaN(date.getTime())) return value
  return date.toLocaleString('zh-CN', { month: 'numeric', day: 'numeric', hour: '2-digit', minute: '2-digit' })
}

/** Warnings that only repeat the reply text add nothing; keep each distinct warning once. */
export function distinctWarnings(text: string, warnings: string[]): string[] {
  const body = text.trim()
  const seen = new Set<string>()
  const out: string[] = []
  for (const warning of warnings) {
    const value = warning.trim()
    if (!value || value === body || seen.has(value)) continue
    seen.add(value)
    out.push(warning)
  }
  return out
}
