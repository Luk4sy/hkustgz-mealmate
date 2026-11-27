# 后端任务拆解

状态：设计级工作分解。S-T02 的 Go/HTTP 骨架和 CI 已建立，SQLite 启动连接及八份迁移已实现，菜单详情、搜索和 S-T03 的测试账号登录、资料读写已接入 HTTP。S-T05 已接入空会话创建和本人列表分页，固定回复的消息收发、历史分页和幂等读回已实现；已拆分受理、事务外执行和终态提交，单实例重启收尾遗留轮次。默认演示模式返回固定回复。S-T06 首个单轮场景已提供真实菜单基线和 DeepSeek 工具选菜模式；已支持按会话快照回答“第二个在哪？”和同一次找餐累计去重的“换一批”。对于今天一餐的口语请求，现有 Agent 可带时段、饭面类别、预算和排除项调用 search_menu。真实菜单上的模型质量验收、修改用餐条件的追问与开放式意图待完成。不是可直接执行的实施计划；先冻结 [spec](spec.md) 和 [数据模型](data-model.md)，再用 Superpowers writing-plans 写具体签名、步骤和命令。

路径相对后端工程；每个开发任务先写能暴露业务问题的测试，再实现并提交。fake 与真实外部服务的验证分开记录。

| 编号 | 工作与规划位置 | 负责人 | 依赖 | 完成判定 |
| --- | --- | --- | --- | --- |
| S-T01 | 冻结共享契约、登录、恢复与数据删除决策 | 两人 | 无 | 阻塞项有结论，前后端示例一致 |
| S-T02 | Go 工程、配置、SQLite、迁移与装配：cmd/server、internal/platform | 两人 | S-T01 | 本地启动和迁移可验证，配置缺失有明确错误 |
| S-T03 | 身份与资料：internal/user | Rihan | S-T02 | S01，测试覆盖跨用户访问 |
| S-T04 | 菜单查询与核对：internal/menu | Jingxu | S-T02、数据样本 | S02–S04，规格与价格映射正确 |
| S-T05 | 会话、轮次、幂等、历史：internal/conversation | Rihan | S-T03 | S05–S08、S11 的存储和并发部分 |
| S-T06 | Agent 编排、工具封装：internal/agent | Jingxu | S-T04、S-T05 | S02–S08，先 fake 再授权验证模型 |
| S-T07 | 反馈与选择：internal/feedback | Rihan | S-T03、S-T04 | S09，重复提交与撤销一致 |
| S-T08 | HTTP 与流式事件装配 | 两人 | S-T05–S-T07 | 事件和历史一致，断线不重复执行 |
| S-T09 | MCP 与 Skills 适配 | Jingxu | S-T06、适配器决策 | S10，失败保留合格部分或解释不足 |
| S-T10 | 两端联调与系统评测 | 两人 | S-T08、S-T09、数据版本 | 全部验收有证据；固定流程对照及成本记录 |

S-T04 与用户业务可基于约定数据并行；S-T08 不另建 Agent HTTP 服务。KFC 后续单独形成任务，不能把历史快照当作已接通实时接口。

## 下一阶段开发顺序

| 阶段 | 交付与复用 | 进入下一阶段的依据 |
| --- | --- | --- |
| A · 自然对话与查库 | 扩展 S-T06。复用聊天路由、会话存储和菜单服务，明确直接回答、读取当时卡片、查询当前数据库、需要澄清的场景。Go 负责按账号取上下文和按真实数据组装结果。 | S20–S22 通过。用正式聊天路由走“你好 → 午饭 15 元以内吃面 → 第一和第二差多少钱 → 还是面，改成 10 元”，核对差价与预算；原有“换一批”、断线和重放场景继续通过。 |
| B · 资料自动更新 | 扩展 S-T03 与 S-T06。先确定增量写入、用餐时间的表示和旧表单兼容行为，再接入资料读取、更正与撤销。 | S23 通过，在临时库验证跨会话、并发编辑、撤销、重试与事务失败。 |
| C · 用餐回顾 | 扩展实际餐食记录与只读聚合工具；以用户陈述入账，沿用认证和轮次恢复机制。 | S24 通过，按已知记录手工计算预期后，核对餐数、菜品、日期与时间覆盖。 |

A 是最近的开发目标。当前 React 重构仍可按 de38bc9 的既有接口联调；B、C 涉及资料页或结果结构的调整，在实施前更新共享契约并同步前端。

## 修正的任务覆盖

