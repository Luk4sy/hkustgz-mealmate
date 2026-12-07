# MealMate 后端 Specs

本目录采用参考项目的模块说明、需求验收、数据模型、任务拆解、测试设计结构，内容适配 Go + tRPC-Agent-Go + SQLite。

2026-11-24。基线 76da087 已实现菜单推荐、会话恢复、校园菜单问答与部分追问。新一轮需求以[共享 spec §1.1](../../docs/specs/开发-spec.md)为准，阶段 A–C 的开发入口见[任务拆解](design/tasks.md)。

## 阅读顺序

1. [需求与验收](design/spec.md)
2. [数据模型](design/data-model.md)
3. [任务拆解](design/tasks.md)
4. [测试设计](design/测试设计.md)
5. [S-T06 规则优先的菜单查询设计](../../docs/superpowers/specs/2026-11-22-meal-intent-design.md)
6. [S-T06 同一次找餐里的“换一批”](../../docs/superpowers/specs/2026-11-23-next-batch-design.md)
7. [阶段 A1/A2 多轮用餐 Agent 对话与工具](../../docs/superpowers/specs/2026-11-24-multiturn-meal-agent-design.md)

[共享开发 Spec](../../docs/specs/开发-spec.md)维护 API 路径、事件及卡片契约；[开发分工](../../docs/开发分工.md)维护人员责任。接口变化先更新共享文档，再同步两端。

## Agent Foundation Phase 1 文档清单与权威性

Phase 1 的 V1 范围复审从[后端需求与设计](design/spec.md#deepseek-决策循环phase-1-v1-范围复审)开始，沿用当前文档层级及任务编号。项目没有独立 ADR 编号体系，本次架构决定用 AD-01 至 AD-05 记录在后端需求内。正式接口由共享 Spec 定义，两端说明引用共享契约。需求、验收及实施任务分别用 AF-R、AF-AT、S-T 编号关联。Phase 1 审批通过后才进入实现。

| 文档 | 用途与优先级 |
| --- | --- |
| [共享开发 Spec](../../docs/specs/开发-spec.md) | 跨端产品行为、HTTP 路径、数据字段、事件、卡片和恢复的权威入口。 |
| [后端 Spec 索引](README.md)、[需求与验收](design/spec.md)、[数据模型](design/data-model.md)、[任务拆解](design/tasks.md)、[测试设计](design/测试设计.md) | 分别定义后端入口、需求与架构决定、持久化、任务依赖和验收场景。内部工具契约在后端需求内定义。 |
| [Web Spec 索引](../../hkustgz-mealmate-web/specs/README.md)、[需求与验收](../../hkustgz-mealmate-web/specs/design/spec.md)、[数据与状态](../../hkustgz-mealmate-web/specs/design/data-model.md)、[任务拆解](../../hkustgz-mealmate-web/specs/design/tasks.md)、[测试设计](../../hkustgz-mealmate-web/specs/design/测试设计.md) | Web 调用方与交互规则。接口字段以上游共享 Spec 为准。 |
| [菜单查询设计](../../docs/superpowers/specs/2026-11-02-menu-query-design.md)、[菜单存储设计](../../docs/superpowers/specs/2026-11-20-menu-storage-design.md) | 公开查询、菜单事实、导入和字段证据。沿用现有菜单模型及公开查询验收。 |
| [规则优先设计](../../docs/superpowers/specs/2026-11-22-meal-intent-design.md)、[换批设计](../../docs/superpowers/specs/2026-11-23-next-batch-design.md) | 原 S-T06 的专项设计与回归依据。规则优先的 DeepSeek 分流和工具短路在 Phase 1 实施时由 AF-R01、AF-R02 取代。换批继承、累计去重与提交规则继续使用。 |
| [多轮设计](../../docs/superpowers/specs/2026-11-24-multiturn-meal-agent-design.md)、[校园用餐 Agent 设计](../../docs/superpowers/specs/2026-11-24-campus-dining-agent-design.md) | 多轮、餐厅查询及卡片的设计依据。当前范围由共享 V1 Spec 和后端需求定义，旧配餐仅作为兼容背景。 |
| [专项实施与记录](../../docs/superpowers/plans)、代码审计 `MEALMATE_BACKEND_ARCHITECTURE_AUDIT.md` | 前者记录实施步骤与验证，后者记录审计时的代码事实及建议。两者用于追溯，不单独规定公开契约。 |
| [仓库开发规则](../../AGENTS.md)、[AI 协作规范](../../docs/AI协作规范.md)、[开发分工](../../docs/开发分工.md) | 定义变更、跨端同步、验收、Git 交付流程与负责范围。 |

### 多轮设计文件的版本管理

本轮审查时，[多轮用餐 Agent 对话与工具设计](../../docs/superpowers/specs/2026-11-24-multiturn-meal-agent-design.md) 尚未被 Git 跟踪。它记录当前会话、条件继承、授权工具和卡片快照的专项设计，作为共享 Spec 与后端 Spec 的参考。共享 Spec 定义正式接口，后端需求文档定义 Phase 1 内部协议。由于两个正式入口都直接链接这份设计，建议随文档 PR 将其纳入 Git，确保新检出的工作区也能打开这些链接。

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
