# MealMate Server

Go 后端工程。同一服务提供用户业务、菜单查询和会话内推荐。通过运行模式选择固定回复、本地菜单基线或 tRPC-Agent-Go 的多轮用餐 Agent。

## 初始化本地演示账号

在本目录执行。首次从空库开始时按顺序执行九个迁移；已有数据库只执行尚未应用的迁移。迁移 003 会保留有效资料，遇到旧库中的纯空白资料会中止，核实该行后再重试。

```sh
sqlite3 -bail mealmate.db < migrations/001_menu.sql
sqlite3 -bail mealmate.db < migrations/002_users.sql
sqlite3 -bail mealmate.db < migrations/003_profile_whitespace.sql
sqlite3 -bail mealmate.db < migrations/004_conversations.sql
sqlite3 -bail mealmate.db < migrations/005_turns_messages.sql
sqlite3 -bail mealmate.db < migrations/006_food_feedback.sql
sqlite3 -bail mealmate.db < migrations/007_meal_choice.sql
sqlite3 -bail mealmate.db < migrations/008_meal_search.sql
sqlite3 -bail mealmate.db < migrations/009_pending_meal.sql
sqlite3 -bail mealmate.db < migrations/010_turn_card_reference.sql
python3 scripts/init_demo_accounts.py --db mealmate.db
```

在隐藏输入提示处填写团队约定的演示密码。命令只创建缺少的 admin1、admin2，使用独立随机盐。重复运行会保留原账号 ID、凭据及资料。首次保存饮食资料时才创建 user_profile 记录。

## 本地启动

需要 Go 1.27、CGO 和 C 编译器。日常开发、前后端联调和 Agent 功能验收使用真实 DeepSeek。首次配置时，以 .env.example 为模板在后端目录创建 .env.local，填写模型名和密钥。完成数据库迁移后，在后端目录启动服务。

```bash
set -a
. ./.env.local
set +a
MEALMATE_AGENT_MODE=deepseek go run ./cmd/server
```

数据库路径必填；文件不存在或缺少十二张业务表之一时，服务启动失败。相对路径从当前目录解析，每个 SQLite 连接都开启外键约束。

默认监听 `127.0.0.1:8080`：

```bash
curl http://127.0.0.1:8080/healthz
```

成功返回 `{"status":"ok","service":"mealmate-server"}`。此接口只说明进程能响应，不代表数据库或模型已接通。

可通过环境变量更换地址；程序不会自动读取 `.env`：

```bash
MEALMATE_HTTP_ADDR=0.0.0.0:8080 go run ./cmd/server
```

此配置可用于局域网真机联调。收到 SIGINT / SIGTERM 后，服务最多等待 10 秒完成已有请求再退出。轮次执行时限为 30 秒，执行器须响应 context 取消；HTTP 写超时为 45 秒。每个 SQLite 文件由一个服务实例使用。启动接收请求前，遗留 pending 轮次转为可重试的 server_interrupted，重新登录可查看原结果或错误。

查询周五中午 15 元以内含“饭”的菜，使用 URL 编码保留时区中的加号：

```sh
curl -G 'http://127.0.0.1:8080/api/v1/foods' --data-urlencode 'q=饭' --data-urlencode 'budget_yuan=15' --data-urlencode 'at=2026-11-20T12:00:00+08:00'
```

## 检查与构建

```bash
test -z "$(gofmt -l .)"
go vet ./...
go test -race ./...
go build -o bin/mealmate-server ./cmd/server
```

CI 在 Linux 上执行以上检查。SQLite 驱动见 go.mod，模块校验和见 go.sum。

## 目录与协作

- `cmd/server/`：配置、信号处理与启动装配。
- `internal/platform/httpserver/`：HTTP 路由与健康检查测试。
- `specs/`：后端需求、模型、任务与测试设计。

Rihan 负责用户业务，Jingxu 负责菜单与 Agent。可用 `GET /api/v1/foods/{id}` 获取当前菜品详情，例如 `curl http://127.0.0.1:8080/api/v1/foods/F_BF_059`。测试账号通过 `POST /api/v1/auth/login` 登录，将返回的 access_token 放入 Authorization: Bearer 请求头后，可使用 `GET /api/v1/me/profile` 和 `PUT /api/v1/me/profile`。

开发依据：[共享 Spec](../docs/specs/开发-spec.md)、[开发分工](../docs/开发分工.md)、[后端 Specs](specs/README.md)。

登录后使用同一个 Bearer 凭据调用 `POST /api/v1/conversations` 创建会话、`GET /api/v1/conversations?limit=20` 查看自己的会话列表。

会话内 POST messages 需要 client_message_id 和 text，首次通过 SSE 接收所配置模式的回复；相同编号与正文重试时返回已存结果 JSON。GET messages 分页读回历史，GET requests/{client_message_id} 定位单轮。三个路径均位于 /api/v1/conversations/{id}/，要求会话所有者的 Bearer 凭据。

首次发送消息会启动一个服务进程内的后台任务。客户端先收到 accepted，保持 SSE 连接可收到终态；断线后通过原编号定位。正常停服先停止受理并取消在途执行，等待任务保存状态后再关闭数据库。

## 校园菜单问答

