import test from 'node:test'
import assert from 'node:assert/strict'
import { SseParser, readSseEvents } from './sse.ts'

function encoder(): TextEncoder {
  return new TextEncoder()
}

test('SseParser parses fields, comments, CRLF and multi-line data', () => {
  const parser = new SseParser()
  const events = parser.feed(': hello\r\nevent: accepted\r\ndata: {"a":1}\r\n\r\nevent: progress\ndata: 第一行\ndata: 第二行\n\n')
  assert.deepEqual(events, [
    { event: 'accepted', data: '{"a":1}' },
    { event: 'progress', data: '第一行\n第二行' },
  ])
})

test('SseParser buffers a half frame until the blank line arrives', () => {
  const parser = new SseParser()
  assert.deepEqual(parser.feed('event: result\ndata: {"text":"你'), [])
  assert.deepEqual(parser.feed('好"}'), [])
  assert.deepEqual(parser.feed('\n\n'), [
    { event: 'result', data: '{"text":"你好"}' },
  ])
})

test('SseParser does not dispatch an incomplete frame at end of stream', () => {
  const parser = new SseParser()
  assert.deepEqual(parser.feed('event: done\ndata: {"status":"completed"}'), [])
  parser.end()
  assert.deepEqual(parser.feed('\n\n'), [])
})

test('readSseEvents decodes Chinese split across byte chunks', async () => {
  const text = 'event: result\ndata: {"text":"测试回复：你的消息已保存。"}\n\nevent: done\ndata: {"status":"completed"}\n\n'
  const bytes = encoder().encode(text)
  const chunks: Uint8Array[] = []
  for (let offset = 0; offset < bytes.length; offset += 3) {
    chunks.push(bytes.slice(offset, offset + 3))
  }
  const body = new ReadableStream<Uint8Array>({
    start(controller) {
      for (const chunk of chunks) controller.enqueue(chunk)
      controller.close()
    },
  })
  const events: Array<{ event: string; data: string }> = []
  for await (const event of readSseEvents(body)) events.push(event)
  assert.equal(events.length, 2)
  assert.equal(events[0].event, 'result')
  assert.match(events[0].data, /你的消息已保存/)
  assert.equal(events[1].event, 'done')
})

test('readSseEvents ignores heartbeat comments', async () => {
  const body = new ReadableStream<Uint8Array>({
    start(controller) {
      controller.enqueue(encoder().encode(': ping\n\nevent: done\ndata: {"status":"completed"}\n\n'))
      controller.close()
    },
  })
  const events: Array<{ event: string; data: string }> = []
  for await (const event of readSseEvents(body)) events.push(event)
  assert.deepEqual(events, [{ event: 'done', data: '{"status":"completed"}' }])
})
