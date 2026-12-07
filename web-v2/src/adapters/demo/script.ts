/**
 * Demo assistant. It plans a scripted run from keywords so the UI can show
 * every message type. It is not an AI and it is not the Backend V2 protocol;
 * it only produces events in the frontend RunEvent contract.
 */
import type { RunEvent } from '../../contracts/agent.ts'
import type {
  Comparison, Condition, Dish, DishRecommendation, EntityRef, Locale, MatchInfo, Restaurant,
  RestaurantRecommendation, ResultBlock,
} from '../../contracts/domain.ts'
import { conditionValue, conditionValues, readConditions } from './conditions.ts'
import { lowestKnownPrice } from './catalog.ts'
import { DEMO_DISHES, DEMO_RESTAURANTS } from './data.ts'
import { tasteLabel } from '../../i18n/messages.ts'

export type Intent = 'fail' | 'greet' | 'compare' | 'restaurants' | 'more' | 'dish' | 'restaurant' | 'recommend'

export interface PlanInput {
  text: string
  context: EntityRef[]
  conditions: Condition[]
  /** Dish ids already shown in this conversation, oldest first. */
  shownDishIds: string[]
  /** Dish ids of the latest dish batch, in display order. */
  lastDishIds: string[]
  batch: number
  firstMessage: boolean
  locale: Locale
}

export interface PlannedStep {
  delayMs: number
  event: RunEvent
}

export function detectIntent(text: string, context: EntityRef[]): Intent {
  if (/模拟失败|simulate (an? )?(error|failure)/i.test(text)) return 'fail'
  if (/比较|对比|哪个(更|好)|compare|\bvs\b|versus/i.test(text)) return 'compare'
  if (/换一批|再来|更多|别的|其他的|more|another|something else|other options/i.test(text)) return 'more'
  if (/哪家|餐厅|店|restaurant|where to eat|places?\b/i.test(text)) return 'restaurants'
  const dishes = context.filter(c => c.kind === 'dish')
  const restaurants = context.filter(c => c.kind === 'restaurant')
  if (dishes.length === 1 && restaurants.length === 0) return 'dish'
  if (restaurants.length === 1 && dishes.length === 0) return 'restaurant'
  if (/^\s*(你好|您好|hi|hello|hey|在吗)[\s!！。.?？]*$/i.test(text)) return 'greet'
  return 'recommend'
}

const restaurantById = new Map(DEMO_RESTAURANTS.map(r => [r.id, r]))

const WARM_CATEGORIES = new Set(['汤面', '面食', '盖饭', '饺子', '家常菜', '素食', '川菜', '烧腊', '粤菜'])
const SIDE_CATEGORIES = new Set(['饮品'])
const SIDE_TAGS = ['饮品', '甜品', '汤']

function matchesTaste(dish: Dish, value: string): boolean {
  if (value === '面食') return dish.name.includes('面') || dish.category === '面食' || dish.category === '汤面'
  if (value === '热食') return WARM_CATEGORIES.has(dish.category ?? '') && !dish.tags.includes('凉面')
  return dish.tags.includes(value) || dish.name.includes(value) || dish.category === value
}

/** Drinks, desserts and small soups are sides; they only lead when asked for. */
function isSide(dish: Dish): boolean {
  return SIDE_CATEGORIES.has(dish.category ?? '') || (dish.tags.some(t => SIDE_TAGS.includes(t)) && (lowestKnownPrice(dish) ?? 99) < 10)
}

/** Keeps the order but prefers one dish per restaurant in a batch. */
function diversify<T extends { dish: Dish }>(items: T[], size: number): T[] {
  const picked: T[] = []
  const used = new Set<string>()
  for (const item of items) {
    if (picked.length >= size) break
    if (!used.has(item.dish.restaurantId)) { picked.push(item); used.add(item.dish.restaurantId) }
  }
  for (const item of items) {
    if (picked.length >= size) break
    if (!picked.includes(item)) picked.push(item)
  }
  return picked
}

