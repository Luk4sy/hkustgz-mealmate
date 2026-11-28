# MealMate Agent V2 · 现状审计

2026-11-28，Phase 0 审计及 0.1 复核。**产品行为用 A 联调样本校准，服务基础设施以 `371e979` 的完整 Git 树核对。** 当前工作目录只有裁剪后的 Go 后端，直接运行其入口无法复现 A 或 B。本文中的路径和符号均对应标出的提交。设计入口见[目标架构](target-architecture.md)，模块取舍见[代码处置](code-disposition.md)。

## 审计对象和证据

| 对象 | 已核对的版本 | 用途与限制 |
| --- | --- | --- |
| GitHub 分支 | `git ls-remote --heads origin` 实查 `dev/jingxu@371e979`、`feat/react-web@56461c8`、`refactor/mealmate-agent-v2-audit@000fb5f`、`main@4bd52d1`、`dev/rihan@d7fcfec` | 已与本地对象对照。main 和数据分工提交用于核对目录和责任，产品链路来自前述三个专题分支。 |
| A 源码及体验 | `5d05450` 是冻结源码，`371e979` 的 `deepseek` 模式是实际 A 联调版本，React 为 `56461c8` | 既有记录用二进制 revision、干净构建标记和启动配置确认版本。此次静态审计沿用其真实样本。见 [A 基准及原始证据索引](https://github.com/Luk4sy/hkustgz-mealmate/blob/000fb5f/docs/architecture/a-baseline.md)。 |
| B 与中间实验 | `371e979` 含 `NewPhase1BDialogue`，另有较早的 `NewPhase1Dialogue`。本机 `dev/jingxu` 的额外未提交改动在 `main.go` 接上 `phase1b` 模式及真实供应商 | 远端提交仅接受空值/demo、menu、deepseek。空值进入固定演示。B 可在测试 Handler 中注入。把本机真实接线与 GitHub 入口分别记录。 |
| Stage 1 | `000fb5f` 的直接父提交为 `5d05450`。另读审计工作树 `docs/architecture/stage-1-independent-review.md`、`stage-1-independent-re-review.md`、`stage-1-remediation-report.md` | [三份报告的来源、校验值与逐项判定](stage-1-evidence-review.md)。最近一次独立结论 FAIL，H2/M1 可关闭；H1/H3 补修已通过开发回归，等待独立复审。冻结实现与报告供比对。 |
| Phase 0 首次审计工作树 | detached HEAD `371e979`，开工时 22 个已修改、92 个已删除的已跟踪路径，暂存区为空 | 本地裁剪移除了 Agent 及 Web 等文件，聊天仅余历史和请求定位 GET。五份文档写在本工作树。架构基线通过 Git 对象读取，现存差异保留。 |

## 从页面到 SQLite 再回页面

```mermaid
flowchart TD
  UI["React 56461c8 · submitChatMessage"] --> HTTP["Bearer 认证 · sendMessage"]
  HTTP --> Accept["AcceptWithCard · 归属、幂等、pending、两条消息"]
  Accept -->|首次受理| Worker["turnExecutor.execute · 后台限时轮次"]
  Accept -->|同编号重放| JSON["数据库状态 JSON"]
  Worker --> A["A · modelTurn.attempt 与 SDK 工具"]
  Worker -->|注入 B 时| B["B · phaseBTurn.prepare 与 SDK 工具"]
  A --> DB["菜单、资料、反馈、历史"]
  B --> DB
  A --> CA["CompleteWithMealSearch"]
  B --> CB["finalize_turn → VerifyAndComplete"]
  CA --> End["持久化终态"]
  CB --> End
  End --> SSE["result 或 error，再 done"]
  End --> Read["历史、请求定位、同编号重放"]
```

1. React 用 `fetch` POST `/api/v1/conversations/{id}/messages`，带 `client_message_id`、原文和可选 `card_ref`。`NewHandlerWithRunner` 共用菜单、登录、会话及反馈路由。`accounts.sendMessage → turnExecutor.submitCard → conversation.AcceptWithCard` 校验会话所有者和引用，按会话及客户端编号查重，再一次提交 pending、用户消息、助手占位及引用。同号异文或异引用返回 409，另一个新号遇到 pending 返回 busy。[HTTP 入口](https://github.com/Luk4sy/hkustgz-mealmate/blob/371e979/hkustgz-mealmate-server/internal/platform/httpserver/messages.go) · [受理事务](https://github.com/Luk4sy/hkustgz-mealmate/blob/371e979/hkustgz-mealmate-server/internal/conversation/messages.go)
2. 首次受理触发后台 worker，SSE 先发 accepted。同号重放直接读 JSON。HTTP 请求上下文控制订阅，服务上下文派生执行 deadline。退出服务会广播取消并等待已登记 worker。`InterruptPending` 在单实例启动时收尾遗留请求。`execute` 注入当餐状态变更和共享预算，调用领域 Runner。[后台轮次、提交及读回](https://github.com/Luk4sy/hkustgz-mealmate/blob/371e979/hkustgz-mealmate-server/internal/platform/httpserver/turn_executor.go)
3. Handler 转发公开进度和正文预览，终态从库读取。A 可能在提交前发部分正文；`371e979` 的 `previewSent` 只是标志，一旦发过预览就跳过整段已提交正文的补发。B 成功路径在最终化事务生成完整结果。终态为 completed 时发 result，为 failed 时发 error，然后发 done。网络中断可用原号定位。
4. React 从 Content-Type 选择 SSE 或 JSON。`services/chat.ts` 收集 `progress/text_delta` 的 `{text}`，`features/recovery.ts` 处理缺终态或断流。历史用户消息无引用时省略 `card_ref`；显式 `null` 会被本版前端视为未知引用。主动重试已失败消息用新编号和同一用户消息的原文、原引用；恢复原请求用原编号。卡片位置以原助手展示顺序为准，未知价格与零元分别显示。[流解析](https://github.com/Luk4sy/hkustgz-mealmate/blob/56461c8/hkustgz-mealmate-web/src/services/chat.ts) · [解析契约](https://github.com/Luk4sy/hkustgz-mealmate/blob/56461c8/hkustgz-mealmate-web/src/services/contracts.ts) · [重试入口](https://github.com/Luk4sy/hkustgz-mealmate/blob/56461c8/hkustgz-mealmate-web/src/pages/ChatPage.tsx)

## A 和 B 各自怎样决定下一步

| 环节 | A，`deepseek` | B，`NewPhase1BDialogue` |
| --- | --- | --- |
| 上下文 | `NewDeepSeekDialogue → NewModelMenu → NewDialogue → loadDialogContext` 取本人资料、近期六轮、已存当餐、待确认条件和最近推荐。`prepareResume/legacyIntent` 还会从原话推断日期、任务或续接。 | `phaseBTurn.prepare → instruction` 取校园时间、近期六轮、普通偏好、当前 B 条件、已展示快照和点击引用。当前用户消息另传给 Run。 |
| 工具可见性 | `modelTurn.run → attempt → runDialogLoop` 创建 LLMAgent 和 SDK Runner。search_menu 与 lookup_fact 常驻，`chooseCommand` 匹配时才提供 choose_card。事实工具可直接产生最终答案，部分回执会再给模型。 | 单 Runner、单 Run，注册 search_menu、lookup_fact、choose_card、finalize_turn。SDK 串行调工具、把回执交回模型。`phaseBModel.nativeTool` 要求一次一个原生调用和空正文。 |
| 谁决策 | 模型选择工具；`legacy.guarded` 可在工具回调中改走 Go 路径。`bindSearch/verifiedSpeech` 再理解文字，`run` 外层可重选，`attempt` 也可重新要求 search。硬约束可靠性与能识别哪些中文句式纠缠。 | `bindSearch` 绑定补丁、原话来源、作用域和版本；`readMenu/readFact` 读 SQLite；`validProposal` 及 `finalize` 校验证据。字段组合、精确引用、句式模板和终态动作也交给模型填，即便模型理解需求仍可能在参数层被拒绝。口头选择的持久化有单独的发布门。 |
| 终态 | 可返回自然答复或由 Go 生成的事实。worker 通常在 Runner 返回后调用 `CompleteWithMealSearch`。供应商流式帧由适配器聚合，公开 SSE 有自己的发布顺序。 | `finalize → verifyFinal → renderFinal` 经受理方提供的 `FinalizeTurn` 进入 `VerifyAndComplete`。候选变化可返回纠正回执并在原 Run 重选。成功时读取已提交结果，跳过二次提交。 |
| 可诊断的限制 | 真实记录中，明确的 15 元午餐能出卡；“我想吃沙县”曾一次失败、一次要求菜名。A 搜索参数缺少餐厅字段。记录不能还原每次失败的完整供应商决策。 | 可以从源码证明协议有多道拒绝条件；某次用户体验究竟源于工具选择、参数、执行还是发布，需要同轮 trace。源码与受控测试不能给出真实理解率。 |

源码入口：[A 对话](https://github.com/Luk4sy/hkustgz-mealmate/blob/371e979/hkustgz-mealmate-server/internal/agent/dialog.go)、[SDK 装配](https://github.com/Luk4sy/hkustgz-mealmate/blob/371e979/hkustgz-mealmate-server/internal/agent/model.go)、[B 原生调用约束](https://github.com/Luk4sy/hkustgz-mealmate/blob/371e979/hkustgz-mealmate-server/internal/agent/phase1b.go)、[B 最终化](https://github.com/Luk4sy/hkustgz-mealmate/blob/371e979/hkustgz-mealmate-server/internal/agent/phase1b_finalize.go)。

## Phase 0.1 复核的两处执行边界

复核从文档分支 `codex/agent-v2-phase-0@08e26ae` 开始。A/B 实现按完整的 `371e979` Git 对象读取。B 的 BeforeTool 先占工具额度再验参，SDK 禁用并行和 JSON 修复；提交成功的 finalize_turn 在 AfterTool 请求结束 invocation。B 的非空 call ID 检查与 Stage 1 单个价格执行器的去重，都不足以证明 V2 全部工具已实现幂等。[B 的 SDK 装配](https://github.com/Luk4sy/hkustgz-mealmate/blob/371e979/hkustgz-mealmate-server/internal/agent/phase1b.go#L104) · [Stage 1 执行器](https://github.com/Luk4sy/hkustgz-mealmate/blob/000fb5f/hkustgz-mealmate-server/internal/agent/card_price_executor.go)

在这个版本上，HTTP 和 worker 分别持有订阅与执行上下文。worker 的执行上下文与 HTTP 连接分离，COMMIT 回执不确定会按原轮次读回。V2 应复用后台生命周期与事务读回，并在 V2 订阅中将所有正文延后至确认持久化。原接口的事件形状及 A 的行为继续作为兼容基准。[消息订阅与历史重放](https://github.com/Luk4sy/hkustgz-mealmate/blob/371e979/hkustgz-mealmate-server/internal/platform/httpserver/messages.go#L92) · [worker](https://github.com/Luk4sy/hkustgz-mealmate/blob/371e979/hkustgz-mealmate-server/internal/platform/httpserver/turn_executor.go#L98) · [V2 发布协议](target-architecture.md)

## 两个 A 提交之间值得带走什么

`5d05450 → a20155b → 3f7ca0e → 371e979`。两端树差异为 29 个文件，其中 17 个生产 Go 文件、8 个 B 路由测试文件、4 份文档。A 的 main、dialog、model、provider、消息传输、Go 依赖及迁移在两端一致。共用模块有实质变化。

| 增量 | 对 V2 的意义 |
| --- | --- |
| `a20155b` 的受控 B 与 `3f7ca0e` 的新餐重置、失效实体保护 | 新餐默认条件、停用菜及规格应写入合约测试。B 模型协议留档。 |
| `LatestDisplayedMenuSource` 返回源助手消息 ID 和展示快照，`ReadMealSearch` 可接受事务 reader | 源卡能按用户、会话、源消息重新读取。`MealSearch.Phase1B` 是可选旧版载荷，须保留历史读取兼容。 |
| `ReadActiveRestaurant`、`ReadRestaurantMenu`、`HoursForDate` 内部带餐厅 ID，`ReadDetail/LookupDish` 可在调用方事务执行 | 在同一快照内校验原店、原菜与规格。公开详情允许读下架商品，现价执行器需另查有效性。 |
| `VerifyAndComplete`、`TurnCommitError`、worker 完成屏障、`TurnBudget.reserveReselection` | 最终写成功与否以原 request_id 读回，重复收尾受 pending 条件约束，预算在重选前检查。A 联调使用该版本的共享设施，但 A 的常规完成路径没有调用 B 的最终核验回调。 |

[两端完整差异](https://github.com/Luk4sy/hkustgz-mealmate/compare/5d05450...371e979) · [菜单查询](https://github.com/Luk4sy/hkustgz-mealmate/blob/371e979/hkustgz-mealmate-server/internal/menu/search.go) · [事务实现](https://github.com/Luk4sy/hkustgz-mealmate/blob/371e979/hkustgz-mealmate-server/internal/conversation/finish.go)

## 仓库其余边界

`internal/user` 负责认证、登录凭据及资料，`feedback` 负责喜欢、不喜欢及可撤销选择。`internal/menu` 处理真实规格价、开放时间和菜单来源。`conversation` 保存消息、轮次、引用与当餐，`platform/store.Open` 检查既有 SQLite、外键和所需表。`pipeline/import_menu.py` 离线按稳定 ID 导入，保留证据与未知值。它不在在线模型循环内。`001–010` 迁移、共享 `5/6` 契约以及这些领域模块是复用边界。[迁移目录](https://github.com/Luk4sy/hkustgz-mealmate/tree/371e979/hkustgz-mealmate-server/migrations) · [共享规范](https://github.com/Luk4sy/hkustgz-mealmate/blob/371e979/docs/specs/开发-spec.md) · [离线管道](https://github.com/Luk4sy/hkustgz-mealmate/tree/371e979/pipeline)

后端测试分为菜单/工具单测、正式 HTTP 配合可控模型、SQLite 故障注入与回环 SSE。Web 分支另有协议解析、历史恢复及主动重试测试。`371e979` 的 Web 目录和 CI 作业仍是小程序脚手架，React 验收要用 `56461c8`。本次审计核对源码与既有测试断言，未重跑真实 DeepSeek 或浏览器。后续验证入口见[迁移计划](migration-plan.md)。
