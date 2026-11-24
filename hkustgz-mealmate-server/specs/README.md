# MealMate 后端 Specs

本目录采用参考项目的模块说明、需求验收、数据模型、任务拆解、测试设计结构，内容适配 Go + tRPC-Agent-Go + SQLite。

2026-11-23。基线 de38bc9 已实现菜单推荐、会话恢复与部分追问。新一轮需求以[共享 spec §1.1](../../docs/specs/开发-spec.md)为准，阶段 A–C 的开发入口见[任务拆解](design/tasks.md)。

## 阅读顺序

1. [需求与验收](design/spec.md)
2. [数据模型](design/data-model.md)
3. [任务拆解](design/tasks.md)
4. [测试设计](design/测试设计.md)
5. [S-T06 规则优先的菜单查询设计](../../docs/superpowers/specs/2026-11-22-meal-intent-design.md)
6. [S-T06 同一次找餐里的“换一批”](../../docs/superpowers/specs/2026-11-23-next-batch-design.md)

[共享开发 Spec](../../docs/specs/开发-spec.md)维护 API 路径、事件及卡片契约；[开发分工](../../docs/开发分工.md)维护人员责任。接口变化先更新共享文档，再同步两端。

## 模块与分层

| 规划路径（相对后端工程） | 职责 |
| --- | --- |
| `internal/user/` | 身份、自然语言资料 |
| `internal/conversation/` | 会话、消息、轮次状态、幂等与历史 |
| `internal/feedback/` | 菜品反馈与选择记录 |
| `internal/menu/` | 菜单查询、规格、硬条件核对 |
| `internal/agent/` | tRPC-Agent-Go 编排、工具、MCP、Skills |
| `internal/platform/` | 数据库连接、配置、时钟等共用能力 |
| `cmd/server/` | 组合根，装配服务与依赖 |

按需要在业务模块内使用 `domain/`、`service/`、`handler/`、`adapters/`。domain 表达规则，service 编排用例，handler 校验和转换 HTTP DTO，adapters 实现 SQLite 或外部调用；不为凑层次建立空模块。框架类型限制在 Agent 适配边界，菜单领域能力保持纯 Go。

一个后端进程、一个 SQLite 文件。领域模型、持久化记录与 API DTO 分开；业务事实可包含时间，数据库维护字段不强行复制到领域模型。
