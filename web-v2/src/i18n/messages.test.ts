import test from 'node:test'
import assert from 'node:assert/strict'
import { en, format, zh } from './messages.ts'

test('English has exactly the Chinese keys', () => {
  assert.deepEqual(Object.keys(en).sort(), Object.keys(zh).sort())
})

test('both languages use the same placeholders per key', () => {
  const vars = (s: string) => [...s.matchAll(/\{(\w+)\}/g)].map(m => m[1]).sort()
  for (const key of Object.keys(zh) as Array<keyof typeof zh>) {
    assert.deepEqual(vars(en[key]), vars(zh[key]), key)
  }
})

test('format fills known placeholders and keeps unknown ones', () => {
  assert.equal(format('{count} 个结果', { count: 3 }), '3 个结果')
  assert.equal(format('{a} {b}', { a: 1 }), '1 {b}')
})
