# MealMate Server

Go 后端工程。当前已实现 HTTP 服务入口和进程存活检查；后续在同一服务中接入 tRPC-Agent-Go、SQLite 与用户业务，不另建 Agent HTTP 服务。

## 本地启动

需要 Go 1.27（建议安装该系列最新补丁版）。在本目录执行：

```bash
go run ./cmd/server
```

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

## 检查与构建

```bash
test -z "$(gofmt -l .)"
go vet ./...
go test -race ./...
go build -o bin/mealmate-server ./cmd/server
```

CI 在 Linux 上执行以上检查。当前仅使用标准库，没有第三方依赖和 go.sum；首次接入 Agent 或 SQLite 驱动时再加入实际使用的依赖并提交 go.sum。

## 目录与协作

- `cmd/server/`：配置、信号处理与启动装配。
- `internal/platform/httpserver/`：HTTP 路由与健康检查测试。
- `specs/`：后端需求、模型、任务与测试设计。

Rihan 负责用户业务，Jingxu 负责菜单与 Agent。尚未实现身份、资料、会话、菜单、反馈或数据库迁移。

开发依据：[共享 Spec](../docs/specs/开发-spec.md)、[开发分工](../docs/开发分工.md)、[后端 Specs](specs/README.md)。
