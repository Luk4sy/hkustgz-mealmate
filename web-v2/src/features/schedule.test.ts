import test from 'node:test'
import assert from 'node:assert/strict'
import type { ScheduleEntry } from '../contracts/domain.ts'
import { scheduleText, weekdayText } from './schedule.ts'

const row = (weekdays: number[], start: number | null, end: number | null, extra: Partial<ScheduleEntry> = {}): ScheduleEntry =>
  ({ weekdays, startMinute: start, endMinute: end, daypart: null, parseStatus: 'parsed', ...extra })

test('the contract example reads as daily hours', () => {
  assert.equal(scheduleText([row([1, 2, 3, 4, 5, 6, 7], 480, 1260)], [], 'zh'), '每天 08:00–21:00')
  assert.equal(scheduleText([row([1, 2, 3, 4, 5, 6, 7], 480, 1260)], [], 'en'), 'Daily 08:00–21:00')
})

test('weekday runs and split shifts are grouped', () => {
  assert.equal(weekdayText([1, 2, 3, 4, 5], 'zh'), '周一至周五')
  assert.equal(weekdayText([6, 7], 'zh'), '周六、周日')
  assert.equal(weekdayText([1, 3, 4, 5], 'en'), 'Mon, Wed–Fri')
  assert.equal(
    scheduleText([row([1, 2, 3, 4, 5], 630, 840), row([1, 2, 3, 4, 5], 990, 1200), row([6, 7], 600, 1200, { daypart: '全天' })], [], 'zh'),
    '周一至周五 10:30–14:00、16:30–20:00；周六、周日 10:00–20:00（全天）',
  )
})

test('only parsed rows with known weekdays and a real span count as a schedule', () => {
  assert.equal(scheduleText([row([1], 480, 1260, { parseStatus: 'unparsed' })], [], 'zh'), null)
  assert.equal(scheduleText([row([], 480, 1260)], [], 'zh'), null)
  assert.equal(scheduleText([row([8], 480, 1260)], [], 'zh'), null)
  assert.equal(scheduleText([row([1], null, 1260)], [], 'zh'), null)
  assert.equal(scheduleText([row([1], 600, 600)], [], 'zh'), null)
  assert.equal(scheduleText([], [3], 'zh'), null)
})

test('recorded closing days are appended', () => {
  assert.equal(scheduleText([row([1, 2, 4, 5, 6, 7], 600, 1320)], [3], 'zh'), '周一、周二、周四至周日 10:00–22:00；周三休息')
})
