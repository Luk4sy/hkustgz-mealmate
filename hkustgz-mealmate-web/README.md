# MealMate Web

港科广校园用餐推荐应用的浏览器前端，使用 React 18、TypeScript 和 Vite 7。支持桌面和手机窄屏，覆盖登录、资料填写、会话历史、发送消息与流式回复。

当前 React 基线为 feat/react-web 的首版页面。后端联调目标为 dev/jingxu 的 de38bc9，支持 demo、menu 和 deepseek。重构范围、后端能力和验收方式见[前端重构规格](specs/README.md)。

## 环境

- Node 24（见 `.nvmrc`），npm 11。
- 本地 Go 服务，默认 `http://127.0.0.1:8080`。
- 开发服务器只监听 `127.0.0.1:5173`，同源代理 `/api/v1` 和 `/healthz`，浏览器不直接跨域访问 Go 服务。

## 安装与开发

```bash
npm ci
npm run dev
```

打开 <http://127.0.0.1:5173>。若 Go 服务不在默认地址，复制 `.env.example` 为未跟踪的 `.env.local` 并修改：

```bash
MEALMATE_PROXY_TARGET=http://127.0.0.1:8080
```

也可以在命令前直接设置同名环境变量。代理目标只在启动开发服务器或预览服务器时读取，修改后需重启。

真机访问同一局域网时，需要让 Vite 监听可达地址（例如 `npm run dev -- --host 0.0.0.0`），并把代理目标改成手机可达的 Go 服务地址；仓库默认配置不暴露到局域网。

## 常用命令

| 命令 | 作用 |
| --- | --- |
| `npm run dev` | Vite 开发服务器，5173 端口 |
| `npm run build` | 生产构建到 `dist/` |
| `npm run preview` | 本地预览生产构建，4173 端口，仍代理 API |
| `npm run typecheck` | TypeScript 严格类型检查 |
| `npm test` | Node 内置测试运行器，覆盖 `src/**/*.test.ts` |
| `npm run check:build` | 检查 `dist/index.html` 引用的 JS/CSS 存在且非空，并拒绝 Taro 残留产物 |
| `npm run fixture` | 启动零依赖契约 fixture，8081 端口；不是 Go 后端 |

## 页面流程

1. 登录页提交账号密码，请求 `POST /api/v1/auth/login`；登录成功后读取资料。
2. 资料未填写时进入资料页，两项内容均为必填（各 1–2000 个 Unicode 码点）；保存失败保留草稿，保存成功后进入对话页。
3. 对话页列出已有会话，可新建会话；进入会话后按旧到新读取历史消息。
4. 输入消息后按 Enter 发送，Shift+Enter 换行；输入法组合期间不触发发送。首次发送前按账号保存会话编号、`client_message_id` 和原文。
5. POST 先看 HTTP 状态，再按 `Content-Type` 分流：`text/event-stream` 读取 SSE，`application/json` 作为同编号重放处理。
6. 助手消息上方是可折叠的「处理过程」，下方是流式正文。`progress` 的 `data.text` 按序进入过程区，`text_delta` 的 `data.text` 原样追加，`result.text` 到达后替换临时正文且卡片只渲染一次。
7. 刷新页面后按原 `client_message_id` 定位未完成轮次；定位立即执行一次，其后每 2 秒一次，最多 15 次或 30 秒。到限进入未确认状态，不自动发送新消息。
8. 401 清除本地认证并回登录页；网络失败、5xx 和协议异常保留待确认记录与输入，不把“没收到响应”当成服务端没有执行。

资料草稿、待确认发送和会话编号按账号隔离，键名以 `mealmate.v1.account.<encodeURIComponent(username)>` 开头；认证会话保存在 `mealmate.v1.auth`。退出登录只清认证，不清同账号待确认记录。浏览器本地存储不可用时页面会提示，并禁用依赖持久化的发送。

## 已接通的真实接口

以下请求由当前页面实际调用，走 Bearer 凭据和同源代理：

- `GET /healthz`
- `POST /api/v1/auth/login`
- `GET /api/v1/me/profile`
- `PUT /api/v1/me/profile`
- `GET /api/v1/conversations`
- `POST /api/v1/conversations`
- `GET /api/v1/conversations/{conversation_id}/messages`
- `POST /api/v1/conversations/{conversation_id}/messages`
- `GET /api/v1/conversations/{conversation_id}/requests/{client_message_id}`

