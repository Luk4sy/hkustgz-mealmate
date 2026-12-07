import { abortError } from './http.ts'

export interface SseEvent {
  event: string
  id?: string
  data: string
}

interface LineEnd {
  index: number
  length: number
}

function findLineEnd(buffer: string): LineEnd | null {
  for (let index = 0; index < buffer.length; index += 1) {
    const char = buffer[index]
    if (char === '\n') return { index, length: 1 }
    if (char === '\r') {
      if (index === buffer.length - 1) return null
      return { index, length: buffer[index + 1] === '\n' ? 2 : 1 }
    }
  }
  return null
}

export class SseParser {
  private buffer = ''
  private eventName = ''
  private eventId: string | undefined
  private dataLines: string[] = []

  feed(chunk: string): SseEvent[] {
    this.buffer += chunk
    const events: SseEvent[] = []
    while (true) {
      const lineEnd = findLineEnd(this.buffer)
      if (!lineEnd) break
      const line = this.buffer.slice(0, lineEnd.index)
      this.buffer = this.buffer.slice(lineEnd.index + lineEnd.length)
      const event = this.processLine(line)
      if (event) events.push(event)
    }
    return events
  }

  end(): void {
    this.buffer = ''
    this.eventName = ''
    this.eventId = undefined
    this.dataLines = []
  }

  private processLine(line: string): SseEvent | null {
    if (line === '') {
      if (this.dataLines.length === 0) {
        this.eventName = ''
        this.eventId = undefined
        return null
      }
      const event: SseEvent = {
        event: this.eventName || 'message',
        ...(this.eventId !== undefined && { id: this.eventId }),
        data: this.dataLines.join('\n'),
      }
      this.eventName = ''
      this.eventId = undefined
      this.dataLines = []
      return event
    }
    if (line.startsWith(':')) return null

    const colon = line.indexOf(':')
    const field = colon === -1 ? line : line.slice(0, colon)
    let value = colon === -1 ? '' : line.slice(colon + 1)
    if (value.startsWith(' ')) value = value.slice(1)

    if (field === 'event') {
      this.eventName = value
    } else if (field === 'id' && !value.includes('\u0000')) {
      this.eventId = value
    } else if (field === 'data') {
      this.dataLines.push(value)
    }
    return null
  }
}

export async function* readSseEvents(
  body: ReadableStream<Uint8Array>,
  signal?: AbortSignal,
): AsyncGenerator<SseEvent> {
  const reader = body.getReader()
  const decoder = new TextDecoder('utf-8')
  const parser = new SseParser()
  try {
    while (true) {
      if (signal?.aborted) throw abortError()
      const { done, value } = await reader.read()
      if (done) break
      if (!value) continue
      const text = decoder.decode(value, { stream: true })
      for (const event of parser.feed(text)) yield event
    }
    const tail = decoder.decode()
    if (tail) {
      for (const event of parser.feed(tail)) yield event
    }
    parser.end()
  } finally {
    try {
      reader.releaseLock()
    } catch {
      // The reader may already be closed or errored.
    }
  }
}
