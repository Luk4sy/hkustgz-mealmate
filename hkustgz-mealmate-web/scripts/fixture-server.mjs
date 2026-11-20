#!/usr/bin/env node
// 契约 fixture：模拟共享 spec 的登录、资料、会话与 SSE 聊天协议。
// 仅用于前端分批事件/恢复验收，不是 Go 后端，也不是真实联调。
import http from 'node:http'

const port = Number(process.env.FIXTURE_PORT ?? 8081)
const accountName = 'fixture'
const accountPassword = 'fixture-pass'
const tokens = new Map()
const accounts = new Map()
let idCounter = 0

function nextId(prefix) {
  idCounter += 1
  return prefix + '_' + idCounter
}

function nowIso() {
  return new Date().toISOString()
}

function sendJson(res, status, body) {
  res.writeHead(status, {
    'Content-Type': 'application/json; charset=utf-8',
    'Cache-Control': 'no-store',
  })
  res.end(JSON.stringify(body))
}

function sendError(res, status, code, message) {
  sendJson(res, status, { error: { code, message }, request_id: nextId('req_error') })
}

function accountFor(username) {
  let account = accounts.get(username)
  if (!account) {
    account = {
      profile: { preferences_text: null, restrictions_text: null, profile_complete: false, updated_at: null },
      conversations: [],
      messages: new Map(),
      turns: new Map(),
    }
    accounts.set(username, account)
  }
  return account
}

function authenticated(req, res) {
  const header = req.headers.authorization ?? ''
  const match = /^Bearer (.+)$/.exec(header)
  const username = match ? tokens.get(match[1]) : undefined
  if (!username) {
    sendError(res, 401, 'unauthorized', '请重新登录')
    return null
  }
  return accountFor(username)
}

async function readBody(req) {
  const chunks = []
  let size = 0
  for await (const chunk of req) {
    size += chunk.length
    if (size > 64 * 1024) throw new Error('body too large')
    chunks.push(chunk)
  }
  if (chunks.length === 0) return {}
  return JSON.parse(Buffer.concat(chunks).toString('utf8'))
}

function writeEvent(res, name, data) {
  if (res.destroyed || res.writableEnded) return
  res.write('event: ' + name + '\ndata: ' + JSON.stringify(data) + '\n\n')
}

function writeSplitTextDelta(res, text) {
  const frame = Buffer.from('event: text_delta\ndata: ' + JSON.stringify({ text }) + '\n\n')
  const firstNonAscii = frame.findIndex((byte) => byte >= 0x80)
  const splitAt = firstNonAscii >= 0 ? firstNonAscii + 1 : Math.floor(frame.length / 2)
  if (res.destroyed || res.writableEnded) return
  res.write(frame.subarray(0, splitAt))
  setTimeout(() => {
    if (!res.destroyed && !res.writableEnded) res.write(frame.subarray(splitAt))
  }, 80)
}

function card() {
  return {
    card_id: 'card_fixture_1',
    food_id: 'food_fixture_1',
    food_name: '番茄牛腩饭',
    variant_name: '标准份',
    price_yuan: 18.5,
    currency: 'CNY',
    restaurant_name: '第三食堂',
    location: '二楼 12 号窗口',
    reason: '契约 fixture 示例卡片，不是真实菜品。',
  }
}

function resultFor(text) {
  return {
    kind: 'recommendation',
    text,
    cards: [card()],
    alternatives: [],
    partial: false,
    warnings: [],
    sources: [],
  }
}

function messageOf(message) {
  return {
    message_id: message.message_id,
    role: message.role,
    created_at: message.created_at,
    status: message.status,
    text: message.text,
    request_id: message.request_id,
    client_message_id: message.client_message_id,
    result: message.result,
    error: message.error,
  }
}

function turnOf(turn) {
  return {
    client_message_id: turn.client_message_id,
    request_id: turn.request_id,
    user_message_id: turn.user_message_id,
    assistant_message_id: turn.assistant_message_id,
    status: turn.status,
    result: turn.result,
    error: turn.error,
  }
}

