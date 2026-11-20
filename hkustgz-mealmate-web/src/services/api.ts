import { HttpClient } from './http.ts'
import {
  parseAuthResponse,
  parseConversation,
  parseConversationPage,
  parseMessagePage,
  parseProfile,
  parseTurn,
} from './contracts.ts'
import type {
  AuthResponse,
  Conversation,
  ConversationPage,
  MessagePage,
  Profile,
  Turn,
} from '../types/api.ts'

export interface ListOptions {
  limit?: number
  cursor?: string | null
}

function queryString(options: ListOptions = {}): string {
  const params = new URLSearchParams()
  if (options.limit !== undefined) params.set('limit', String(options.limit))
  if (options.cursor) params.set('cursor', options.cursor)
  const text = params.toString()
  return text ? `?${text}` : ''
}

export interface Api {
  login(username: string, password: string, signal?: AbortSignal): Promise<AuthResponse>
  getProfile(token: string, signal?: AbortSignal): Promise<Profile>
  saveProfile(token: string, preferencesText: string, restrictionsText: string, signal?: AbortSignal): Promise<Profile>
  listConversations(token: string, options?: ListOptions, signal?: AbortSignal): Promise<ConversationPage>
  createConversation(token: string, signal?: AbortSignal): Promise<Conversation>
  listMessages(token: string, conversationId: string, options?: ListOptions, signal?: AbortSignal): Promise<MessagePage>
  getTurn(token: string, conversationId: string, clientMessageId: string, signal?: AbortSignal): Promise<Turn>
  postMessage(
    token: string,
    conversationId: string,
    body: { client_message_id: string; text: string },
    signal?: AbortSignal,
  ): Promise<Response>
  checkHealth(signal?: AbortSignal): Promise<Response>
}

export function createApi(http: HttpClient): Api {
  return {
    login(username, password, signal) {
      return http.json('/api/v1/auth/login', {
        method: 'POST',
        body: { username, password },
        signal,
      }, parseAuthResponse)
    },

    getProfile(token, signal) {
      return http.json('/api/v1/me/profile', {
        token,
        signal,
      }, parseProfile)
    },

    saveProfile(token, preferencesText, restrictionsText, signal) {
      return http.json('/api/v1/me/profile', {
        method: 'PUT',
        token,
        body: {
          preferences_text: preferencesText,
          restrictions_text: restrictionsText,
        },
        signal,
      }, parseProfile)
    },

    listConversations(token, options, signal) {
      return http.json(`/api/v1/conversations${queryString(options)}`, {
        token,
        signal,
      }, parseConversationPage)
    },

    createConversation(token, signal) {
      return http.json('/api/v1/conversations', {
        method: 'POST',
        token,
        body: {},
        signal,
      }, parseConversation)
    },

    listMessages(token, conversationId, options, signal) {
      return http.json(
        `/api/v1/conversations/${encodeURIComponent(conversationId)}/messages${queryString(options)}`,
        { token, signal },
        parseMessagePage,
      )
    },

    getTurn(token, conversationId, clientMessageId, signal) {
      return http.json(
        `/api/v1/conversations/${encodeURIComponent(conversationId)}/requests/${encodeURIComponent(clientMessageId)}`,
        { token, signal },
        parseTurn,
      )
    },

    postMessage(token, conversationId, body, signal) {
      return http.request(
        `/api/v1/conversations/${encodeURIComponent(conversationId)}/messages`,
        {
          method: 'POST',
          token,
          body,
          signal,
          accept: 'text/event-stream, application/json',
        },
      )
    },

    checkHealth(signal) {
      return http.request('/healthz', { signal })
    },
  }
}