/** The cheapest available variant whose price is known (and within budget, if any). */
function pickVariant(dish: Dish, budget: number | null): Dish['variants'][number] | null {
  const priced = dish.variants
    .filter(v => v.available && v.priceYuan !== null && (budget === null || (v.priceYuan as number) <= budget))
    .sort((a, b) => (a.priceYuan as number) - (b.priceYuan as number))
  return priced[0] ?? null
}

interface Candidate {
  dish: Dish
  restaurant: Restaurant | undefined
  variant: Dish['variants'][number] | null
  score: number
  matches: MatchInfo[]
}

export interface CandidateReport {
  candidates: Candidate[]
  unknownPrice: number
  considered: number
}

export function rankDishes(conditions: Condition[], exclude: Set<string>, locale: Locale, onlyRestaurant?: string): CandidateReport {
  const copy = COPY[locale]
  const budgetText = conditionValue(conditions, 'budget')
  const budget = budgetText === undefined ? null : Number(budgetText)
  const tastes = conditionValues(conditions, 'taste')
  const avoids = conditionValues(conditions, 'avoid')
  const area = conditionValue(conditions, 'area')
  let unknownPrice = 0
  let considered = 0
  const candidates: Candidate[] = []
  for (const dish of DEMO_DISHES) {
    if (exclude.has(dish.id)) continue
    if (onlyRestaurant && dish.restaurantId !== onlyRestaurant) continue
    const restaurant = restaurantById.get(dish.restaurantId)
    if (area && !(dish.area ?? '').includes(area)) continue
    if (restaurant?.openingStatus === 'closed') continue
    if (avoids.some(a => matchesTaste(dish, a))) continue
    considered += 1
    const variant = pickVariant(dish, budget)
    if (budget !== null && variant === null) {
      if (lowestKnownPrice(dish) === null) unknownPrice += 1
      continue
    }
    const matches: MatchInfo[] = []
    let score = 0
    if (budget !== null && variant) matches.push({ label: copy.withinBudget(budget), status: 'met' })
    for (const taste of tastes) {
      const ok = matchesTaste(dish, taste)
      if (ok) score += 2
      matches.push({ label: tasteLabel(taste, locale), status: ok ? 'met' : 'unknown' })
    }
    for (const avoid of avoids) {
      // The tag list can only prove that a dish has a trait, not that it lacks one.
      matches.push({ label: copy.notTagged(tasteLabel(avoid, locale)), status: 'unknown' })
    }
    if (restaurant?.openingStatus === 'open') matches.push({ label: copy.openNow, status: 'met' })
    else matches.push({ label: copy.hoursUnknown, status: 'unknown' })
    if (variant === null) score -= 3
    if (tastes.length > 0 && score === 0) continue
    if (isSide(dish) && !tastes.some(t => matchesTaste(dish, t))) score -= 4
    candidates.push({ dish, restaurant, variant, score, matches })
  }
  // Stable sort keeps the catalog order for equal scores.
  candidates.sort((a, b) => b.score - a.score)
  return { candidates, unknownPrice, considered }
}

function toRecommendation(c: Candidate, locale: Locale): DishRecommendation {
  const { dish } = c
  return {
    dish: {
      id: dish.id, name: dish.name, restaurantId: dish.restaurantId, restaurantName: dish.restaurantName,
      area: dish.area, category: dish.category, imageUrl: dish.imageUrl, tags: dish.tags, demo: dish.demo,
    },
    variant: c.variant ? { id: c.variant.id, name: c.variant.name, priceYuan: c.variant.priceYuan } : null,
    reason: dish.description ?? COPY[locale].tagReason(dish.tags.slice(0, 3)),
    matches: c.matches,
  }
}