S-T05 实现定位、查重优先级和历史错误；S-T07 实现反馈及选择幂等；S-T08 验证 SSE/JSON 响应和错误映射；S-T10 验证 S12–S16。

S-T07 与 S-T08 验证反馈响应丢失后的读回、选择恢复重放和删除幂等；S-T10 联调覆盖 S17–S19。

## Agent Foundation Phase 1 任务拆解（V1 范围复审）

本节保留早期任务与证据。Phase 1B 实施与发布以 Scope Revision 3 的任务表为准。

下列原 Phase 1 表保留任务编号与既有验收关系。Phase 1B 新的 S-T12、S-T14、S-T16 执行范围见下方冻结稿拆解。具体步骤见 [Implementation Plan](../../../docs/superpowers/plans/2026-11-26-agent-foundation-phase-1.md)。

| 任务 | 依赖 | 工作范围与拟涉及文件 | 完成依据 |
| --- | --- | --- | --- |
| S-T11 | 已完成原阶段 | 已建立 Go 表驱动契约、可控模型夹具及 SDK 触发验证。V1 协议用例的同步清单纳入 S-T12 的首个红绿步骤。 | AF-AT01–AF-AT10、AF-AT24–AF-AT28 的夹具与断言。 |
| S-T17 | S-T11、V1 范围复审 | `internal/platform/httpserver/turn_executor.go`、`internal/agent/model.go`、`dialog.go` 与相关测试。共享轮次预算与通用 context 贯穿模型、工具、复核及写入。 | AF-AT18、AF-AT21、AF-AT23。AF-AT30 在本任务只验旧工具响应、短路、写入及共享计数。COMMIT 结果不确定时按原轮次读回。 |
| S-T12 | S-T17 | `internal/agent/menu_protocol.go` 及协议测试先同步 V1 契约。再迁 `dialog_context.go`、`menu_args.go`、`model.go`、`dialog.go`、`menu_turn.go` 的单人 `search_menu` 查询与提议。 | AF-AT01–AF-AT10、AF-AT22、AF-AT24–AF-AT28。AF-AT30 在新协议接入后验证单人菜单与旧工具的路由分流。 |
| S-T15 | S-T12 | 后端 `internal/conversation/messages.go`、`card_reference.go` 与消息路由提供历史原引用。Web 历史解析与重试透传已认证会话中的原引用。 | AF-AT15–AF-AT17。旧卡刷新重试、同编号读回及跨账号保护通过。 |
| S-T14 | S-T15、S-T12、S-T17 | `internal/agent/menu_turn.go`、`dialog.go`、`recommend.go`、`dialog_reply.go` 与 `internal/menu/search.go`。复核单人候选、备选及空集的一致快照，绑定正文与卡片。 | AF-AT02、AF-AT07、AF-AT11–AF-AT13、AF-AT20、AF-AT26–AF-AT29。核对价格、忌口、来源与发布时点。 |
| S-T16 | S-T14 | 用正式 HTTP/SSE、React、可控模型和真实 DeepSeek 验收单人链路及现有通用能力。 | AF-AT01–AF-AT13、AF-AT15–AF-AT18、AF-AT20–AF-AT30 及相关回归。AF-AT30 在本任务完成系统验收。 |

```mermaid
flowchart LR
    T11["S-T11 已完成"] --> R["V1 范围 Spec 复审"]
    R --> T17["S-T17 通用取消与整轮预算"]
    T17 --> T12["S-T12 单人菜单工具与提议"]
    T12 --> T15["S-T15 历史卡片重试"]
    T15 --> T14["S-T14 一致快照与发布"]
    T14 --> T16["S-T16 V1 系统验收"]
```

### 需求追踪矩阵

| 需求 | 架构决定 | 验收 | 实施任务 |
| --- | --- | --- | --- |
| AF-R01 | AD-01、AD-02、AD-05 | AF-AT01–AF-AT05、AF-AT09–AF-AT10、AF-AT13、AF-AT22、AF-AT26、AF-AT30 | S-T11、S-T12、S-T16 |
| AF-R02 | AD-01、AD-02、AD-04 | AF-AT05–AF-AT10、AF-AT18、AF-AT23–AF-AT28、AF-AT30 | S-T11、S-T12、S-T16、S-T17 |
| AF-R03 | AD-02、AD-03、AD-05 | AF-AT02、AF-AT07、AF-AT11–AF-AT13、AF-AT20、AF-AT23、AF-AT26–AF-AT29 | S-T14、S-T16、S-T17 |
| AF-R04 | AD-03、AD-04、AD-05 | AF-AT15–AF-AT17、AF-AT21 | S-T15、S-T16、S-T17 |
| AF-R05 | AD-01、AD-05 | AF-AT21、AF-AT23 | S-T16、S-T17 |
| AF-R06 | AD-01、AD-02、AD-03、AD-04、AD-05 | AF-AT01、AF-AT06、AF-AT11、AF-AT13、AF-AT15–AF-AT18、AF-AT22–AF-AT25、AF-AT27–AF-AT30 | S-T11、S-T12、S-T14、S-T15、S-T16、S-T17 |