function startStream(res, account, conversation, turn) {
  const accepted = {
    request_id: turn.request_id,
    user_message_id: turn.user_message_id,
    assistant_message_id: turn.assistant_message_id,
  }
  const messages = account.messages.get(conversation.conversation_id)
  const assistant = messages.find((message) => message.message_id === turn.assistant_message_id)
  const finalText = '测试回复：分批事件已收到。'
  let finished = false

  function finish() {
    if (finished) return
    finished = true
    turn.status = 'completed'
    turn.result = resultFor(finalText)
    assistant.status = 'completed'
    assistant.text = finalText
    assistant.result = turn.result
    conversation.updated_at = nowIso()
  }

  res.writeHead(200, {
    'Content-Type': 'text/event-stream; charset=utf-8',
    'Cache-Control': 'no-store',
    Connection: 'keep-alive',
  })
  writeEvent(res, 'accepted', accepted)

  const schedule = [
    [180, () => writeEvent(res, 'progress', { text: '正在查找食堂菜单' })],
    [650, () => writeEvent(res, 'progress', { text: '正在核对忌口' })],
    [1250, () => writeSplitTextDelta(res, '第一段：')],
    [1850, () => writeEvent(res, 'text_delta', { text: '推荐' })],
    [2450, () => writeEvent(res, 'text_delta', { text: '\n第二段：分批事件已收到。' })],
    [6000, () => {
      finish()
      writeEvent(res, 'result', turn.result)
    }],
    [6300, () => writeEvent(res, 'done', { status: 'completed' })],
    [6350, () => {
      if (!res.destroyed && !res.writableEnded) res.end()
    }],
  ]
  for (const item of schedule) setTimeout(item[1], item[0])
  res.on('close', () => {
    // 连接断开不代表服务端停止执行；fixture 仍完成本轮，供原编号定位。
    if (!finished) setTimeout(finish, 6000)
  })
}