function restaurantRecommendations(conditions: Condition[], locale: Locale): RestaurantRecommendation[] {
  const copy = COPY[locale]
  const report = rankDishes(conditions, new Set(), locale)
  const byRestaurant = new Map<string, Candidate[]>()
  for (const c of report.candidates) byRestaurant.set(c.dish.restaurantId, [...(byRestaurant.get(c.dish.restaurantId) ?? []), c])
  const area = conditionValue(conditions, 'area')
  const pool = DEMO_RESTAURANTS.filter(r => !area || (r.area ?? '').includes(area))
  return pool
    .map(r => ({ r, picks: byRestaurant.get(r.id) ?? [] }))
    .filter(x => x.picks.length > 0 || x.r.openingStatus !== 'closed')
    .sort((a, b) => b.picks.length - a.picks.length)
    .slice(0, 4)
    .map(({ r, picks }) => {
      // Opening status is shown by the status badge, so it is not repeated here.
      const matches: MatchInfo[] = [{ label: copy.matchingDishes(picks.length), status: picks.length > 0 ? 'met' : 'unmet' }]
      return {
        restaurant: {
          id: r.id, name: r.name, area: r.area, address: r.address, categories: r.categories,
          openingStatus: r.openingStatus, hours: r.hours, demo: r.demo,
        },
        reason: r.description,
        highlights: picks.slice(0, 3).map(p => ({ dishId: p.dish.id, name: p.dish.name, priceYuan: p.variant?.priceYuan ?? null })),
        matches,
      }
    })
}

export function compareDishes(ids: string[], conditions: Condition[], locale: Locale): Comparison | null {
  const copy = COPY[locale]
  const dishes = ids.map(id => DEMO_DISHES.find(d => d.id === id)).filter((d): d is Dish => d !== undefined).slice(0, 3)
  if (dishes.length < 2) return null
  const budgetText = conditionValue(conditions, 'budget')
  const budget = budgetText === undefined ? null : Number(budgetText)
  const tastes = conditionValues(conditions, 'taste')
  const prices = dishes.map(d => lowestKnownPrice(d))
  const restaurants = dishes.map(d => restaurantById.get(d.restaurantId))
  const known = prices.filter((p): p is number => p !== null)
  const cheapest = known.length ? prices.indexOf(Math.min(...known)) : null
  const tasteScore = dishes.map(d => tastes.filter(t => matchesTaste(d, t)).length)
  const fits = dishes.map((_, i) => prices[i] !== null && (budget === null || (prices[i] as number) <= budget))
  const row = (label: string, values: Array<string | null>, best: number | null = null) => ({
    label, values, best, differs: new Set(values.map(v => v ?? '—')).size > 1,
  })
  const statusText = (r: Restaurant | undefined) => r ? copy.status[r.openingStatus] : null
  const rows = [
    row(copy.rowPrice, prices.map(p => p === null ? null : `¥${p.toFixed(2)}`), cheapest),
    row(copy.rowSpecs, dishes.map(d => d.variants.map(v => v.name ?? copy.defaultSpec).join(' / '))),
    row(copy.rowRestaurant, dishes.map(d => d.restaurantName)),
    row(copy.rowArea, dishes.map(d => d.area)),
    row(copy.rowOpen, restaurants.map(statusText), restaurants.findIndex(r => r?.openingStatus === 'open') >= 0 && restaurants.some(r => r?.openingStatus !== 'open') ? restaurants.findIndex(r => r?.openingStatus === 'open') : null),
    row(copy.rowTags, dishes.map(d => d.tags.length ? d.tags.join('、') : null)),
  ]
  if (budget !== null) rows.splice(1, 0, row(copy.withinBudget(budget), fits.map(f => f ? copy.yes : copy.noOrUnknown), fits.filter(Boolean).length === 1 ? fits.indexOf(true) : null))
  // Pick: within budget first, then taste matches, then price.
  let pick: number | null = null
  dishes.forEach((_, i) => {
    if (!fits[i]) return
    if (pick === null) { pick = i; return }
    const p = pick as number
    if (tasteScore[i] > tasteScore[p] || (tasteScore[i] === tasteScore[p] && (prices[i] as number) < (prices[p] as number))) pick = i
  })
  return {
    title: copy.compareTitle(dishes.map(d => d.name)),
    subjects: dishes.map(d => ({
      ref: { kind: 'dish', id: d.id, name: d.name, restaurantId: d.restaurantId },
      label: d.name,
      sublabel: d.restaurantName,
    })),
    rows,
    pick,
    summary: pick === null ? copy.noPick : copy.pickSummary(dishes[pick].name, conditions, prices[pick]),
  }
}

