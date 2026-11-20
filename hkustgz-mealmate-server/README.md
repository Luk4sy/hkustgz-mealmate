# MealMate Server

Go 后端工程。当前已实现 HTTP 服务入口和进程存活检查；后续在同一服务中接入 tRPC-Agent-Go 与用户业务，不另建 Agent HTTP 服务。

## 初始化本地演示账号

在本目录执行。首次从空库开始时按顺序执行七个迁移；已有数据库只执行尚未应用的迁移。迁移 003 会保留有效资料，遇到旧库中的纯空白资料会中止，核实该行后再重试。

```sh
sqlite3 -bail mealmate.db < migrations/001_menu.sql
sqlite3 -bail mealmate.db < migrations/002_users.sql
sqlite3 -bail mealmate.db < migrations/003_profile_whitespace.sql
sqlite3 -bail mealmate.db < migrations/004_conversations.sql
sqlite3 -bail mealmate.db < migrations/005_turns_messages.sql
sqlite3 -bail mealmate.db < migrations/006_food_feedback.sql
sqlite3 -bail mealmate.db < migrations/007_meal_choice.sql
python3 scripts/init_demo_accounts.py --db mealmate.db
```

在隐藏输入提示处填写团队约定的演示密码。命令只创建缺少的 admin1、admin2，使用独立随机盐。重复运行会保留原账号 ID、凭据及资料。首次保存饮食资料时才创建 user_profile 记录。

## 本地启动

需要 Go 1.27、CGO 和 C 编译器。先执行上述迁移，再在本目录运行：

```bash
export MEALMATE_DB_PATH="./mealmate.db"
go run ./cmd/server
```

数据库路径必填；文件不存在或缺少九张业务表之一时，服务启动失败。相对路径从当前目录解析，每个 SQLite 连接都开启外键约束。

默认监听 `127.0.0.1:8080`：

```bash
curl http://127.0.0.1:8080/healthz
```

成功返回 `{"status":"ok","service":"mealmate-server"}`。此接口只说明进程能响应，不代表数据库或模型已接通。

可通过环境变量更换地址；程序不会自动读取 `.env`：

```bash
MEALMATE_HTTP_ADDR=0.0.0.0:8080 go run ./cmd/server
```

此配置可用于局域网真机联调。收到 SIGINT / SIGTERM 后，服务最多等待 10 秒完成已有请求再退出。当前 HTTP 写超时为 15 秒，接入 SSE 时需按对话执行时限重新配置。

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

会话内 POST messages 需要 client_message_id 和 text，首次收到固定测试回复的 SSE；相同编号与正文重试时返回已存结果 JSON。GET messages 分页读回历史，GET requests/{client_message_id} 定位单轮。三个路径均位于 /api/v1/conversations/{id}/，要求会话所有者的 Bearer 凭据。
