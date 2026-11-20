# MealMate Web

港科广校园用餐推荐应用的浏览器前端，使用 React 18、TypeScript 和 Vite 7。支持桌面和手机窄屏，覆盖登录、资料填写、会话历史、发送消息与流式回复。

当前为第一阶段交付：真实 Go 后端可完成登录、读取/首次保存资料、创建会话、发送消息并收到固定测试回复；推荐卡片、澄清、部分结果和反馈等业务结果尚未接入真实 Agent，相关展示先用契约 fixture 验证，不能当作真实联调结果。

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

Go 服务当前聊天只返回固定回复，SSE 实际发送 `accepted`、`result`、`done`，没有 `progress` 和 `text_delta`。共享 Spec §5.2 目前也未定义 `text_delta`；前端按“`text_delta` 的 data 为含 string text 的对象，可在 accepted 后、result 前出现零次或多次”实现，待契约确认后再与真实 Agent 联调。详见 [数据与状态模型](specs/design/data-model.md)。

尚未接入的后续能力：推荐卡片真实数据、菜品详情与来源、喜欢/不喜欢、就吃这个的创建与撤销。它们不在本阶段“已接通”范围内。

## 契约 fixture

fixture 用于验证分批事件、流式中文字符跨块、半帧和卡片只出现一次，不代表真实后端：

```bash
# 终端 1
npm run fixture

# 终端 2（避免和真实开发服务器抢 5173）
MEALMATE_PROXY_TARGET=http://127.0.0.1:8081 npm run dev -- --port 5175
```

打开 <http://127.0.0.1:5175>，使用 `fixture` / `fixture-pass`。fixture 按时间发送两条 progress、分两次写入的 `text_delta`、一条推荐结果和 done；卡片明确标注为 fixture 示例。真实联调记录与 fixture 记录必须分开。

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
- 流式 `progress`/`text_delta`、推荐卡片目前只由 fixture 验证，Go 固定回复不覆盖这些分支。
- 构建和单元测试通过不等于真实 Agent、推荐质量、弱网或真实手机已验收。

本轮浏览器验收（2026-11-20，headless Chrome 157）：

- 真实 Go 后端、桌面 1440×900：登录、首次保存资料、新建会话、Enter 发送、固定回复、刷新后同会话只有一轮历史；服务重启使凭据失效后发送回到登录页，待确认记录仍按账号保留，重新登录后按原编号定位到 404，点击“用原编号重试”以同一 `client_message_id` 只发送一次并收到一条固定回复。
- 真实 Go 后端、390×844 DPR 3 模拟视口：触屏完成登录、资料编辑保存、新建会话、发送、固定回复与刷新恢复，页面无横向滚动。
- 契约 fixture、桌面：流式回复途中刷新页面，重新进入后按原编号每 2 秒定位，最终只出现一条用户消息和一条助手结果，没有第二次 POST；最后一帧之前可展开过程区并读到首段正文。
- `npm run preview` 的 4173 端口：`dist/index.html` 引用的 JS/CSS 均以 200 加载，真实 Go 后端登录和发送成功，桌面与 390 宽视口均可操作。

## 目录

- `src/pages/`：登录、资料、对话页面。
- `src/services/`：HTTP、契约校验、SSE 解析、聊天与健康检查。
- `src/features/`：本地状态、恢复、错误与账号隔离。
- `src/types/`：共享契约对应的传输类型。
- `specs/`：前端需求、状态模型、任务和测试设计。
- `scripts/`：构建产物检查与契约 fixture。

开发依据：[共享 Spec](../docs/specs/开发-spec.md)、[开发分工](../docs/开发分工.md)、[前端 Specs](specs/README.md)。
