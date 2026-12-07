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
      feedback: new Map(),
      choices: [],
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

// 以下菜品、价格和位置都是 fixture 示例，不是真实菜单。三张卡覆盖：完整信息、
// 超长菜名且缺位置、价格未知；均无图片，用于检查纯文字卡片布局。
const FIXTURE_FOODS = [
  {
    food_id: 'food_fixture_1', food_name: '番茄牛腩饭', restaurant_id: 'rest_fixture_3', restaurant_name: '第三食堂（示例）',
    location: '二楼 12 号窗口', category: '盖饭', variants: [
      { variant_id: 'var_fixture_1_std', name: '标准份', price_yuan: 18.5, active: true },
      { variant_id: 'var_fixture_1_big', name: '大份', price_yuan: 21, active: true },
    ],
    reason: '契约 fixture 示例：在预算内，米饭主食，口味偏酸甜。', annotations: [], tags: ['米饭'],
  },
  {
    food_id: 'food_fixture_2', food_name: '港式叉烧双拼饭配例汤（加大份，含溏心蛋与时蔬）', restaurant_id: 'rest_fixture_1', restaurant_name: '第一食堂（示例）',
    location: null, category: '烧腊', variants: [
      { variant_id: 'var_fixture_2_big', name: '加大份', price_yuan: 22, active: true },
    ],
    reason: '契约 fixture 示例：菜名很长、位置未记录，用于检查换行与未知值。', annotations: ['推断：微辣'], tags: [],
  },
  {
    food_id: 'food_fixture_3', food_name: '清汤牛肉面', restaurant_id: 'rest_fixture_3', restaurant_name: '第三食堂（示例）',
    location: '一楼面档', category: '面食', variants: [
      { variant_id: 'var_fixture_3_std', name: null, price_yuan: null, active: true },
    ],
    reason: '契约 fixture 示例：价格未知，不能显示为零元。', annotations: [], tags: ['面'],
  },
]

const FIXTURE_SOURCE = {
  source_id: 'src_fixture', type: 'workbook', name: '契约 fixture 示例数据', url: null,
  evidence_ref: 'fixture', collected_at: null, scope: 'food',
}

function cardOf(food) {
  const variant = food.variants[0]
  return {
    card_id: food.food_id + ':' + variant.variant_id,
    food_id: food.food_id,
    variant_id: variant.variant_id,
    restaurant_id: food.restaurant_id,
    food_name: food.food_name,
    variant_name: variant.name,
    price_yuan: variant.price_yuan,
    currency: 'CNY',
    restaurant_name: food.restaurant_name,
    location: food.location,
    image_url: null,
    reason: food.reason,
    annotations: food.annotations,
    source_ids: ['src_fixture'],
  }
}

function card() {
  return cardOf(FIXTURE_FOODS[0])
}

function foodDetailOf(food) {
  return {
    food_id: food.food_id, food_name: food.food_name, restaurant_id: food.restaurant_id,
    restaurant_name: food.restaurant_name, location: food.location, category: food.category,
    image_url: null, currency: 'CNY', active: true, restaurant_active: true, review_hold: false,
    variants: food.variants, tags: food.tags, sources: [FIXTURE_SOURCE],
  }
}

