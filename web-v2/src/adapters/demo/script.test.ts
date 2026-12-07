import test from 'node:test'
import assert from 'node:assert/strict'
import { readBudget, readConditions } from './conditions.ts'
import { compareDishes, detectIntent, planRun, rankDishes } from './script.ts'
import type { PlanInput } from './script.ts'
import { DEMO_DISHES } from './data.ts'
import type { ResultBlock } from '../../contracts/domain.ts'

const ids = { runId: 'run_1', userMessageId: 'u_1', assistantMessageId: 'a_1' }

function input(text: string, extra: Partial<PlanInput> = {}): PlanInput {
  return { text, context: [], conditions: [], shownDishIds: [], lastDishIds: [], batch: 0, firstMessage: true, locale: 'zh', ...extra }
}

function blocks(steps: ReturnType<typeof planRun>): ResultBlock[] {
  return steps.flatMap(s => s.event.type === 'block' ? [s.event.block] : [])
}

test('budget is read from Chinese and English phrasing', () => {
  assert.equal(readBudget('午饭 20 元以内'), 20)
  assert.equal(readBudget('预算15'), 15)
  assert.equal(readBudget('under ¥18.5 please'), 18.5)
  assert.equal(readBudget('lunch under 25 yuan'), 25)
  assert.equal(readBudget('想吃面'), null)
})

test('a newer condition replaces the old value and avoid removes a taste', () => {
  const first = readConditions('午饭 20 元以内，想吃面', [])
  assert.deepEqual(first.find(c => c.key === 'budget'), { key: 'budget', value: '20' })
  assert.ok(first.some(c => c.key === 'taste' && c.value === '面食'))
  const second = readConditions('不想吃面了，换成米饭，预算改成 30', first)
  assert.equal(second.filter(c => c.key === 'budget').length, 1)
  assert.equal(second.findIndex(c => c.key === 'budget'), first.findIndex(c => c.key === 'budget'))
  assert.equal(second.find(c => c.key === 'budget')?.value, '30')
  assert.ok(second.some(c => c.key === 'avoid' && c.value === '面食'))
  assert.ok(!second.some(c => c.key === 'taste' && c.value === '面食'))
  assert.ok(second.some(c => c.key === 'taste' && c.value === '米饭'))
  assert.equal(second.find(c => c.key === 'meal')?.value, 'lunch')
})

test('"不辣" adds an avoid condition, not a spicy taste', () => {
  const conditions = readConditions('清淡一点，不要辣', [])
  assert.ok(conditions.some(c => c.key === 'avoid' && c.value === '辣'))
  assert.ok(!conditions.some(c => c.key === 'taste' && c.value === '辣'))
})

test('condition options from the header remove the condition they name', () => {
  const start = readConditions('清淡一点，不要辣，想吃点热乎的', [])
  assert.ok(start.some(c => c.key === 'taste' && c.value === '热食'))
  const noWarm = readConditions('热食不是必须的', start)
  assert.ok(!noWarm.some(c => c.value === '热食'))
  const spicyOk = readConditions('辣也可以', noWarm)
  assert.ok(!spicyOk.some(c => c.value === '辣'))
  assert.ok(spicyOk.some(c => c.key === 'taste' && c.value === '清淡'))
  const en = readConditions('Light is optional', spicyOk)
  assert.ok(!en.some(c => c.value === '清淡'))
  assert.deepEqual(readConditions('口味不限', start).filter(c => c.key === 'taste' || c.key === 'avoid'), [])
})

test('intents are detected from wording and attached context', () => {
  assert.equal(detectIntent('比较一下前两道', []), 'compare')
  assert.equal(detectIntent('换一批', []), 'more')
  assert.equal(detectIntent('附近哪家店还开着', []), 'restaurants')
  assert.equal(detectIntent('怎么样', [{ kind: 'dish', id: 'd-wonton', name: 'x', restaurantId: 'r' }]), 'dish')
  assert.equal(detectIntent('你好', []), 'greet')
  assert.equal(detectIntent('午饭吃什么', []), 'recommend')
})

test('a budget never lets an unknown price through', () => {
  const report = rankDishes([{ key: 'budget', value: '100' }], new Set(), 'zh')
  for (const c of report.candidates) {
    assert.notEqual(c.variant, null)
    assert.ok((c.variant?.priceYuan as number) <= 100)
  }
  const unknown = DEMO_DISHES.filter(d => d.variants.every(v => v.priceYuan === null)).map(d => d.id)
  assert.ok(unknown.length > 0)
  assert.ok(report.candidates.every(c => !unknown.includes(c.dish.id)))
  assert.ok(report.unknownPrice > 0)
})

