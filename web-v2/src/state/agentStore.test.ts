import test from 'node:test'
import assert from 'node:assert/strict'
import { agentReducer, initialAgentState } from './agentStore.ts'
import type { AgentState } from './agentStore.ts'
import { applyRunEvent, pendingAssistant } from './runEvents.ts'

const NOW = '2026-11-29T04:00:00.000Z'
const LATER = '2026-11-29T04:00:05.000Z'

function withConversation(): AgentState {
  return agentReducer(initialAgentState, {
    type: 'conv/created',
    summary: { id: 'c1', title: '', createdAt: NOW, updatedAt: NOW, preview: null, demo: true },
  })
}

test('sending adds the user message and a pending reply, and marks the run active', () => {
  const state = agentReducer(withConversation(), {
    type: 'send/started', conversationId: 'c1', clientMessageId: 'cm1', text: '午饭吃什么', context: [], now: NOW,
  })
  const data = state.conversations.c1.data
  assert.equal(data?.messages.length, 2)
  assert.equal(data?.title, '午饭吃什么')
  assert.deepEqual(state.activeRuns.c1, { clientMessageId: 'cm1', runId: null })
})

test('run events update the reply and clear the active run on completion', () => {
  let state = agentReducer(withConversation(), {
    type: 'send/started', conversationId: 'c1', clientMessageId: 'cm1', text: 'hi', context: [], now: NOW,
  })
  const event = (e: Parameters<typeof agentReducer>[1] extends infer A ? A : never) => { state = agentReducer(state, e) }
  event({ type: 'run/event', conversationId: 'c1', clientMessageId: 'cm1', now: NOW, event: { type: 'run.accepted', runId: 'r1', userMessageId: 'u1', assistantMessageId: 'a1' } })
  assert.equal(state.activeRuns.c1.runId, 'r1')
  event({ type: 'run/event', conversationId: 'c1', clientMessageId: 'cm1', now: NOW, event: { type: 'text.delta', text: '你好' } })
  event({ type: 'run/event', conversationId: 'c1', clientMessageId: 'cm1', now: NOW, event: { type: 'conditions', conditions: [{ key: 'budget', value: '20' }] } })
  event({ type: 'run/event', conversationId: 'c1', clientMessageId: 'cm1', now: LATER, event: { type: 'run.completed' } })
  const data = state.conversations.c1.data!
  const [user, reply] = data.messages
  assert.equal(user.id, 'u1')
  assert.ok(reply.role === 'assistant')
  assert.equal(reply.id, 'a1')
  assert.equal(reply.text, '你好')
  assert.equal(reply.run.status, 'completed')
  assert.deepEqual(data.conditions, [{ key: 'budget', value: '20' }])
  assert.equal(state.activeRuns.c1, undefined)
  assert.equal(state.summaries[0].preview, '你好')
})

test('a lost stream marks the open reply as interrupted, not failed', () => {
  let state = agentReducer(withConversation(), {
    type: 'send/started', conversationId: 'c1', clientMessageId: 'cm1', text: 'hi', context: [], now: NOW,
  })
  state = agentReducer(state, { type: 'send/lost', conversationId: 'c1', now: LATER })
  const reply = state.conversations.c1.data!.messages[1]
  assert.ok(reply.role === 'assistant' && reply.run.status === 'interrupted')
  assert.equal(state.activeRuns.c1, undefined)
})

test('events after a terminal state are ignored', () => {
  let message = pendingAssistant('cm', NOW)
  message = applyRunEvent(message, { type: 'tool.started', activity: { id: 't', label: 'x', status: 'running', detail: null } }, NOW)
  message = applyRunEvent(message, { type: 'run.cancelled' }, NOW)
  assert.equal(message.run.activities[0].status, 'failed')
  const after = applyRunEvent(message, { type: 'text.delta', text: 'late' }, NOW)
  assert.equal(after.text, '')
  assert.equal(after.run.status, 'cancelled')
})

test('a server snapshot does not overwrite a run that is live in this tab', () => {
  let state = agentReducer(withConversation(), {
    type: 'send/started', conversationId: 'c1', clientMessageId: 'cm1', text: 'hi', context: [], now: NOW,
  })
  state = agentReducer(state, {
    type: 'conv/loaded',
    conversation: { id: 'c1', title: 'old', createdAt: NOW, updatedAt: NOW, preview: null, demo: true, conditions: [], messages: [] },
  })
  assert.equal(state.conversations.c1.data?.messages.length, 2)
})

test('context chips are de-duplicated and capped', () => {
  let state = initialAgentState
  for (let i = 0; i < 6; i += 1) state = agentReducer(state, { type: 'context/add', ref: { kind: 'restaurant', id: `r${i}`, name: `R${i}` } })
  state = agentReducer(state, { type: 'context/add', ref: { kind: 'restaurant', id: 'r5', name: 'R5' } })
  assert.equal(state.draftContext.length, 4)
  assert.equal(state.draftContext.at(-1)?.id, 'r5')
  state = agentReducer(state, { type: 'context/remove', key: 'restaurant:r5' })
  assert.equal(state.draftContext.length, 3)
})

test('uses the stored assistant ID and one complete verified result after recovery', () => {
  let state = agentReducer(withConversation(), {
    type: 'send/started', conversationId: 'c1', clientMessageId: 'u1', text: '午饭', context: [], now: NOW,
  })
  const update = (event: import('../contracts/agent.ts').RunEvent) => {
    state = agentReducer(state, { type: 'run/event', conversationId: 'c1', clientMessageId: 'u1', event, now: NOW })
  }
  update({ type: 'run.accepted', runId: 'r1', userMessageId: 'r1-1', assistantMessageId: 'assistant:r1' })
  update({ type: 'run.result', messageId: 'a1', text: '已核验', blocks: [{ type: 'notice', tone: 'info', text: '结果' }] })
  update({ type: 'run.result', messageId: 'a1', text: '已核验', blocks: [{ type: 'notice', tone: 'info', text: '结果' }] })
  update({ type: 'run.completed' })
  const assistant = state.conversations.c1.data?.messages.at(-1)
  assert.equal(assistant?.role, 'assistant')
  assert.equal(assistant.id, 'a1')
  assert.equal(assistant.run.status, 'completed')
  assert.equal(assistant.text, '已核验')
  assert.equal(assistant.blocks.length, 1)
})

test('a restored active run keeps its original history and accepts a terminal event', () => {
  const restored = agentReducer(withConversation(), {
    type: 'conv/loaded',
    conversation: {
      id: 'c1', title: '', createdAt: null, updatedAt: null, preview: null, demo: false, conditions: [],
      messages: [{ ...pendingAssistant('r1-1', NOW), run: { ...pendingAssistant('r1-1', NOW).run, id: 'r1', status: 'running' } }],
      liveRun: { clientMessageId: 'r1-1', runId: 'r1' },
    },
  })
  assert.deepEqual(restored.activeRuns.c1, { clientMessageId: 'r1-1', runId: 'r1' })
  const completed = agentReducer(restored, {
    type: 'run/event', conversationId: 'c1', clientMessageId: 'r1-1', now: NOW, event: { type: 'run.completed' },
  })
  assert.equal(completed.activeRuns.c1, undefined)
  assert.equal(completed.conversations.c1.data?.messages.length, 1)
})