使用 menu 或 deepseek 模式，通过现有登录和聊天接口发送“你好，你能帮我做什么？”，再发送“学校哪家有牛肉面？”。无资料账号也能查到已登记的餐厅、规格和价格。deepseek 模式由模型决定如何回应问候，以及何时调用 lookup_fact 读取真实菜单或本会话卡片。menu 模式使用固定规则。固定回复模式仍用于测试。React 当前会向未完成资料的账号先显示资料页，这个无资料场景可以直接通过后端验证。

## 菜单推荐与追问

在执行完 001–010 迁移、已导入菜单的数据库上启动。用测试账号登录，在资料页填写口味并明确填写忌口。同一会话中，推荐后可发送“换一批”，每次最多再看三道未展示的菜。迁移前的会话需要重新描述一次找餐条件。可在同一个消息接口测试“午饭 15 元以内吃什么”和“今天中午吃什么”。

| MEALMATE_AGENT_MODE | 服务行为 |
| --- | --- |
| demo（默认） | 固定 answer，供传输与恢复测试 |
| menu | 离线可用，查询 SQLite，按候选顺序取最多三道，提供固定流程评测基线 |
| deepseek | 使用 tRPC-Agent-Go v1.11.2 处理新消息；lookup_fact 查事实，search_menu 查候选后选规格；需在服务端设置 DEEPSEEK_API_KEY 和 MEALMATE_MODEL |

离线回归需要固定的菜单候选顺序时，可从后端目录单独运行以下对照模式。

```sh
MEALMATE_AGENT_MODE=menu MEALMATE_DB_PATH=./mealmate.db go run ./cmd/server
```

例如“午饭15元以内吃面”，Go 先确定午餐、面食和 15 元上限。在 deepseek 模式下，“中午想来碗面，手头就十五块”由同一个选菜 Agent 调用 `search_menu`，传入 `meal=lunch`、`keyword=面`、`max_budget_yuan="15"`。Go 核对原话后查询 SQLite。漏传预算、改额或遗漏本轮忌口时，回复会请用户澄清。正确传入“别放花生”但缺少逐菜依据时，回复会说明原因。menu 模式支持规则句，遇到这类口语句会请用户澄清。[菜单查询设计](../docs/superpowers/specs/2026-11-22-meal-intent-design.md)

模型模式将本轮请求、用户填写的口味偏好以及过滤后的候选名称、餐厅、规格编号、价格传给配置的 DeepSeek 模型。模型输出规格编号；Go 重新查询资料和菜单、核对所选规格、组装来源与卡片，随后发送正文增量并保存最终快照。推荐目标为三道；复核后所选数量不足时，使用最新候选重选一次。仍少选则返回可重试错误。确实只有一或两道合格时返回全部，并在 warnings 中说明数量不足的原因。模型格式错误、未使用菜单工具或输出候选范围之外的编号，轮次以错误收尾。

每次工具循环会带入本账号、本会话最近六轮成功对话中的用户消息和公开答复，每条历史消息最多 400 个字符。收到菜单候选后，适配器请求 JSON 格式的规格编号。服务端校验模型流的结束标记和最终选择，再发布卡片。浏览器会先收到已执行的查询步骤，可以在正文准备好前显示进度；首段涉及价格或配料时要等核实完成。

在后端环境中设置 `MEALMATE_THINKING=enabled` 可开启供应商思考模式，默认值为 `disabled`。两种模式都使用 DeepSeek。查看营业餐厅时，服务端保存查询时刻、全部匹配、当次展示的餐厅及营业状态未知的数量。“就这三家吗？”沿用当时的查询范围。只有三家被展示、总共五家营业时，回答会列明这两个数量。

本阶段支持今天的一餐、可选十进制元预算和饭/面关键词。明确早餐、午餐、晚餐时按校园本地 08:00、12:00、18:00 查询，其他已识别问法用当前时间。含未支持条件的请求返回澄清。每道菜取一个有效规格，优先已知最低价；喜欢的菜优先进入最多 36 道的候选窗口。当前已核对的说明按句流式发送，在同一会话发送“第二个在哪？”可读取最近一次成功推荐的第二张卡片，按当时记录的餐厅和位置回答。新会话或卡片不足时返回澄清。在 deepseek 模式下由模型请求事实工具读取 SQLite 快照。

待补用餐条件和来源轮次保存在 pending_meal，与本轮终态一起提交。例如“有点想吃面”后补“就午饭，十五块以内”，再说“换成饭，预算不变”，会按同一午餐预算改查米饭。日常聊天、问候及本餐澄清直接展示模型自己的措辞；模型提出的具体事实经工具核对后发布。餐厅营业时间按校园日期和已登记时段回答，实时库存需要另行确认。

在已保存条件的“换一批”轮次，模型调用无业务参数的 search_menu。Go 用本账号本会话已绑定条件查菜单，复核与首次推荐相同。推荐正文概括结果数量，逐菜的规格、价格和来源随 cards 发布。

登录后 GET /api/v1/me/meal-choices 可跨设备读取本人有效选择，支持 limit、cursor。列表名称来自当前菜单，选择时间是创建记录的时间，不能用于推断实际就餐。详见共享 spec §6.1。
