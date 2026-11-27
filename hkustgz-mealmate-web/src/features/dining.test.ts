import test from 'node:test'
import assert from 'node:assert/strict'
import {
  campusClock,
  composeMessage,
  conditionPhrase,
  groupConversations,
  hasConditions,
  mealWordAt,
  preview,
} from './dining.ts'

const at = (iso: string) => new Date(iso)

test('meal word follows the campus clock, not the browser time zone', () => {
  // 03:00Z is 11:00 in Guangzhou.
  assert.equal(mealWordAt(at('2026-11-27T03:00:00Z')), '午饭')
  assert.equal(campusClock(at('2026-11-27T03:00:00Z')), '11:00')
  assert.equal(mealWordAt(at('2026-11-26T23:30:00Z')), '早餐')
  assert.equal(mealWordAt(at('2026-11-27T02:29:00Z')), '早餐')
  assert.equal(mealWordAt(at('2026-11-27T02:30:00Z')), '午饭')
  assert.equal(mealWordAt(at('2026-11-27T06:00:00Z')), '下午茶')
  assert.equal(mealWordAt(at('2026-11-27T08:30:00Z')), '晚饭')
  assert.equal(mealWordAt(at('2026-11-27T13:00:00Z')), '夜宵')
  assert.equal(mealWordAt(at('2026-11-27T20:59:00Z')), '夜宵')
})

test('conditions become the plain words that are sent', () => {
  assert.equal(conditionPhrase({}), '')
  assert.equal(hasConditions({}), false)
  assert.equal(conditionPhrase({ meal: '午饭', budgetYuan: 15 }), '午饭，15 元以内')
  assert.equal(composeMessage({ meal: '晚饭', budgetYuan: 12 }, '想吃饭'), '晚饭，12 元以内，想吃饭')
  assert.equal(composeMessage({ budgetYuan: 20 }, '  '), '20 元以内')
  // Without conditions the text is sent untouched, including whitespace.
  assert.equal(composeMessage({}, '  第二个在哪？\n'), '  第二个在哪？\n')
  assert.equal(hasConditions({ budgetYuan: 0 }), true)
  assert.equal(conditionPhrase({ budgetYuan: 0 }), '0 元以内')
})

test('preference preview is one line and never invents text', () => {
  assert.equal(preview(null), null)
  assert.equal(preview('  \n '), null)
  assert.equal(preview('喜欢米饭\n口味清淡'), '喜欢米饭 口味清淡')
  assert.equal(preview('一二三四五六七八九十', 4), '一二三四…')
})

test('conversations group by campus day and keep server order', () => {
  const now = at('2026-11-27T04:00:00Z') // 12:00 on 11-27 in Guangzhou
  const groups = groupConversations([
    { conversation_id: 'a', created_at: '2026-11-27T01:00:00Z', updated_at: '' },
    { conversation_id: 'b', created_at: '2026-11-26T17:00:00Z', updated_at: '' }, // 01:00 on 11-27 local
    { conversation_id: 'c', created_at: '2026-11-26T15:00:00Z', updated_at: '' }, // 23:00 on 11-26 local
    { conversation_id: 'd', created_at: '2026-11-03T04:00:00Z', updated_at: '' },
    { conversation_id: 'e', created_at: '2025-12-31T04:00:00Z', updated_at: '' },
    { conversation_id: 'f', created_at: 'bad', updated_at: '' },
  ], now)
  assert.deepEqual(groups.map((group) => [group.label, group.items.map((item) => item.conversation_id)]), [
    ['今天', ['a', 'b']],
    ['昨天', ['c']],
    ['11 月 3 日', ['d']],
    ['2025 年 12 月 31 日', ['e']],
    ['时间未知', ['f']],
  ])
})