const server = http.createServer(async (req, res) => {
  const url = new URL(req.url ?? '/', 'http://127.0.0.1:' + port)
  const path = url.pathname

  if (path === '/healthz' && req.method === 'GET') {
    sendJson(res, 200, { status: 'ok', service: 'mealmate-server' })
    return
  }

  if (path === '/api/v1/auth/login' && req.method === 'POST') {
    let body
    try {
      body = await readBody(req)
    } catch {
      sendError(res, 400, 'invalid_input', '请求格式不正确')
      return
    }
    if (body.username !== accountName || body.password !== accountPassword) {
      sendError(res, 401, 'invalid_credentials', '账号或密码不正确')
      return
    }
    const token = nextId('fixture_token')
    tokens.set(token, accountName)
    accountFor(accountName)
    sendJson(res, 200, {
      access_token: token,
      token_type: 'Bearer',
      expires_at: new Date(Date.now() + 24 * 60 * 60 * 1000).toISOString(),
    })
    return
  }

  const account = authenticated(req, res)
  if (!account) return

  if (path === '/api/v1/me/profile' && req.method === 'GET') {
    sendJson(res, 200, account.profile)
    return
  }

  if (path === '/api/v1/me/profile' && req.method === 'PUT') {
    let body
    try {
      body = await readBody(req)
    } catch {
      sendError(res, 400, 'invalid_input', '请求格式不正确')
      return
    }
    const prefs = body.preferences_text
    const restrictions = body.restrictions_text
    const valid = typeof prefs === 'string' && typeof restrictions === 'string'
      && prefs.trim() && restrictions.trim()
      && [...prefs].length <= 2000 && [...restrictions].length <= 2000
    if (!valid) {
      sendError(res, 400, 'invalid_input', '资料内容不符合要求')
      return
    }
    account.profile = {
      preferences_text: prefs,
      restrictions_text: restrictions,
      profile_complete: true,
      updated_at: nowIso(),
    }
    sendJson(res, 200, account.profile)
    return
  }

  if (path === '/api/v1/conversations' && req.method === 'GET') {
    const ordered = [...account.conversations].sort((a, b) => b.created_at.localeCompare(a.created_at))
    sendJson(res, 200, { items: ordered, next_cursor: null })
    return
  }

  if (path === '/api/v1/conversations' && req.method === 'POST') {
    const created = nowIso()
    const conversation = {
      conversation_id: nextId('conv_fixture'),
      created_at: created,
      updated_at: created,
    }
    account.conversations.push(conversation)
    account.messages.set(conversation.conversation_id, [])
    sendJson(res, 201, conversation)
    return
  }

  const conversationMatch = /^\/api\/v1\/conversations\/([^/]+)\/(messages|requests(?:\/([^/]+))?)$/.exec(path)
  if (!conversationMatch) {
    sendError(res, 404, 'not_found', '未找到该接口')
    return
  }
  const conversationId = decodeURIComponent(conversationMatch[1])
  const conversation = account.conversations.find((item) => item.conversation_id === conversationId)
  if (!conversation) {
    sendError(res, 404, 'not_found', '会话不存在')
    return
  }
  const messages = account.messages.get(conversationId)

  if (conversationMatch[2] === 'messages' && req.method === 'GET') {
    sendJson(res, 200, { items: messages.map(messageOf), next_cursor: null })
    return
  }

  if (conversationMatch[2] === 'messages' && req.method === 'POST') {
    let body
    try {
      body = await readBody(req)
    } catch {
      sendError(res, 400, 'invalid_input', '请求格式不正确')
      return
    }
    const clientMessageId = body.client_message_id
    const text = body.text
    const valid = typeof clientMessageId === 'string' && typeof text === 'string'
      && clientMessageId.trim() && text.trim()
      && [...clientMessageId].length <= 128 && [...text].length <= 4000
      && clientMessageId !== '.' && clientMessageId !== '..'
    if (!valid) {
      sendError(res, 400, 'invalid_input', '消息内容不符合要求')
      return
    }
    const key = conversationId + ':' + clientMessageId
    const existing = account.turns.get(key)
    if (existing) {
      if (existing.text !== text) {
        sendError(res, 409, 'idempotency_conflict', '同一消息编号不能发送不同内容')
        return
      }
      sendJson(res, 200, turnOf(existing))
      return
    }
    const created = nowIso()
    const userId = nextId('msg_user')
    const assistantId = nextId('msg_assistant')
    const turn = {
      client_message_id: clientMessageId,
      request_id: nextId('req'),
      user_message_id: userId,
      assistant_message_id: assistantId,
      status: 'pending',
      result: null,
      error: null,
      text,
    }
    messages.push({
      message_id: userId,
      role: 'user',
      created_at: created,
      status: 'completed',
      text,
      request_id: turn.request_id,
      client_message_id: clientMessageId,
      result: null,
      error: null,
    })
    messages.push({
      message_id: assistantId,
      role: 'assistant',
      created_at: created,
      status: 'pending',
      text: '',
      request_id: turn.request_id,
      client_message_id: null,
      result: null,
      error: null,
    })
    account.turns.set(key, turn)
    conversation.updated_at = created
    startStream(res, account, conversation, turn)
    return
  }

  if (conversationMatch[2]?.startsWith('requests') && req.method === 'GET') {
    const clientMessageId = decodeURIComponent(conversationMatch[3] ?? '')
    const turn = account.turns.get(conversationId + ':' + clientMessageId)
    if (!turn) {
      sendError(res, 404, 'not_found', '未找到该请求')
      return
    }
    sendJson(res, 200, turnOf(turn))
    return
  }

  sendError(res, 404, 'not_found', '未找到该接口')
})

server.listen(port, '127.0.0.1', () => {
  console.log('MealMate contract fixture listening on http://127.0.0.1:' + port + ' (' + accountName + '/' + accountPassword + ')')
})
