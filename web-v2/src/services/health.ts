import { ProtocolError } from './http.ts'
import type { HttpClient } from './http.ts'
import type { Health } from '../types/api.ts'

export function parseHealth(value: unknown): Health {
  if (typeof value !== 'object' || value === null) {
    throw new ProtocolError('健康检查响应格式不正确')
  }
  const obj = value as Record<string, unknown>
  if (obj.status !== 'ok' || obj.service !== 'mealmate-server') {
    throw new ProtocolError('健康检查响应格式不正确')
  }
  return { status: 'ok', service: 'mealmate-server' }
}

export async function checkHealth(http: HttpClient, signal?: AbortSignal): Promise<Health> {
  const response = await http.request('/healthz', { signal })
  if (response.status !== 200) {
    throw new Error(`服务返回 HTTP ${response.status}`)
  }
  let data: unknown
  try {
    data = await response.json()
  } catch {
    throw new ProtocolError('健康检查响应不是合法 JSON')
  }
  return parseHealth(data)
}
