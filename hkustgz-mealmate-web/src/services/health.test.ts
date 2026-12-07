import assert from 'node:assert/strict'
import { test } from 'node:test'
import { checkHealth } from './health.ts'
import { HttpClient, NetworkError } from './http.ts'

function jsonResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  })
}

function httpWith(fetchImpl: typeof fetch): HttpClient {
  return new HttpClient({ baseUrl: 'http://localhost:8080', fetchImpl })
}

test('requests health endpoint and accepts the server contract', async () => {
  let seen = ''
  const http = httpWith((async (input: RequestInfo | URL) => {
    seen = String(input)
    return jsonResponse({ status: 'ok', service: 'mealmate-server' })
  }) as typeof fetch)
  const result = await checkHealth(http)
  assert.equal(seen, 'http://localhost:8080/healthz')
  assert.equal(result.status, 'ok')
})

test('rejects HTTP errors even if the body looks healthy', async () => {
  const http = httpWith((async () => jsonResponse(
    { status: 'ok', service: 'mealmate-server' },
    503,
  )) as typeof fetch)
  await assert.rejects(checkHealth(http), /HTTP 503/)
})

test('rejects malformed or unrelated service responses', async () => {
  for (const data of [null, 'ok', {}, { status: 'ok' }, { status: 'ok', service: 'other' }]) {
    const http = httpWith((async () => jsonResponse(data)) as typeof fetch)
    await assert.rejects(checkHealth(http), /响应格式/)
  }
})

test('propagates network failure', async () => {
  const http = httpWith((async () => {
    throw new TypeError('connection refused')
  }) as typeof fetch)
  await assert.rejects(checkHealth(http), (error: unknown) => error instanceof NetworkError)
})
