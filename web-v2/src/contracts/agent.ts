import type { Condition, EntityRef, ResultBlock } from './domain.ts'

/**
 * User-facing execution stages. They describe what the assistant is doing in
 * product terms. They never carry model reasoning, prompts or raw tool output.
 */
export type RunStage = 'understanding' | 'searching' | 'checking' | 'composing'

export const RUN_STAGES: readonly RunStage[] = ['understanding', 'searching', 'checking', 'composing']

export type RunStatus = 'queued' | 'running' | 'completed' | 'failed' | 'cancelled' | 'interrupted'

/** A safe, one-line summary of a tool call, e.g. "Read the menu of 3 restaurants". */
export interface ToolActivity {
  id: string
  label: string
  status: 'running' | 'done' | 'failed'
  detail: string | null
}

export interface RunError {
  code: string
  message: string
  retryable: boolean
}

export interface Run {
  id: string | null
  status: RunStatus
  stage: RunStage | null
  activities: ToolActivity[]
  error: RunError | null
  startedAt: string | null
  finishedAt: string | null
}

export interface UserMessage {
  role: 'user'
  id: string
  clientMessageId: string
  createdAt: string | null
  text: string
  context: EntityRef[]
}

export interface AssistantMessage {
  role: 'assistant'
  id: string
  /** The client id of the user message this reply answers. */
  replyTo: string
  createdAt: string | null
  run: Run
  text: string
  blocks: ResultBlock[]
  suggestions: string[]
}

export type ChatMessage = UserMessage | AssistantMessage

export interface ConversationSummary {
  id: string
  title: string
  createdAt: string | null
  updatedAt: string | null
  preview: string | null
  demo: boolean
}

export interface Conversation extends ConversationSummary {
  conditions: Condition[]
  messages: ChatMessage[]
  liveRun?: { runId: string; clientMessageId: string }
}

/**
 * The event stream of one run. A Backend V2 adapter maps the existing SSE
 * events onto these (see docs/adapter-contract.md):
 *   accepted → run.accepted, progress → run.stage / tool.*, text_delta → text.delta,
 *   result → block / conditions / suggestions, error + done(failed) → run.failed,
 *   done(completed) → run.completed.
 */
export type RunEvent =
  | { type: 'run.accepted'; runId: string; userMessageId: string; assistantMessageId: string }
  | { type: 'run.stage'; stage: RunStage }
  | { type: 'tool.started'; activity: ToolActivity }
  | { type: 'tool.finished'; id: string; status: 'done' | 'failed'; detail: string | null }
  | { type: 'text.delta'; text: string }
  | { type: 'block'; block: ResultBlock }
  | { type: 'conditions'; conditions: Condition[] }
  | { type: 'suggestions'; items: string[] }
  | { type: 'title'; title: string }
  | { type: 'run.result'; messageId: string; text: string; blocks: ResultBlock[] }
  | { type: 'run.completed' }
  | { type: 'run.failed'; error: RunError }
  | { type: 'run.cancelled' }

export function isTerminal(status: RunStatus): boolean {
  return status === 'completed' || status === 'failed' || status === 'cancelled' || status === 'interrupted'
}

export interface SendMessageInput {
  conversationId: string
  clientMessageId: string
  text: string
  context: EntityRef[]
}