2026-11-23 重构后新增接通（同样经同源代理，已用 Go menu 模式在浏览器实测）：

- `GET /api/v1/foods?budget_yuan=&q=&at=`：搜菜单（公开菜单，未按个人忌口与反馈筛选）
- `GET /api/v1/foods/{food_id}`：详情、当前规格与来源；历史卡片保留当时价格和位置，详情另列“推荐时的记录”与变化
- `GET /api/v1/me/food-feedback?food_id=`、`PUT /api/v1/me/food-feedback/{food_id}`：喜欢／不喜欢／再点一次取消
- `POST /api/v1/me/meal-choices`、`DELETE /api/v1/me/meal-choices/{choice_id}`：“就吃这个”与撤销

“第二个在哪？”和“换一批”是输入框上方的快捷按钮，通过同一个发送消息接口提交原文；服务端返回什么就显示什么。

实现约定：

- 卡片按 `card_id`、`food_id`、`variant_id` 解析；缺编号的卡片不显示并提示数量。`price_yuan` 为 null 显示“价格未知”，0 显示“¥0.00”。
- `image_url` 只接受 http(s) 图片地址；菜单里的“商品图在小程序中可见，未导出”等说明文字和供应商 `/nopic/` 占位图按无图处理，此时卡片是纯文字餐单布局；图片加载失败也会折叠。
- 与正文完全相同的 warning 只显示一次。
- 用餐选择按账号保存在 `mealmate.v1.account.<username>.mealChoices`（`pending` 与 `confirmed`）。POST 前先落盘；响应丢失进入“选择待确认”，刷新后不自动重发，由用户点“确认”以原 `client_choice_id` 重试。侧栏“我的选择”读取当前账号的服务端列表。换浏览器登录后可查看、撤销已确认的选择，另一端点“刷新选择”即可同步。
- 反馈状态按菜品串行写入；PUT 结果未知时读回服务器当前值并说明，不锁死按钮。

## 契约 fixture

fixture 用于验证分批事件、流式中文字符跨块、半帧和卡片只出现一次，不代表真实后端：

```bash
# 终端 1
npm run fixture

# 终端 2（避免和真实开发服务器抢 5173）
MEALMATE_PROXY_TARGET=http://127.0.0.1:8081 npm run dev -- --port 5175
```

打开 <http://127.0.0.1:5175>，使用 `fixture` / `fixture-pass`。fixture 按时间发送两条 progress、分两次写入的 `text_delta`、一条推荐结果和 done；卡片明确标注为 fixture 示例。真实联调记录与 fixture 记录必须分开。

2026-11-27 起 fixture 的推荐返回三张示例卡（完整信息、超长菜名且缺位置、价格未知），补齐了 `variant_id` 和 `restaurant_id`（旧卡缺编号，会被前端按契约丢弃）。消息含“第二个在哪”返回普通回答，含“换一批”返回 1 道的部分结果，含“店”额外返回一张餐厅卡。另提供公开的 `/foods`、`/foods/{id}`、`/restaurants/{id}/menu` 及登录后的反馈、用餐选择接口，便于预览整套交互。所有菜名、餐厅、价格均为示例，餐厅名带“（示例）”。

## 界面与用餐条件

2026-11-27 界面升级：暖色餐桌视觉、推荐卡片网格（手机为单列）、用餐条件栏、按校园日期分组的会话列表、卡片化的资料页与登录页。公开接口与数据契约未改动。

对话顶部的用餐条件栏只在浏览器内生效，不是服务端状态：

- 餐次默认按校园时间（UTC+8）推断，并标注“校园时间 HH:MM”；预算默认显示“预算未说”。
- 点选餐次或预算后，这些词作为可删除的标签出现在输入框里，输入框下方显示“将发送：…”；发送时按原话拼在消息开头（如“午饭，15 元以内，想吃面”），用户气泡里显示的就是实际发送的文本。服务端受理后标签清空，条件栏改为“你刚才说的”。只记在当前页面内存里，刷新后不保留。
- 口味取自资料里的喜好原文（截断显示），点击进入资料页修改。
- 快捷按钮“第二个在哪？”“换一批”不附带条件词，原样发送。

## 构建与检查

```bash
npm ci
npm run typecheck
npm test
npm run build
npm run check:build
```

生产产物为 `dist/index.html` 和 `dist/assets/`。`npm run check:build` 会解析入口 HTML 的 `/assets/*.js`、`/assets/*.css` 引用，确认文件存在且非空；部署时由静态服务器提供 `dist/`，并把同源 `/api/v1`、`/healthz` 反向代理到 Go 服务。`npm run preview` 只用于本机检查，不是生产部署方案。