test('closed restaurants and avoided traits are excluded from recommendations', () => {
  const report = rankDishes([{ key: 'avoid', value: '辣' }], new Set(), 'zh')
  assert.ok(report.candidates.every(c => !c.dish.tags.includes('辣')))
  assert.ok(report.candidates.every(c => c.restaurant?.openingStatus !== 'closed'))
  // Absence of a tag is not proof: the avoid condition is shown as unconfirmed.
  assert.ok(report.candidates.every(c => c.matches.some(m => m.status === 'unknown')))
})

test('a recommendation run streams stages, tools, text, a dish batch and completes', () => {
  const steps = planRun(input('午饭 20 元以内，想吃点热乎的'), ids)
  const types = steps.map(s => s.event.type)
  assert.equal(types[0], 'run.accepted')
  assert.ok(types.includes('title'))
  assert.ok(types.includes('tool.started') && types.includes('tool.finished'))
  assert.ok(types.includes('text.delta'))
  assert.equal(types.at(-1), 'run.completed')
  const stages = steps.flatMap(s => s.event.type === 'run.stage' ? [s.event.stage] : [])
  assert.deepEqual(stages, ['understanding', 'searching', 'checking', 'composing'])
  const dishes = blocks(steps).find(b => b.type === 'dishes')
  assert.ok(dishes && dishes.type === 'dishes')
  assert.equal(dishes.batch, 1)
  assert.ok(dishes.items.length > 0 && dishes.items.length <= 3)
  for (const item of dishes.items) assert.ok((item.variant?.priceYuan as number) <= 20)
})

test('a meal request leads with main dishes from different restaurants', () => {
  const dishes = blocks(planRun(input('午饭 20 元以内，想吃点热乎的'), ids)).find(b => b.type === 'dishes')
  assert.ok(dishes && dishes.type === 'dishes')
  assert.ok(dishes.items.every(i => i.dish.category !== '饮品' && !i.dish.tags.includes('甜品')))
  assert.equal(new Set(dishes.items.map(i => i.dish.restaurantId)).size, dishes.items.length)
})

test('"换一批" excludes dishes already shown', () => {
  const first = blocks(planRun(input('午饭 20 元以内'), ids)).find(b => b.type === 'dishes')
  assert.ok(first && first.type === 'dishes')
  const shown = first.items.map(i => i.dish.id)
  const conditions = readConditions('午饭 20 元以内', [])
  const second = blocks(planRun(input('换一批', { conditions, shownDishIds: shown, batch: 1, firstMessage: false }), ids)).find(b => b.type === 'dishes')
  assert.ok(second && second.type === 'dishes')
  assert.equal(second.batch, 2)
  assert.ok(second.items.every(i => !shown.includes(i.dish.id)))
})

test('comparison highlights the cheapest price and picks within budget', () => {
  const comparison = compareDishes(['d-beef-noodle', 'd-tomato-noodle'], [{ key: 'budget', value: '15' }], 'zh')
  assert.ok(comparison)
  assert.equal(comparison.subjects.length, 2)
  const price = comparison.rows.find(r => r.label === '最低价')
  assert.deepEqual(price?.values, ['¥16.00', '¥13.00'])
  assert.equal(price?.best, 1)
  assert.equal(comparison.pick, 1)
  assert.match(comparison.summary ?? '', /番茄鸡蛋面/)
})

test('comparison keeps unknown values as null', () => {
  const comparison = compareDishes(['d-twice-pork', 'd-mapo'], [], 'zh')
  assert.ok(comparison)
  const price = comparison.rows.find(r => r.label === '最低价')
  assert.equal(price?.values[0], null)
  assert.equal(price?.best, 1)
})

test('the failure scenario ends in run.failed without blocks', () => {
  const steps = planRun(input('模拟失败'), ids)
  assert.equal(steps.at(-1)?.event.type, 'run.failed')
  assert.equal(blocks(steps).length, 0)
})

test('English locale produces English copy', () => {
  const steps = planRun(input('lunch under 20 yuan', { locale: 'en' }), ids)
  const text = steps.flatMap(s => s.event.type === 'text.delta' ? [s.event.text] : []).join('')
  assert.match(text, /Within ¥20/)
})