function chunk(text: string, size = 8): string[] {
  const out: string[] = []
  for (let i = 0; i < text.length; i += size) out.push(text.slice(i, i + size))
  return out
}

/** Builds the scripted timeline of one demo run. */
export function planRun(input: PlanInput, ids: { runId: string; userMessageId: string; assistantMessageId: string }): PlannedStep[] {
  const copy = COPY[input.locale]
  const intent = detectIntent(input.text, input.context)
  const conditions = readConditions(input.text, input.conditions)
  const steps: PlannedStep[] = []
  const push = (delayMs: number, event: RunEvent) => steps.push({ delayMs, event })
  push(120, { type: 'run.accepted', ...ids })
  if (input.firstMessage) push(0, { type: 'title', title: titleOf(input.text) })
  push(0, { type: 'run.stage', stage: 'understanding' })

  const say = (text: string) => { for (const part of chunk(text)) push(35, { type: 'text.delta', text: part }) }
  const search = (detail: string) => {
    push(380, { type: 'run.stage', stage: 'searching' })
    push(0, { type: 'tool.started', activity: { id: 'search', label: copy.toolSearch, status: 'running', detail: null } })
    push(620, { type: 'tool.finished', id: 'search', status: 'done', detail })
  }
  const check = (detail: string) => {
    push(240, { type: 'run.stage', stage: 'checking' })
    push(0, { type: 'tool.started', activity: { id: 'check', label: copy.toolCheck, status: 'running', detail: null } })
    push(520, { type: 'tool.finished', id: 'check', status: 'done', detail })
  }
  const compose = () => push(260, { type: 'run.stage', stage: 'composing' })
  const block = (b: ResultBlock) => push(80, { type: 'block', block: b })
  // Conditions are part of the committed result: a cancelled or failed run does not change them.
  const done = (suggestions: string[]) => {
    push(0, { type: 'conditions', conditions })
    push(60, { type: 'suggestions', items: suggestions })
    push(40, { type: 'run.completed' })
  }

  if (intent === 'fail') {
    search(copy.searchDetail(DEMO_RESTAURANTS.length, DEMO_DISHES.length))
    push(300, { type: 'run.stage', stage: 'checking' })
    push(0, { type: 'tool.started', activity: { id: 'check', label: copy.toolCheck, status: 'running', detail: null } })
    push(700, { type: 'tool.finished', id: 'check', status: 'failed', detail: copy.checkFailed })
    push(100, { type: 'run.failed', error: { code: 'demo_failure', message: copy.failMessage, retryable: true } })
    return steps
  }

  if (intent === 'greet') {
    compose()
    say(copy.greet)
    done(copy.starterSuggestions)
    return steps
  }

  if (intent === 'dish') {
    const ref = input.context.find(c => c.kind === 'dish')!
    const dish = DEMO_DISHES.find(d => d.id === ref.id)
    check(copy.checkOne)
    compose()
    if (!dish) {
      say(copy.missingEntity(ref.name))
      done(copy.starterSuggestions)
      return steps
    }
    const restaurant = restaurantById.get(dish.restaurantId)
    say(copy.dishAnswer(dish, restaurant))
    const c = rankDishes([], new Set(), input.locale).candidates.find(x => x.dish.id === dish.id)
    block({ type: 'dishes', batch: input.batch + 1, items: [toRecommendation(c ?? { dish, restaurant, variant: pickVariant(dish, null), score: 0, matches: [] }, input.locale)] })
    done(copy.dishSuggestions)
    return steps
  }

  if (intent === 'compare') {
    const fromContext = input.context.filter(c => c.kind === 'dish').map(c => c.id)
    const ids2 = fromContext.length >= 2 ? fromContext : input.lastDishIds.length >= 2 ? input.lastDishIds.slice(0, 3) : diversify(rankDishes(conditions, new Set(), input.locale).candidates, 2).map(c => c.dish.id)
    check(copy.checkCompare(ids2.length))
    compose()
    const comparison = compareDishes(ids2, conditions, input.locale)
    if (!comparison) {
      say(copy.cannotCompare)
      done(copy.starterSuggestions)
      return steps
    }
    say(copy.compareIntro)
    block({ type: 'comparison', comparison })
    done(copy.compareSuggestions)
    return steps
  }

  if (intent === 'restaurants') {
    search(copy.searchDetail(DEMO_RESTAURANTS.length, DEMO_DISHES.length))
    const items = restaurantRecommendations(conditions, input.locale)
    check(copy.checkRestaurants(items.length))
    compose()
    say(items.length ? copy.restaurantIntro(items.length) : copy.noResults)
    if (items.length) block({ type: 'restaurants', items })
    done(copy.restaurantSuggestions)
    return steps
  }

  const onlyRestaurant = intent === 'restaurant' ? input.context.find(c => c.kind === 'restaurant')!.id : undefined
  const exclude = new Set(intent === 'more' ? input.shownDishIds : [])
  const report = rankDishes(conditions, exclude, input.locale, onlyRestaurant)
  const picks = diversify(report.candidates, 3)
  search(copy.candidatesFound(report.considered))
  check(copy.checkDetail(picks.length, report.unknownPrice))
  compose()
  if (picks.length === 0) {
    say(intent === 'more' ? copy.noMore : copy.noResults)
    if (report.unknownPrice > 0) block({ type: 'notice', tone: 'warning', text: copy.unknownPriceNote(report.unknownPrice) })
    done(copy.relaxSuggestions)
    return steps
  }
  say(intent === 'more' ? copy.moreIntro : copy.recommendIntro(conditions, picks.length))
  block({ type: 'dishes', batch: input.batch + 1, items: picks.map(c => toRecommendation(c, input.locale)) })
  if (report.unknownPrice > 0) block({ type: 'notice', tone: 'info', text: copy.unknownPriceNote(report.unknownPrice) })
  done(copy.recommendSuggestions)
  return steps
}