## 验收边界

- 已用真实 Go 服务验证桌面流程；手机验收使用 headless Chrome 的 390×844、DPR 3 模拟视口，不是实机。需要实机结论时必须另行记录设备、浏览器版本和网络环境。
- 2026-11-20 首版报告的流式帧与卡片用 fixture 验证；11 月 21 日后另有 Go menu 模式的浏览器验收。
- 构建和单元测试通过不等于真实 Agent、推荐质量、弱网或真实手机已验收。

本轮浏览器验收（2026-11-20，headless Chrome 157）：

- 真实 Go 后端、桌面 1440×900：登录、首次保存资料、新建会话、Enter 发送、固定回复、刷新后同会话只有一轮历史；服务重启使凭据失效后发送回到登录页，待确认记录仍按账号保留，重新登录后按原编号定位到 404，点击“用原编号重试”以同一 `client_message_id` 只发送一次并收到一条固定回复。
- 真实 Go 后端、390×844 DPR 3 模拟视口：触屏完成登录、资料编辑保存、新建会话、发送、固定回复与刷新恢复，页面无横向滚动。
- 契约 fixture、桌面：流式回复途中刷新页面，重新进入后按原编号每 2 秒定位，最终只出现一条用户消息和一条助手结果，没有第二次 POST；最后一帧之前可展开过程区并读到首段正文。
- `npm run preview` 的 4173 端口：`dist/index.html` 引用的 JS/CSS 均以 200 加载，真实 Go 后端登录和发送成功，桌面与 390 宽视口均可操作。

本轮浏览器验收（2026-11-23，headless Chromium 156，Go `de38bc9` menu 模式，已迁移至 008 的菜单库副本，独立测试账号，资料“无忌口”）：

- 桌面 1440×900 与 390×844（DPR 2）模拟视口，均非实机。“晚饭12元以内吃饭”→ 3 张卡（蛋炒粉-面-饭 ¥10.00、蛋火腿炒粉-面-饭 ¥12.00、肉酱饭 ¥6.00）→ “第二个在哪？”回答第二张的餐厅与位置 → “换一批”返回 no_results（该条件下只有这 3 道）→ 刷新后三轮与卡片顺序、价格不变。
- 把副本中 SX_067 改为 13 元后打开旧卡详情：详情显示当前 ¥13.00 和“价格有变化”，历史卡仍为 ¥12.00；Esc 关闭后焦点回到原“详情”按钮。
- 喜欢 → 不喜欢 → 取消，每步读回服务器值一致；“就吃这个”后反馈不变，刷新仍显示已选，撤销后数据库该记录 `deleted_at` 非空。
- 让请求到达服务器再丢弃响应：反馈 PUT 进入待确认并读回当前值；选择 POST 进入“选择待确认”，刷新后无自动 POST，换账号看不到，换回后点“确认”以原编号完成，数据库仍只有一条；撤销响应丢失后“再次撤销”复用同一 choice_id。
- 真实菜单“午饭50元以内吃面”有 3 张真实图片，以缩略图显示；“午饭30元以内吃饭”的图片字段为“未导出”说明，按纯文字显示。部分结果、备选、未知价格、零价、缺位置、推断标注和缺失来源用浏览器内注入的契约 fixture 验证，不是后端返回。
- 搜菜单：晚餐 ¥5 以内“加”返回加拉面、加乌冬面并可打开详情；1.234 被前端提示拒绝；¥0 显示零结果说明。
- 未验证：真实 DeepSeek（本机后端未配置凭据）、真机与软键盘、中文输入法组合输入（逻辑沿用 `isComposing` 判断，未实测）、Safari/Firefox。

## 目录

- `src/pages/`：登录、资料、对话页面。
- `src/components/`：菜品卡与结果、详情、搜菜单、反馈与选择控件、弹出面板。
- `src/services/`：HTTP、契约校验、SSE 解析、聊天与健康检查。
- `src/features/`：本地状态、恢复、错误与账号隔离。
- `src/types/`：共享契约对应的传输类型。
- `specs/`：前端需求、状态模型、任务和测试设计。
- `scripts/`：构建产物检查与契约 fixture。

开发依据：[共享 Spec](../docs/specs/开发-spec.md)、[开发分工](../docs/开发分工.md)、[前端 Specs](specs/README.md)。