### Phase 1B 任务拆解（Scope Revision 3）

Phase 1B 以 S-T17 轮次生命周期、S-T15 公开引用恢复及旧 S-T12 的受控协议为基线。先审阅[Design Closure 报告](../../../docs/superpowers/specs/MealMate_Phase_1B_Design_Closure_Review.md)，完成 Scope Revision 3 审批及任务授权后才实施。旧版 A 继续作为正式入口。

| 任务 | 依赖 | 交付边界 | 完成依据 |
| --- | --- | --- | --- |
| S-T12 Phase 1B 补充 | 架构批准、S-T17、原 S-T12 受控基线 | B 单独编排，模型解析语义，Go 执行结构化 search_menu 和兼容事实/选择适配器。实现精确引文及重复消歧、当餐普通操作直达、跨会话导入确认、普通偏好和资料版本校验、默认 3 道及换批目标、工具回执和单 Run 预算。专用长期偏好写入仍待审批。 | AF-AT31–AF-AT34、AF-AT36、AF-AT38、AF-AT42–AF-AT45、AF-AT47/48 的工具和协议部分。 |
| S-T14 Phase 1B 接线 | 授权后的 S-T12 补充、S-T15、S-T17 | 终态工具内用同一 SQLite 写事务核验和提交，恢复回执返回原 SDK 循环。复核普通当餐条件与适用的普通偏好，Go 以 Phrase ID 和封闭语法渲染礼貌短句，独立核验并渲染事实和模板，按原轮次读回 COMMIT 不确定结果。保留 A 既有发布。 | AF-AT34/35、AF-AT37–AF-AT39、AF-AT41、AF-AT43、AF-AT46/48。 |
| S-T16 Phase 1B 验收 | S-T14、确认交互与非事实正文检查落地、结构化事实与选择适配通过 | 验证 Go、React 与 A/B 兼容。真实 DeepSeek 单列至少 200 个独立场景及至少 95% 的总体通过率，逐类报告通过率，高风险重复，四类红线零违规。验收后才切换新轮次。 | AF-AT31–AF-AT48，表达组和高风险复跑单独报告，保留原验收证据。 |

```mermaid
flowchart LR
    T11["S-T11 契约与 SDK 夹具"] --> T17["S-T17 共享预算和取消"]
    T12old["S-T12 原受控验收"] --> T12b["S-T12 Phase 1B 补充"]
    APPROVAL["Scope Revision 3 审批与任务授权"] --> T12b
    T17 --> T12b
    T12b --> T14["S-T14 同循环核验与提交"]
    T15["S-T15 历史引用恢复"] --> T14
    T14 --> T16["S-T16 A/B 系统验收"]
    DECISIONS["跨会话导入确认与 Phrase ID 验收"] --> T16
    DATASET["冻结按类评测集、表达组及高风险清单"] --> T16
```

| 需求 | 架构决定 | 验收 | 实施任务 |
| --- | --- | --- | --- |
| AF-R07 | AD-06、AD-08、AD-10 | AF-AT31、AF-AT32、AF-AT35、AF-AT36、AF-AT40、AF-AT42、AF-AT44、AF-AT46–AF-AT48 | S-T12、S-T14、S-T16 |
| AF-R08 | AD-06、AD-07 | AF-AT31–AF-AT34、AF-AT40、AF-AT43–AF-AT45、AF-AT47、AF-AT48 | S-T12、S-T14、S-T16 |
| AF-R09 | AD-08 | AF-AT36–AF-AT39 | S-T12、S-T14、S-T16 |
| AF-R10 | AD-07、AD-09、AD-10 | AF-AT34、AF-AT35、AF-AT37、AF-AT39–AF-AT41、AF-AT43、AF-AT46、AF-AT48 | S-T14、S-T16 |
| AF-R11 | AD-08、AD-10 | AF-AT38、AF-AT40、AF-AT42、AF-AT43、AF-AT45、AF-AT48 | S-T12、S-T16 |

