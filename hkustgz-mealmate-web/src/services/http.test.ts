import test from 'node:test'
import assert from 'node:assert/strict'
import {
  ApiError,
  HttpClient,
  NetworkError,
  ProtocolError,
  UnauthorizedError,
} from './http.ts'

function jsonResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  })
}

test('HttpClient adds bearer token and JSON body', async () => {
  const seen: { url: string; init: RequestInit } = { url: '', init: {} }
  const fetchImpl = (async (input: RequestInfo | URL, init?: RequestInit) => {
    seen.url = String(input)
    seen.init = init ?? {}
    return jsonResponse({ ok: true })
  }) as typeof fetch
  const http = new HttpClient({ baseUrl: 'http://localhost:8080', fetchImpl })
  const response = await http.request('/api/v1/me/profile', {
    method: 'PUT',
    token: 'tok',
    body: { preferences_text: '面食' },
  })
  assert.equal(response.status, 200)
  const headers = new Headers(seen.init.headers)
  assert.equal(seen.url, 'http://localhost:8080/api/v1/me/profile')
  assert.equal(headers.get('Authorization'), 'Bearer tok')
  assert.equal(headers.get('Content-Type'), 'application/json')
  assert.deepEqual(JSON.parse(String(seen.init.body)), { preferences_text: '面食' })
})

test('HttpClient maps 401 to UnauthorizedError with request id', async () => {
  const fetchImpl = (async () => jsonResponse({
    error: { code: 'unauthorized', message: '请重新登录' },
    request_id: 'req-1',
  }, 401)) as typeof fetch
  const http = new HttpClient({ fetchImpl })
  await assert.rejects(
    () => http.request('/api/v1/me/profile', { token: 'expired' }),
    (error: unknown) => error instanceof UnauthorizedError
      && error.status === 401
      && error.requestId === 'req-1',
  )
})

test('HttpClient maps other failures to ApiError with envelope details', async () => {
  const fetchImpl = (async () => jsonResponse({
    error: { code: 'invalid_input', message: '正文不能为空' },
    request_id: 'req-2',
  }, 400)) as typeof fetch
  const http = new HttpClient({ fetchImpl })
  await assert.rejects(
    () => http.request('/api/v1/conversations/c/messages', { method: 'POST' }),
    (error: unknown) => error instanceof ApiError
      && error.status === 400
      && error.code === 'invalid_input'
      && error.message === '正文不能为空',
  )
})

test('HttpClient maps fetch failures to NetworkError', async () => {
  const fetchImpl = (async () => {
    throw new TypeError('connection refused')
  }) as typeof fetch
  const http = new HttpClient({ fetchImpl })
  await assert.rejects(
    () => http.request('/healthz'),
    (error: unknown) => error instanceof NetworkError,
  )
})

test('HttpClient.json rejects non-JSON success responses', async () => {
  const fetchImpl = (async () => new Response('<html>', {
    status: 200,
    headers: { 'Content-Type': 'text/html' },
  })) as typeof fetch
  const http = new HttpClient({ fetchImpl })
  await assert.rejects(
    () => http.json('/healthz', {}, (value) => value),
    (error: unknown) => error instanceof ProtocolError,
  )
})
