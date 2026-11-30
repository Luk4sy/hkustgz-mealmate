import type { ApiErrorBody } from '../types/api.ts'

export class ApiError extends Error {
  readonly status: number
  readonly code: string
  readonly requestId: string | null

  constructor(status: number, code: string, message: string, requestId: string | null = null) {
    super(message)
    this.name = 'ApiError'
    this.status = status
    this.code = code
    this.requestId = requestId
  }
}

export class UnauthorizedError extends ApiError {
  constructor(code = 'unauthorized', message = '请重新登录', requestId: string | null = null) {
    super(401, code, message, requestId)
    this.name = 'UnauthorizedError'
  }
}

export class NetworkError extends Error {
  constructor(message = '网络连接失败，请检查网络后重试') {
    super(message)
    this.name = 'NetworkError'
  }
}

export class ProtocolError extends Error {
  constructor(message = '服务响应格式不正确') {
    super(message)
    this.name = 'ProtocolError'
  }
}

export interface RequestOptions {
  method?: string
  token?: string | null
  body?: unknown
  signal?: AbortSignal
  headers?: Record<string, string>
  accept?: string
}

export interface HttpClientOptions {
  baseUrl?: string
  fetchImpl?: typeof fetch
}

export function isAbortError(error: unknown): boolean {
  return error instanceof Error && error.name === 'AbortError'
}

export function abortError(): Error {
  if (typeof DOMException === 'function') {
    return new DOMException('已取消', 'AbortError')
  }
  const error = new Error('已取消')
  error.name = 'AbortError'
  return error
}

function parseErrorBody(value: unknown): { code: string; message: string; requestId: string | null } | null {
  if (typeof value !== 'object' || value === null) return null
  const body = value as Partial<ApiErrorBody>
  if (typeof body.error !== 'object' || body.error === null) {
    const v2 = value as { code?: unknown; message?: unknown }
    return typeof v2.code === 'string'
      ? { code: v2.code, message: typeof v2.message === 'string' ? v2.message : '', requestId: null }
      : null
  }
  if (typeof body.error.code !== 'string' || typeof body.error.message !== 'string') return null
  return {
    code: body.error.code,
    message: body.error.message,
    requestId: typeof body.request_id === 'string' ? body.request_id : null,
  }
}

export class HttpClient {
  private readonly baseUrl: string
  private readonly fetchImpl: typeof fetch

  constructor(options: HttpClientOptions = {}) {
    this.baseUrl = (options.baseUrl ?? '').replace(/\/+$/, '')
    this.fetchImpl = options.fetchImpl ?? globalThis.fetch.bind(globalThis)
  }

  resolve(path: string): string {
    if (/^https?:\/\//i.test(path)) return path
    return `${this.baseUrl}${path.startsWith('/') ? path : `/${path}`}`
  }

  async request(path: string, options: RequestOptions = {}): Promise<Response> {
    const headers = new Headers(options.headers)
    if (options.accept) {
      headers.set('Accept', options.accept)
    } else if (!headers.has('Accept')) {
      headers.set('Accept', 'application/json')
    }
    if (options.token) {
      headers.set('Authorization', `Bearer ${options.token}`)
    }
    let body: string | undefined
    if (options.body !== undefined) {
      headers.set('Content-Type', 'application/json')
      body = JSON.stringify(options.body)
    }

    let response: Response
    try {
      response = await this.fetchImpl(this.resolve(path), {
        method: options.method ?? 'GET',
        headers,
        body,
        signal: options.signal,
        credentials: 'same-origin',
      })
    } catch (error) {
      if (isAbortError(error)) throw error
      throw new NetworkError()
    }

    if (response.ok) return response

    const text = await response.text().catch(() => '')
    let parsed: unknown = null
    if (text) {
      try {
        parsed = JSON.parse(text) as unknown
      } catch {
        parsed = null
      }
    }
    const envelope = parseErrorBody(parsed)
    const message = envelope?.message || `请求失败（HTTP ${response.status}）`
    if (response.status === 401) {
      throw new UnauthorizedError(envelope?.code ?? 'unauthorized', envelope?.message || '请重新登录', envelope?.requestId ?? null)
    }
    throw new ApiError(
      response.status,
      envelope?.code ?? `http_${response.status}`,
      message,
      envelope?.requestId ?? null,
    )
  }

  async json<T>(path: string, options: RequestOptions, parse: (value: unknown) => T): Promise<T> {
    const response = await this.request(path, options)
    const contentType = (response.headers.get('content-type') ?? '').toLowerCase()
    if (!contentType.includes('application/json')) {
      throw new ProtocolError('服务返回了非 JSON 响应')
    }
    let value: unknown
    try {
      value = await response.json()
    } catch {
      throw new ProtocolError('无法解析服务响应')
    }
    return parse(value)
  }
}
