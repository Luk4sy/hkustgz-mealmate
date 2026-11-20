export type MessageRole = 'user' | 'assistant'
export type MessageStatus = 'pending' | 'completed' | 'failed'
export type TurnStatus = 'pending' | 'completed' | 'failed'
export type ResultKind = 'recommendation' | 'clarification' | 'answer' | 'no_results' | (string & {})

export interface ApiErrorBody {
  error: {
    code: string
    message: string
  }
  request_id?: string
}

export interface AuthResponse {
  access_token: string
  token_type: 'Bearer'
  expires_at: string
}

export interface Profile {
  preferences_text: string | null
  restrictions_text: string | null
  profile_complete: boolean
  updated_at: string | null
}

export interface Conversation {
  conversation_id: string
  created_at: string
  updated_at: string
}

export interface ConversationPage {
  items: Conversation[]
  next_cursor: string | null
}

export interface ChatError {
  code: string
  message: string
  retryable: boolean
}

export interface ChatResult {
  kind: ResultKind
  text: string
  cards: unknown[]
  alternatives: unknown[]
  partial: boolean
  warnings: string[]
  sources: unknown[]
}

export interface Message {
  message_id: string
  role: MessageRole
  created_at: string
  status: MessageStatus
  text: string
  request_id: string | null
  client_message_id: string | null
  result: ChatResult | null
  error: ChatError | null
}

export interface MessagePage {
  items: Message[]
  next_cursor: string | null
}

export interface Turn {
  client_message_id: string
  request_id: string
  user_message_id: string
  assistant_message_id: string
  status: TurnStatus
  result: ChatResult | null
  error: ChatError | null
}

export interface Health {
  status: 'ok'
  service: 'mealmate-server'
}
