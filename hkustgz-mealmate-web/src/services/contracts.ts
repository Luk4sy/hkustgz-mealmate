import { ProtocolError } from './http.ts'
import type {
  AuthResponse,
  ChatError,
  ChatResult,
  Conversation,
  ConversationPage,
  Message,
  MessagePage,
  Profile,
  Turn,
} from '../types/api.ts'

type JSONRecord = Record<string, unknown>

function fail(label: string): never {
  throw new ProtocolError(`${label}格式不正确`)
}

function record(value: unknown, label: string): JSONRecord {
  if (typeof value !== 'object' || value === null || Array.isArray(value)) fail(label)
  return value as JSONRecord
}

function stringField(obj: JSONRecord, key: string, label: string): string {
  const value = obj[key]
  if (typeof value !== 'string') fail(`${label}的 ${key} `)
  return value
}

function nullableStringField(obj: JSONRecord, key: string, label: string): string | null {
  const value = obj[key]
  if (value === null) return null
  if (typeof value !== 'string') fail(`${label}的 ${key} `)
  return value
}

function booleanField(obj: JSONRecord, key: string, label: string): boolean {
  const value = obj[key]
  if (typeof value !== 'boolean') fail(`${label}的 ${key} `)
  return value
}

function arrayField(obj: JSONRecord, key: string, label: string): unknown[] {
  const value = obj[key]
  if (!Array.isArray(value)) fail(`${label}的 ${key} `)
  return value
}

function stringArrayField(obj: JSONRecord, key: string, label: string): string[] {
  const value = arrayField(obj, key, label)
  if (!value.every((item) => typeof item === 'string')) fail(`${label}的 ${key} `)
  return value as string[]
}

function nullableObjectField(obj: JSONRecord, key: string, label: string): JSONRecord | null {
  const value = obj[key]
  if (value === null) return null
  return record(value, `${label}的 ${key} `)
}

export function parseAuthResponse(value: unknown): AuthResponse {
  const obj = record(value, '登录响应')
  const tokenType = stringField(obj, 'token_type', '登录响应')
  if (tokenType !== 'Bearer') fail('登录响应的 token_type ')
  return {
    access_token: stringField(obj, 'access_token', '登录响应'),
    token_type: 'Bearer',
    expires_at: stringField(obj, 'expires_at', '登录响应'),
  }
}

export function parseProfile(value: unknown): Profile {
  const obj = record(value, '资料响应')
  return {
    preferences_text: nullableStringField(obj, 'preferences_text', '资料响应'),
    restrictions_text: nullableStringField(obj, 'restrictions_text', '资料响应'),
    profile_complete: booleanField(obj, 'profile_complete', '资料响应'),
    updated_at: nullableStringField(obj, 'updated_at', '资料响应'),
  }
}

export function parseConversation(value: unknown): Conversation {
  const obj = record(value, '会话响应')
  return {
    conversation_id: stringField(obj, 'conversation_id', '会话响应'),
    created_at: stringField(obj, 'created_at', '会话响应'),
    updated_at: stringField(obj, 'updated_at', '会话响应'),
  }
}

export function parseConversationPage(value: unknown): ConversationPage {
  const obj = record(value, '会话列表')
  const items = arrayField(obj, 'items', '会话列表').map((item) => parseConversation(item))
  return {
    items,
    next_cursor: nullableStringField(obj, 'next_cursor', '会话列表'),
  }
}

export function parseChatError(value: unknown): ChatError {
  const obj = record(value, '错误响应')
  return {
    code: stringField(obj, 'code', '错误响应'),
    message: stringField(obj, 'message', '错误响应'),
    retryable: booleanField(obj, 'retryable', '错误响应'),
  }
}

export function parseChatResult(value: unknown): ChatResult {
  const obj = record(value, '聊天结果')
  const kind = stringField(obj, 'kind', '聊天结果')
  if (!kind) fail('聊天结果的 kind ')
  return {
    kind,
    text: stringField(obj, 'text', '聊天结果'),
    cards: arrayField(obj, 'cards', '聊天结果'),
    alternatives: arrayField(obj, 'alternatives', '聊天结果'),
    partial: booleanField(obj, 'partial', '聊天结果'),
    warnings: stringArrayField(obj, 'warnings', '聊天结果'),
    sources: arrayField(obj, 'sources', '聊天结果'),
  }
}

export function parseMessage(value: unknown): Message {
  const obj = record(value, '消息')
  const role = stringField(obj, 'role', '消息')
  if (role !== 'user' && role !== 'assistant') fail('消息的 role ')
  const status = stringField(obj, 'status', '消息')
  if (status !== 'pending' && status !== 'completed' && status !== 'failed') fail('消息的 status ')
  const result = nullableObjectField(obj, 'result', '消息')
  const error = nullableObjectField(obj, 'error', '消息')
  return {
    message_id: stringField(obj, 'message_id', '消息'),
    role,
    created_at: stringField(obj, 'created_at', '消息'),
    status,
    text: stringField(obj, 'text', '消息'),
    request_id: nullableStringField(obj, 'request_id', '消息'),
    client_message_id: nullableStringField(obj, 'client_message_id', '消息'),
    result: result ? parseChatResult(result) : null,
    error: error ? parseChatError(error) : null,
  }
}

export function parseMessagePage(value: unknown): MessagePage {
  const obj = record(value, '消息列表')
  return {
    items: arrayField(obj, 'items', '消息列表').map((item) => parseMessage(item)),
    next_cursor: nullableStringField(obj, 'next_cursor', '消息列表'),
  }
}

export function parseTurn(value: unknown): Turn {
  const obj = record(value, '轮次响应')
  const status = stringField(obj, 'status', '轮次响应')
  if (status !== 'pending' && status !== 'completed' && status !== 'failed') fail('轮次响应的 status ')
  const result = nullableObjectField(obj, 'result', '轮次响应')
  const error = nullableObjectField(obj, 'error', '轮次响应')
  return {
    client_message_id: stringField(obj, 'client_message_id', '轮次响应'),
    request_id: stringField(obj, 'request_id', '轮次响应'),
    user_message_id: stringField(obj, 'user_message_id', '轮次响应'),
    assistant_message_id: stringField(obj, 'assistant_message_id', '轮次响应'),
    status,
    result: result ? parseChatResult(result) : null,
    error: error ? parseChatError(error) : null,
  }
}
