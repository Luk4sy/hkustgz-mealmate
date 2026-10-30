import assert from 'node:assert/strict'
import { test } from 'node:test'
import { checkHealth } from './health.ts'

test('requests health endpoint and accepts the server contract', async () => {
  const result = await checkHealth('http://localhost:8080/', async (url) => {
    assert.equal(url, 'http://localhost:8080/healthz')
    return { statusCode: 200, data: { status: 'ok', service: 'mealmate-server' } }
  })
  assert.equal(result.status, 'ok')
})

test('rejects HTTP errors even if the body looks healthy', async () => {
  await assert.rejects(checkHealth('https://example.com', async () => ({
    statusCode: 503, data: { status: 'ok', service: 'mealmate-server' },
  })), /503/)
})

test('rejects malformed or unrelated service responses', async () => {
  for (const data of [null, 'ok', {}, { status: 'ok' }, { status: 'ok', service: 'other' }]) {
    await assert.rejects(checkHealth('https://example.com', async () => ({ statusCode: 200, data })), /响应格式/)
  }
})

test('propagates network failure', async () => {
  await assert.rejects(checkHealth('https://example.com', async () => {
    throw new Error('network timeout')
  }), /network timeout/)
})