function resultFor(text, userText = '') {
  if (userText.includes('第二个在哪')) {
    const second = FIXTURE_FOODS[1]
    return {
      kind: 'answer', text: '第二道「' + second.food_name + '」在' + second.restaurant_name + '，具体窗口位置没有记录。',
      cards: [], alternatives: [], partial: false, warnings: [], sources: [],
    }
  }
  if (userText.includes('换一批')) {
    return {
      kind: 'recommendation', text: '换了一批，只找到 1 道符合条件的。',
      cards: [cardOf(FIXTURE_FOODS[2])], alternatives: [], partial: true,
      warnings: ['fixture 示例：剩余候选不足三道。'], sources: [FIXTURE_SOURCE],
    }
  }
  const result = {
    kind: 'recommendation',
    text,
    cards: FIXTURE_FOODS.map(cardOf),
    alternatives: [],
    partial: false,
    warnings: [],
    sources: [FIXTURE_SOURCE],
  }
  if (userText.includes('店')) {
    result.restaurant_cards = [{
      restaurant_id: 'rest_fixture_3', restaurant_name: '第三食堂（示例）', location: '学生活动中心旁',
      opening_status: 'open', closes_at: '20:30', categories: ['盖饭', '面食'],
      preview: [cardOf(FIXTURE_FOODS[0])], sources: [FIXTURE_SOURCE],
    }]
  }
  return result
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
  const finalText = '测试回复：分批事件已收到。以下三道是 fixture 示例，不是真实菜单。'
  let finished = false

  function finish() {
    if (finished) return
    finished = true
    turn.status = 'completed'
    turn.result = resultFor(finalText, turn.text)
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

  // 公开菜单接口（不需要登录），返回 fixture 示例菜品。
  const foodMatch = /^\/api\/v1\/foods\/([^/]+)$/.exec(path)
  if (foodMatch && req.method === 'GET') {
    const food = FIXTURE_FOODS.find((item) => item.food_id === decodeURIComponent(foodMatch[1]))
    if (!food) sendError(res, 404, 'not_found', '未找到该菜品')
    else sendJson(res, 200, foodDetailOf(food))
    return
  }
  if (path === '/api/v1/foods' && req.method === 'GET') {
    const q = url.searchParams.get('q') ?? ''
    const budget = Number(url.searchParams.get('budget_yuan') ?? 'Infinity')
    const items = FIXTURE_FOODS
      .filter((food) => !q.trim() || food.food_name.includes(q.trim()) || (food.category ?? '').includes(q.trim()))
      .filter((food) => food.variants.some((variant) => variant.price_yuan === null || variant.price_yuan <= budget))
      .map(foodDetailOf)
    sendJson(res, 200, { items })
    return
  }
  const menuMatch = /^\/api\/v1\/restaurants\/([^/]+)\/menu$/.exec(path)
  if (menuMatch && req.method === 'GET') {
    const restaurantId = decodeURIComponent(menuMatch[1])
    sendJson(res, 200, {
      restaurant_id: restaurantId,
      items: FIXTURE_FOODS.filter((food) => food.restaurant_id === restaurantId).map(foodDetailOf),
    })
    return
  }

  const account = authenticated(req, res)
  if (!account) return

  if (path === '/api/v1/me/food-feedback' && req.method === 'GET') {
    const foodId = url.searchParams.get('food_id') ?? ''
    sendJson(res, 200, account.feedback.get(foodId) ?? { food_id: foodId, value: null, updated_at: null })
    return
  }
  const feedbackMatch = /^\/api\/v1\/me\/food-feedback\/([^/]+)$/.exec(path)
  if (feedbackMatch && req.method === 'PUT') {
    const body = await readBody(req).catch(() => ({}))
    const foodId = decodeURIComponent(feedbackMatch[1])
    if (body.value !== null && body.value !== 'liked' && body.value !== 'disliked') {
      sendError(res, 400, 'invalid_input', '反馈值不正确')
      return
    }
    const entry = { food_id: foodId, value: body.value, updated_at: body.value === null ? null : nowIso() }
    account.feedback.set(foodId, entry)
    sendJson(res, 200, entry)
    return
  }
  if (path === '/api/v1/me/meal-choices' && req.method === 'GET') {
    sendJson(res, 200, { items: [...account.choices].reverse(), next_cursor: null })
    return
  }
  if (path === '/api/v1/me/meal-choices' && req.method === 'POST') {
    const body = await readBody(req).catch(() => ({}))
    const existing = account.choices.find((item) => item.client_choice_id === body.client_choice_id)
    if (existing) {
      sendJson(res, 200, existing)
      return
    }
    const food = FIXTURE_FOODS.find((item) => item.food_id === body.food_id)
    const variant = food?.variants.find((item) => item.variant_id === body.variant_id)
    if (!food || !variant) {
      sendError(res, 404, 'not_found', '未找到该规格')
      return
    }
    const choice = {
      choice_id: nextId('choice'), client_choice_id: body.client_choice_id, food_id: food.food_id,
      variant_id: variant.variant_id, created_at: nowIso(), food_name: food.food_name,
      restaurant_name: food.restaurant_name, variant_name: variant.name,
    }
    account.choices.push(choice)
    sendJson(res, 201, choice)
    return
  }
  const choiceMatch = /^\/api\/v1\/me\/meal-choices\/([^/]+)$/.exec(path)
  if (choiceMatch) {
    const choiceId = decodeURIComponent(choiceMatch[1])
    const index = account.choices.findIndex((item) => item.choice_id === choiceId)
    if (index < 0) {
      sendError(res, 404, 'not_found', '未找到该选择')
      return
    }
    if (req.method === 'GET') {
      sendJson(res, 200, account.choices[index])
      return
    }
    if (req.method === 'DELETE') {
      account.choices.splice(index, 1)
      res.writeHead(204)
      res.end()
      return
    }
  }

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