function titleOf(text: string): string {
  const line = text.trim().split('\n')[0]
  // Latin text needs about twice the characters of CJK text for the same width.
  const max = /^[\x00-\x7f]*$/.test(line) ? 44 : 22
  return line.length > max ? `${line.slice(0, max - 1)}…` : line || 'New conversation'
}

const yuan = (n: number) => `¥${n % 1 === 0 ? n : n.toFixed(2)}`

const ZH = {
  toolSearch: '检索校园菜单',
  toolCheck: '核对价格与营业状态',
  searchDetail: (r: number, d: number) => `${r} 家餐厅 · ${d} 道菜`,
  candidatesFound: (n: number) => `${n} 道候选`,
  checkDetail: (n: number, unknown: number) => unknown ? `已核对 ${n} 道，${unknown} 道价格未知` : `已核对 ${n} 道`,
  checkOne: '已核对 1 道菜的规格与价格',
  checkCompare: (n: number) => `已核对 ${n} 道菜`,
  checkRestaurants: (n: number) => `已核对 ${n} 家餐厅`,
  checkFailed: '价格服务没有响应',
  failMessage: '这次没能完成核对，已推荐的内容没有变化。可以重试一次。',
  withinBudget: (b: number) => `${yuan(b)} 以内`,
  notTagged: (t: string) => `未标注「${t}」`,
  openNow: '营业中',
  hoursUnknown: '营业状态未知',
  matchingDishes: (n: number) => n ? `${n} 道符合条件` : '暂无符合条件的菜',
  tagReason: (tags: string[]) => tags.length ? `标签：${tags.join('、')}` : null,
  status: { open: '营业中', closed: '已打烊', unknown: '未知' } as Record<Restaurant['openingStatus'], string>,
  rowPrice: '最低价', rowSpecs: '规格', rowRestaurant: '餐厅', rowArea: '区域', rowOpen: '营业状态', rowTags: '标签',
  defaultSpec: '默认规格',
  yes: '是', noOrUnknown: '否 / 价格未知',
  compareTitle: (names: string[]) => names.join(' vs '),
  noPick: '这几道都不在当前条件内，可以放宽预算再比较。',
  pickSummary: (name: string, conditions: Condition[], price: number | null) => {
    const parts = conditions.filter(c => c.key === 'budget' || c.key === 'taste').map(c => c.key === 'budget' ? `${yuan(Number(c.value))} 以内` : c.value)
    return `${parts.length ? `按你的条件（${parts.join(' · ')}），` : ''}更建议「${name}」${price !== null ? `：最低 ${yuan(price)}` : ''}。差异较大的项已高亮。`
  },
  greet: '你好，我是 MealMate。告诉我这一餐的时间、预算或想吃的口味，我来帮你在校园里挑。',
  missingEntity: (name: string) => `没有找到「${name}」的当前记录，可能已下架。`,
  dishAnswer: (dish: Dish, r: Restaurant | undefined) => {
    const specs = dish.variants.map(v => `${v.name ?? '默认规格'} ${v.priceYuan === null ? '价格未知' : yuan(v.priceYuan)}${v.available ? '' : '（暂不供应）'}`).join('，')
    const where = r ? `${r.name}${r.area ? `（${r.area}）` : ''}` : '餐厅信息未收录'
    const hours = r?.hours ? `，营业时间 ${r.hours}` : '，营业时间未收录'
    return `「${dish.name}」在${where}${hours}。规格：${specs}。${dish.description ?? ''}`
  },
  dishSuggestions: ['和类似的菜比一比', '这家店还有什么', '换个更便宜的'],
  cannotCompare: '需要至少两道菜才能比较。可以先让我推荐一批，或从卡片上加入对话。',
  compareIntro: '我把这几道放在一起，按价格、规格和营业状态对比：',
  compareSuggestions: ['就选推荐的那道', '换一批再比', '预算再低一点'],
  restaurantIntro: (n: number) => `按你的条件，这 ${n} 家比较合适：`,
  restaurantSuggestions: ['只看营业中的', '离北区近一点', '推荐几道具体的菜'],
  noResults: '在当前条件下没有找到合适的菜。可以放宽预算或换个口味。',
  noMore: '符合条件的菜已经都给你看过了。可以放宽条件再找。',
  relaxSuggestions: ['预算放宽到 25 元', '不限口味', '看看有哪些餐厅'],
  unknownPriceNote: (n: number) => `另有 ${n} 道菜价格未知，没有计入预算内的结果。`,
  moreIntro: '换了一批没给你看过的：',
  recommendIntro: (conditions: Condition[], n: number) => {
    const budget = conditions.find(c => c.key === 'budget')
    return budget ? `在 ${yuan(Number(budget.value))} 以内，我挑了 ${n} 道：` : `我先挑了 ${n} 道，可以告诉我预算再缩小范围：`
  },
  recommendSuggestions: ['换一批', '比较前两道', '不想吃面了，换成米饭'],
  starterSuggestions: ['午饭 20 元以内，想吃点热乎的', '附近哪家店还开着', '推荐清淡一点的'],
}

