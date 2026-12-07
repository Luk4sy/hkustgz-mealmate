import { ApiError, NetworkError, ProtocolError } from '../services/http.ts'
import { StorageError } from './storage.ts'

export function describeError(error: unknown): string {
  if (error instanceof ApiError) return error.message
  if (error instanceof StorageError) return error.message
  if (error instanceof NetworkError) return error.message
  if (error instanceof ProtocolError) return '服务返回了无法识别的内容，请稍后重试。'
  if (error instanceof Error && error.message) return error.message
  return '操作失败，请稍后重试。'
}