| Revision 3 决策 | 验收与实施 |
| --- | --- |
| AF-B-D01 当餐与长期作用域 | AF-AT32–AF-AT34、AF-AT44、AF-AT45 · S-T12，S-T16 回归 |
| AF-B-D02 普通偏好来源与版本 | AF-AT43、AF-AT45 · S-T12 校验归属与版本，S-T14 复核，S-T16 回归 |
| AF-B-D03 Phrase ID | AF-AT35、AF-AT46 · S-T14 发布，S-T16 回归 |
| AF-B-D04 真实评测 | AF-AT40 · S-T16 分类报告与发布门 |
| AF-B-D05 引文消歧 | AF-AT31、AF-AT47 · S-T12 协议，S-T16 回归 |
| AF-B-D06 推荐数量 | AF-AT48 · S-T12 目标与状态，S-T14 发布校验，S-T16 回归 |

AF-AT31–AF-AT48 原编号及任务顺序保留。AF-AT09、AF-AT13 的过敏专项从 B 发布门退出，编号留作旧基线追溯。S-T12 和 S-T14 的过敏相关处理以及 S-T16 对应的配额和专项依赖由本次范围修订撤除，通用权限、事实核验与发布依赖沿用。

详见 [Phase 1B 后端 Spec](spec.md#phase-1b-架构冻结送审)、[测试设计](测试设计.md#phase-1b-验收设计)及[实施计划](../../../docs/superpowers/plans/2026-11-26-agent-foundation-phase-1.md#phase-1b-实施计划-送审)。

### V1 范围变更记录

| 旧编号或字段 | 处理 |
| --- | --- |
| S-T13、TBD-01、AF-AT14、AF-AT19 | 随多人配餐移出 V1 而退役。编号保留空位，未来如立项按 V2 独立设计。 |
| AF-R05、AF-AT21、AF-AT23 | 继续验收通用取消与共享预算。AF-AT21 用可控 worker 或工具阻塞。 |
| AF-R01–AF-R03、AD-02 | 保留先查菜单再从真实规格选择，发布前核验单人主卡、备选与空集。 |
| AF-AT24–AF-AT28 | 仅覆盖 V1 的 ToolResult 与 Agent Proposal，继续验证非法形态、引用归属和公开正文。 |
| `recommend_plan`、`plan_id`、ToolResult `data.plans` | 从 V1 内部协议移除，S-T12 开始时按测试设计同步已有 S-T11 实现。 |
| AF-R04、AF-R06 与已存历史 | 继续保留 HTTP/SSE、同编号重放、引用重试、持久化与账号隔离。 |

### 第一轮 Spec 变更记录

| 文件 | Phase 1 改动与原因 |
| --- | --- |
| [共享 Spec](../../../docs/specs/开发-spec.md) | AF-R01、AF-R03、AF-R04、AF-R06。说明代选目标、正常推荐与备选分组，补齐历史 `card_ref` 和两种重试口径，沿用 HTTP/SSE。 |
| [后端 Spec 索引](../README.md) | 记录现行文档用途、权威性和历史设计与本次送审的关系。 |
| [后端需求与验收](spec.md) | 新增 AF-R01–AF-R06、AD-01–AD-05。既有 S04 明确只适用于三道目标，S13、S15、S20 补齐引用恢复和自然代选行为。 |
| [后端测试设计](测试设计.md) | 建立首批验收场景，保留安全、数据、错误、幂等及隔离回归。 |
| [后端任务拆解](tasks.md) | 建立 Phase 1 依赖、验收和需求追踪矩阵。 |
| [规则优先设计](../../../docs/superpowers/specs/2026-11-22-meal-intent-design.md) | AF-R01、AF-R02。将 Go 预分流、整句匹配作为 DeepSeek 业务前提、Go 通过工具业务状态直接结束等规则标为历史实现。让模型基于工具反馈继续决策，保留旧离线行为与安全回归。 |
| [多轮用餐设计](../../../docs/superpowers/specs/2026-11-24-multiturn-meal-agent-design.md) | AF-R01。更正推荐前资料必须完整的旧要求，与校园用餐设计允许无资料开始一致。 |
| [Web 需求与验收](../../../hkustgz-mealmate-web/specs/design/spec.md) | AF-R04。补齐历史失败重试的原引用，交叉引用共享契约和 AF-AT15。 |

区域外编号处理见 V1 变更记录，其余编号保持稳定。已延期的旧卡标价口语歧义仍按审计记录跟踪，AF-R04 解决的是失败后原引用丢失。