type Copy = typeof ZH

const EN: Copy = {
  toolSearch: 'Searched campus menus',
  toolCheck: 'Checked prices and opening status',
  searchDetail: (r, d) => `${r} restaurants · ${d} dishes`,
  candidatesFound: n => `${n} candidates`,
  checkDetail: (n, unknown) => unknown ? `${n} checked, ${unknown} without a price` : `${n} checked`,
  checkOne: 'Checked specifications and prices of 1 dish',
  checkCompare: n => `${n} dishes checked`,
  checkRestaurants: n => `${n} restaurants checked`,
  checkFailed: 'The price service did not respond',
  failMessage: 'The check could not be completed. Nothing you saw before has changed. You can try again.',
  withinBudget: b => `Within ${yuan(b)}`,
  notTagged: t => `Not tagged “${t}”`,
  openNow: 'Open now',
  hoursUnknown: 'Hours unknown',
  matchingDishes: n => n ? `${n} matching dishes` : 'No matching dish yet',
  tagReason: tags => tags.length ? `Tags: ${tags.join(', ')}` : null,
  status: { open: 'Open', closed: 'Closed', unknown: 'Unknown' },
  rowPrice: 'Lowest price', rowSpecs: 'Options', rowRestaurant: 'Restaurant', rowArea: 'Area', rowOpen: 'Status', rowTags: 'Tags',
  defaultSpec: 'Default',
  yes: 'Yes', noOrUnknown: 'No / unknown price',
  compareTitle: names => names.join(' vs '),
  noPick: 'None of these fits the current conditions. Try a higher budget.',
  pickSummary: (name, conditions, price) => {
    const parts = conditions.filter(c => c.key === 'budget' || c.key === 'taste').map(c => c.key === 'budget' ? `within ${yuan(Number(c.value))}` : tasteLabel(c.value, 'en'))
    return `${parts.length ? `Given your conditions (${parts.join(' · ')}), ` : ''}I'd go with “${name}”${price !== null ? ` — from ${yuan(price)}` : ''}. Big differences are highlighted.`
  },
  greet: "Hi, I'm MealMate. Tell me when you're eating, your budget or what you feel like, and I'll find something on campus.",
  missingEntity: name => `I couldn't find a current record for “${name}”. It may have been removed.`,
  dishAnswer: (dish, r) => {
    const specs = dish.variants.map(v => `${v.name ?? 'default'} ${v.priceYuan === null ? 'price unknown' : yuan(v.priceYuan)}${v.available ? '' : ' (unavailable)'}`).join(', ')
    const where = r ? `${r.name}${r.area ? ` (${r.area})` : ''}` : 'an unrecorded restaurant'
    const hours = r?.hours ? `, open ${r.hours}` : ', hours not recorded'
    return `“${dish.name}” is served at ${where}${hours}. Options: ${specs}.`
  },
  dishSuggestions: ['Compare with similar dishes', 'What else does this place have', 'Something cheaper'],
  cannotCompare: 'I need at least two dishes to compare. Ask for recommendations first, or add dishes from a card.',
  compareIntro: 'Here they are side by side — price, options and opening status:',
  compareSuggestions: ['Go with the suggested one', 'New batch and compare', 'Lower the budget'],
  restaurantIntro: n => `These ${n} places fit your conditions:`,
  restaurantSuggestions: ['Only places open now', 'Closer to the north canteen', 'Suggest specific dishes'],
  noResults: 'Nothing fits these conditions. Try a higher budget or another taste.',
  noMore: "You've seen every dish that fits. Loosen a condition to see more.",
  relaxSuggestions: ['Raise budget to ¥25', 'Any taste is fine', 'Show restaurants'],
  unknownPriceNote: n => `${n} more dishes have no recorded price and were left out of the budget results.`,
  moreIntro: "Here's a batch you haven't seen:",
  recommendIntro: (conditions, n) => {
    const budget = conditions.find(c => c.key === 'budget')
    return budget ? `Within ${yuan(Number(budget.value))}, here are ${n} picks:` : `Here are ${n} picks to start. Tell me a budget to narrow it down:`
  },
  recommendSuggestions: ['Show another batch', 'Compare the first two', 'No noodles, rice instead'],
  starterSuggestions: ['Lunch under ¥20, something warm', 'Which places are open now', 'Something light'],
}

const COPY: Record<Locale, Copy> = { zh: ZH, en: EN }
