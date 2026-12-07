import test from 'node:test'
import assert from 'node:assert/strict'
import { checkBudget, distinctWarnings, formatPrice, mealSlotTime, shanghaiDate, sourceLink, usableImageUrl } from './format.ts'

test('formatPrice keeps unknown distinct from zero', () => {
  assert.equal(formatPrice(null), '价格未知')
  assert.equal(formatPrice(0), '¥0.00')
  assert.equal(formatPrice(12), '¥12.00')
  assert.equal(formatPrice(9.5, 'CNY'), '¥9.50')
})

test('usableImageUrl only accepts real http(s) dish images', () => {
  assert.equal(usableImageUrl(null), null)
  assert.equal(usableImageUrl('商品图在小程序中可见，未导出'), null)
  assert.equal(usableImageUrl('javascript:alert(1)'), null)
  assert.equal(usableImageUrl('https://cdnpic.wuuxiang.com/pic/merchant/nopic/nopic.jpg?x=1'), null)
  assert.equal(usableImageUrl('https://wcp.wuuxiang.com/itemimg/1/2.jpg'), 'https://wcp.wuuxiang.com/itemimg/1/2.jpg')
})

test('sourceLink never invents a link from an evidence reference', () => {
  const base = { source_id: 's', type: 'workbook', name: '工作簿', evidence_ref: 'sha/第 3 行', collected_at: null, scope: 'food' }
  assert.equal(sourceLink({ ...base, url: null }), null)
  assert.equal(sourceLink({ ...base, url: 'ftp://x' }), null)
  assert.equal(sourceLink({ ...base, url: 'https://example.com/a' }), 'https://example.com/a')
})

test('checkBudget mirrors the server decimal rule', () => {
  assert.deepEqual(checkBudget(' 12 '), { ok: true, value: '12' })
  assert.deepEqual(checkBudget('0'), { ok: true, value: '0' })
  assert.deepEqual(checkBudget('12.50'), { ok: true, value: '12.50' })
  assert.equal(checkBudget('').ok, false)
  assert.equal(checkBudget('-1').ok, false)
  assert.equal(checkBudget('1.234').ok, false)
  assert.equal(checkBudget('十二').ok, false)
})

test('meal slots use the campus date and +08:00', () => {
  const lateUtc = new Date('2026-11-23T17:30:00Z') // 01:30 next day in Shanghai
  assert.equal(shanghaiDate(lateUtc), '2026-11-24')
  assert.equal(mealSlotTime('dinner', lateUtc), '2026-11-24T18:00:00+08:00')
  assert.equal(mealSlotTime('now', lateUtc), undefined)
})

test('distinctWarnings drops a warning that repeats the reply', () => {
  const text = '按这次的条件，暂时没有其他符合的菜了。'
  assert.deepEqual(distinctWarnings(text, [text, '只找到 2 道', '只找到 2 道']), ['只找到 2 道'])
})
