import test from 'node:test'
import assert from 'node:assert/strict'
import { createDemoAgent, memoryStore } from './agent.ts'
import type { RunEvent } from '../../contracts/agent.ts'

test('a demo run streams events and persists the finished conversation', async () => {
  const agent = createDemoAgent({ store: memoryStore(), speed: 0 })
  const { id } = await agent.createConversation()
  const events: RunEvent[] = []
  await agent.sendMessage({ conversationId: id, clientMessageId: 'cm_1', text: '午饭 20 元以内', context: [] }, e => events.push(e))
  assert.equal(events[0].type, 'run.accepted')
  assert.equal(events.at(-1)?.type, 'run.completed')

  const saved = await agent.getConversation(id)
  assert.equal(saved.messages.length, 2)
  const [user, assistant] = saved.messages
  assert.equal(user.role, 'user')
  assert.equal(assistant.role, 'assistant')
  if (assistant.role !== 'assistant') return
  assert.equal(assistant.run.status, 'completed')
  assert.ok(assistant.blocks.some(b => b.type === 'dishes'))
  assert.ok(saved.conditions.some(c => c.key === 'budget' && c.value === '20'))
  assert.equal(saved.title, '午饭 20 元以内')
  const list = await agent.listConversations()
  assert.equal(list[0].id, id)
})

test('cancelRun stops the run and records it as cancelled', async () => {
  const agent = createDemoAgent({ store: memoryStore(), speed: 1 })
  const { id } = await agent.createConversation()
  const events: RunEvent[] = []
  let runId = ''
  const done = agent.sendMessage({ conversationId: id, clientMessageId: 'cm_2', text: '推荐清淡一点的', context: [] }, (e) => {
    events.push(e)
    if (e.type === 'run.accepted') {
      runId = e.runId
      void agent.cancelRun(id, runId)
    }
  })
  await done
  assert.equal(events.at(-1)?.type, 'run.cancelled')
  assert.ok(!events.some(e => e.type === 'block'))
  const saved = await agent.getConversation(id)
  const assistant = saved.messages[1]
  assert.ok(assistant.role === 'assistant' && assistant.run.status === 'cancelled')
  // A cancelled run does not commit the conditions it read.
  assert.deepEqual(saved.conditions, [])
})

test('aborting the subscription does not cancel the run', async () => {
  const agent = createDemoAgent({ store: memoryStore(), speed: 0.05 })
  const { id } = await agent.createConversation()
  const controller = new AbortController()
  const events: RunEvent[] = []
  const done = agent.sendMessage({ conversationId: id, clientMessageId: 'cm_3', text: '午饭', context: [] }, (e) => {
    events.push(e)
    if (e.type === 'run.accepted') controller.abort()
  }, controller.signal)
  await done
  assert.equal(events.length, 1)
  const saved = await agent.getConversation(id)
  const assistant = saved.messages[1]
  assert.ok(assistant.role === 'assistant' && assistant.run.status === 'completed')
})

test('a follow-up keeps conditions and the next batch avoids shown dishes', async () => {
  const agent = createDemoAgent({ store: memoryStore(), speed: 0 })
  const { id } = await agent.createConversation()
  await agent.sendMessage({ conversationId: id, clientMessageId: 'a', text: '20 元以内', context: [] }, () => {})
  await agent.sendMessage({ conversationId: id, clientMessageId: 'b', text: '换一批', context: [] }, () => {})
  const saved = await agent.getConversation(id)
  const batches = saved.messages.flatMap(m => m.role === 'assistant' ? m.blocks : []).filter(b => b.type === 'dishes')
  assert.equal(batches.length, 2)
  const first = new Set(batches[0].type === 'dishes' ? batches[0].items.map(i => i.dish.id) : [])
  assert.ok(batches[1].type === 'dishes' && batches[1].items.every(i => !first.has(i.dish.id)))
  assert.ok(batches[1].type === 'dishes' && batches[1].items.every(i => (i.variant?.priceYuan as number) <= 20))
})

test('unknown conversations are rejected', async () => {
  const agent = createDemoAgent({ store: memoryStore(), speed: 0 })
  await assert.rejects(agent.getConversation('missing'), { name: 'NotFoundError' })
})
