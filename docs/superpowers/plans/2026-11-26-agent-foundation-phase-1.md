# MealMate Agent Foundation Phase 1 Implementation Plan

> [Phase 1B Scope Revision 3](#phase-1b-design-closure)是 B 的当前送审范围。前段保留早期协议和验收证据，过敏专项只作历史追溯。实施细节及任务仍须单独授权。

**目标**　让 DeepSeek 根据结构化菜单结果决定再查、澄清或为单个学生选菜，由 Go 复核事实并原子发布，同时保留历史卡片重试所需的原引用。

**架构**　tRPC-Agent-Go 的 LLMAgent 声明工具及提示，SDK Runner 执行单次模型工具往返，Tool 把授权参数交给 Go 查询。HTTP 外层执行器负责受理、服务级取消、跨 Runner 预算、持久化及 SSE。既有 SQLite 是菜单事实和跨轮状态的权威来源。

**技术栈**　Go 1.27、tRPC-Agent-Go v1.11.2、DeepSeek Chat Completions、go-sqlite3 v1.14.32、React 18 / TypeScript / Vite、HTTP / SSE。

**规范**　[共享 Spec](../../specs/开发-spec.md) · [后端需求与协议](../../../hkustgz-mealmate-server/specs/design/spec.md) · [存储边界](../../../hkustgz-mealmate-server/specs/design/data-model.md) · [任务拆解](../../../hkustgz-mealmate-server/specs/design/tasks.md) · [验收编号](../../../hkustgz-mealmate-server/specs/design/测试设计.md) · [Web Spec](../../../hkustgz-mealmate-web/specs/design/spec.md)。

**决策来源**　[原菜单条件设计](../specs/2026-11-22-meal-intent-design.md) · [换批设计](../specs/2026-11-23-next-batch-design.md) · [多轮会话设计](../specs/2026-11-24-multiturn-meal-agent-design.md) · [校园用餐设计](../specs/2026-11-24-campus-dining-agent-design.md) · [现有 DeepSeek 实施记录](2026-11-25-deepseek-dialogue.md)。当前开发边界按 [AGENTS.md](../../../AGENTS.md)、[协作规范](../../AI协作规范.md) 和 [开发分工](../../开发分工.md) 执行。本计划仅供审批。

> 下列原 Phase 1 章节保留审批依据与已验收证据。Phase 1B 目标的实施步骤及入口限制见本计划末尾。

## 负责人审批记录

S-T11 已按此前授权完成。V1 范围变更待负责人复审，后续任务逐项授权。

| 审批项 | 已确认决定 |
| --- | --- |
| SQLite 提交与取消 | 提交前取消回滚。已持久化的成功结果保留。若驱动返回的 COMMIT 结果不确定，先用原 `request_id` 读持久化状态，再决定是否失败收尾。失败更新只允许 pending，已提交成功不得被覆盖。 |
| 澄清正文 | Go 生成与当前证据缺口对应的有限安全问句和说明。模型可选用这些措辞。recommend、no_results 的 text 必须是 JSON null，clarify 的 text 只有匹配本轮 Go 安全措辞后才可进入公开结果。 |
| V1 产品范围 | 推荐面向单个学生。已有配餐历史按原样读回，独立的 V2 设计取决于实际用户需求。 |
| 忌口证据缺失 | 新菜单链路返回 clarification，明确说明缺少逐菜核对依据。 |
| SQLite 快照时点 | 本次推荐的事实核验时点为 SQLite 快照首读。首读之后的并发变更由下一次查询读取。 |

S-T11 已用本地模拟供应商刻画 SDK v1.11.2。串行模式下，同一响应中的两项工具请求各触发一次 `RegisterBeforeTool`，类型错误也先进入回调，工具函数未执行。模拟一次供应商 HTTP 503 重发时，两个逻辑模型调用对应三个 HTTP 请求和两个工具回调。显式打开 SDK 工具重试时，工具函数可能运行两次，回调只计一次。默认策略不重试工具函数，S-T17 应保持该默认值并在技术错误时阻止 SDK 继续推进。

## 全局约束

- 仅迁移 DeepSeek 的 `search_menu`。保留 `lookup_fact`、`choose_card`、`menu`、`demo`、公开菜单和已有历史读写语义。历史用户消息增加的可选 `card_ref` 已在 AF-R04 中定义。
- 整轮共享 6 次逻辑模型调用、4 次工具调用、1 次数据变更重选、30 秒执行及成功提交时限。失败收尾使用现有独立的最多 5 秒。连接断开只结束订阅。
- 复用已有数据、迁移 010、公开结果 DTO 和 SSE 事件。证据缺失不当作安全。单人推荐逐卡比较菜单规格和预算。
- 前端代码在现有 `feat/react-web` 工作树。所有代码路径以仓库为基准，步骤中的 `internal/...` 相对于 `hkustgz-mealmate-server`，`src/...` 相对于 React 工作树中的 `hkustgz-mealmate-web`。后端和前端既有工作均留在原分支。
- 阶段性提交需单独获得授权。保留预存差异并记录每步文件，阶段失败时停止启用候选路径或仅撤回本阶段授权提交。在有混合改动的工作树里通过任务差异反向修正，避免整文件覆盖。所有测试数据库使用临时文件。

## 基线与审查重点

- 根工作区 `dev/jingxu@76da087`，相对本地追踪引用领先 7 个提交。新增计划前已有 72 个变更或未跟踪路径，其中 2 个路径有暂存内容。React 工作树 `feat/react-web@97e9ff7` 有 16 个变更或未跟踪路径。主工作区的 Web 入口仍带 Taro 基线，React 验收从实际 React 工作树运行。
- Go 1.27.1 已跑全部现有 Go 测试，禁用下载并移除 DeepSeek 密钥和开发库环境变量。沙箱第一次因两个 `httptest.NewServer` 测试不能绑定回环端口而中止，获准绑定后全套通过。React 的 Node 24.20.0 上 `npm test` 为 71/71。两项均为当前基线，新增用例及真实 DeepSeek 验收在实施后执行。
- 快照首读之后的菜单改价不能与先前读到的规格、反馈混用，见 S-T14、AF-AT29。
- 合法规格 ID 配上模型伪造单价、营业或过敏措辞仍是无效提议，见 S-T11、S-T14、AF-AT26/28。
- 查询替换或冲突会撤销先前候选授权，见 S-T12、AF-AT10/27。
- 分页或账号切换后，重试按钮只能使用相同 `request_id` 的原用户消息，见 S-T15、AF-AT15/17。
- 临近提交时若出现 deadline、服务停止或仅浏览器断线，需核对三种结果，见 S-T17、AF-AT21/23。

## 原任务顺序与依赖

```mermaid
flowchart TD
    T11["S-T11 已完成"] --> R["V1 范围 Spec 复审"]
    R --> T17["S-T17 轮次预算与取消"]
    T17 --> T12["S-T12 单人 search_menu 往返"]
    T12 --> T15["S-T15 历史引用重试"]
    T15 --> T14["S-T14 单人最终核验与发布"]
    T14 --> T16["S-T16 V1 系统验收"]
```

S-T14 依赖 S-T12 的查询契约及 S-T17 的有效 context。S-T15 使用已有 010 与共享 §5 的冻结字段。V1 范围复审是本次交付终点。

## 核心边界与拟新增接口

下列标识是**计划中的接口**。现有代码名称在各任务的现状中标明。

| 拟新增位置与接口 | 输入、输出与职责 |
| --- | --- |
| `internal/agent/menu_protocol.go`，`decodeMenuProposal(raw []byte) (menuProposal, error)`、`(toolResult) validate(target int) error` | 严格解析 Spec 要求的三种 action 和四个必填字段，验证 ToolResult 五态及互斥字段。编解码错误用 Go error。 |
| `internal/agent/turn_budget.go`，`type TurnBudget struct`、`NewTurnBudget() *TurnBudget`、`(*TurnBudget).reserve(ctx context.Context, kind budgetKind) error` | 计数类型为逻辑模型、工具、重选三项，预扣 6/4/1。外层为每个新受理轮次创建一个计数器，通过拟新增的 `agent.Request.Budget *TurnBudget` 传递。上下文携带 deadline，预算对象不重建时钟或持久化。 |
| `internal/agent/dialog.go`、`menu_protocol.go`，`type menuQuery struct`、`(*modelTurn).searchMenu(ctx context.Context, args menuArgs) (toolResult, error)` | 每轮只保存当前有效查询，以及最近的澄清或冲突原因。查询记录含服务端认证作用域、ID、条件版本、主规格和备选允许集合和原始查询条件。查询替换、硬条件变化或冲突时撤销旧授权。 |
| `internal/menu/search.go`，`WithDialogueSnapshot(ctx context.Context, db *sql.DB, fn func(DialogueSnapshot) error) error`、`(DialogueSnapshot).Search(ctx context.Context, owner, keyword string, at time.Time, budget *float64) (PersonalCandidates, error)` | 单个只读用法事务。回调只取得受限菜单 reader，执行资料、反馈、营业、规格、价格和来源读取。为 Phase 1 补足影响空集判定的未知值信息。现有访问层继续保留。 |
| `internal/agent/menu_turn.go`，`(*modelTurn).verifyMenuProposal(ctx context.Context, q *menuQuery, p menuProposal) (answer, bool, error)` | 返回有效的公开 `answer`、因集合过时应重选的标志，或技术/非法提议错误。渲染后才暂存本餐变更。 |
| `internal/conversation/messages.go` 的 `Message.CardRef *CardRef` 与 React `Message.card_ref?: CardRef` | 从 010 里按原请求读不可变引用。沿用已有 CardRef 字段、正文与重放比较，无引用时省略。 |

## 三项关键设计

### R1 · 正文可信边界

LLMAgent 管提示和工具声明，Runner 将工具请求与对应工具结果回填给 DeepSeek。Go Tool 绑定用户、会话、查询范围并筛选候选，生成的 `query_id` 只是当前进程内授权键。推荐提案使用有序的 `variant_ids`。继续查用原生函数调用，终态 JSON 不能夹带工具调用。Go 调用严格解码器，并核对查询 ID 及已核实集合。卡片、金额、开门状态、忌口结论、已知/未知标记、来源和推荐理由由 Go 使用核验快照生成。模型可排序、决定动作及提出澄清问句。澄清文本必须与当前证据缺口匹配，采用由 Go 针对当前 issue 生成的有限安全问句及说明做校验，任意额外断言在预算内退回模型修正。缺逐菜证据时只说明无法核实，不要求用户重述已确知的忌口，也不用菜名或 `ingredients_raw` 推断安全。

候选组件不直发 `text_delta`。受理后可发真实工具进度，最终由 `accounts.sendMessage` 读已提交的 `LookupTurn`，从同一个 `result.text` 拆出正文，然后发 `result` 与 `done`。旧事实工具已核实的分段预览继续沿用原出口。原始模型正文、工具 JSON 和思考内容从不作为新菜单链路正文流出。

### R2 · SQLite 快照、并发与发布

`store.Open` 当前 DSN 为 `mode=rw&_foreign_keys=on`，未主动设置 `journal_mode`。`personalSearch` 每次在单独事务内查资料和候选，但 `budgetAlternatives` 会分两次调用查询，`planAnswer` 可提前完成，`NewDialogue` 还会追加早期读到的打烊项。新发布路径在模型选定后通过 `WithDialogueSnapshot` 开短事务，把绑定账号的资料读取作为首读，在首读处采样一次校园时钟。实际营业用该时钟，明确日期/餐次按绑定锚点。复用 `ReadCandidateProfile`、`searchOpen`、`scanDetail` 和 `PriceFen`，相关查阅都传同一事务。只读接口向调用者开放查询方法，当前驱动的 `BeginTx` 没有用 `driver.TxOptions.ReadOnly` 强制限制写操作。回调复制已核验事实后释放事务，不在事务内等待模型、浏览器或网络。

测试按两连接配置临时文件 WAL。屏障分别放在首读前、首读后读剩余字段前，确定另一连接的事务何时提交。生产沿用当前 journal 配置。WAL 下旧读快照和并发写可并存，rollback journal 下写提交可能等待短读结束。两种模式均须关闭 rows、释放连接、把忙碌或中断当作执行错误。模型初选后、快照首读前已提交的价格和忌口变更必须进入复核。快照首读后的更新留给下一次查询，已提交推荐保存可追溯的当时价。预算按各规格的最新标价，以整数分独立比较。

短读事务结束后，以同一个 Turn Execution Context 调用 `CompleteWithMealSearch`。保留 `pending` 条件更新、助手正文、推荐 JSON、本餐及选择在同一写事务内原子提交。事务执行失败整笔回滚，SSE 成功仅从读到的 durable completed 状态产生。驱动提交与取消同刻的可观察裁定见负责人审批记录。

### R3 · 三层 Context

| 层 | 沿用与调整 |
| --- | --- |
| HTTP Request Context | `sendMessage` 的认证、输入、`AcceptWithCard` 受理、订阅及最后读回使用 `r.Context()`。断线后停止写浏览器事件。受理事务已成功则 worker 继续，客户端用同编号定位。 |
| Turn Execution Context | `turnExecutor.execute` 从服务 context 派生 30 秒 deadline。保持到成功事务结束才释放。所有 Runner、工具、核验、读取与写入传递该 context。每个调用和重选执行前先扣同轮预算。 |
| Service Context | 保持 `newTurnExecutor` 在服务启动时创建可取消根 context。`cmd/server.run` 收到信号后调用 `Handler.Close`，由 `turnExecutor.close` 停止新受理，取消根 context 并等待 worker。失败收尾用独立 5 秒，`pending → failed` 不覆盖已提交的终态。 |

`provider.go` 中对底层 `model.Model.GenerateContent` 加本轮包装，在进入 SDK 模型传输前预扣。SDK HTTP 重发只增加传输观测，仍在相同 deadline。利用 v1.11.2 的 `RegisterBeforeTool` 在解码/执行前按工具尝试预扣，覆盖拒绝参数及同一响应里的多次调用。已有的 Go 直接事实/选择后备入口也走预算预扣，SDK 回调已经预扣的工具不重复计。预算耗尽或技术故障保留 Go 错误并取消本次 SDK attempt，外层得知实际原因。共享预算以互斥或 CAS 保证竞争安全，测试验证第 7 次模型调用和第 5 次工具调用从未进入实际执行。SDK 各 Runner 的 3/2 局部限制仍有效。

## 开发步骤

命令的 Go 工作目录为 `hkustgz-mealmate-server`，Web 为 React 工作树对应子目录。每项先执行指定 RED 命令并观察预期缺口，补实现后以同一命令得到 GREEN，再做局部重构及竞态回归。RED 可以先以缺符号为证据，随后补可编译最小骨架以观察行为断言。既有用例因明确改变的菜单协议需拆分目标断言时，保留预算、隔离、原语义和失败条件。

### S-T11 · 契约与可控模型夹具（已完成）

已建立 `internal/agent/menu_protocol.go` 和 `menu_protocol_test.go` 的协议基础、`menu_sdk_test.go` 的回调刻画及 `internal/platform/httpserver/dialogue_test.go` 的 request 驱动脚本。原阶段已通过 Go 全量及竞态测试。本次仅调整文档，S-T11 的可执行协议仍是原交付形态。

V1 契约同步在 S-T12 的第一个 TDD 步骤进行。按[测试设计](../../../hkustgz-mealmate-server/specs/design/测试设计.md)更新 `TestMenuProposalContract` 与 `TestToolResultContract` 的夹具及断言。先运行 `go test -count=1 ./internal/agent -run '^Test(ToolResultContract|MenuProposalContract)$'`，确认新样例与旧解码器不兼容。然后收敛 `menu_protocol.go` 的字段和签名，复跑同一命令。保留重复键、未知字段、未知动作、null/空数组和安全澄清用例，以及 S-T17 使用的 SDK 计数用例。

### S-T17 · Context 生命周期、共享预算与取消

本任务已获授权，交付后等独立 Review。沿用当前未提交的后端工作区。执行时从新受理的 worker 注入一份预算；`NewDialogue` 将同一指针绑定至 Runner 使用的 context。模型边界预扣逻辑调用，SDK 工具边界在参数解码前预扣，旧 Go 后备调用在进入业务工具前预扣。`lookup_fact` 与 `choose_card` 的 SDK 调用只在回调计一次。初次旧协议补查依然共享额度，数据变更重选单独预扣一次。

COMMIT 任一返回错误都按保守路径处理。用同一独立的有界收尾 context 按原 `request_id` 读取状态，只有确认仍 pending 才允许收尾写失败。读回故障保留待确认。故障注入在执行器内部替换完成事务或状态读取函数，继续走正式 HTTP 入口与真实临时 SQLite。


**现状与文件**　[turn_executor.go](../../../hkustgz-mealmate-server/internal/platform/httpserver/turn_executor.go) 的 `submitCard` 在受理后启动 worker，`execute` 先取消 `runCtx` 再以独立 5 秒写成功。[finish.go](../../../hkustgz-mealmate-server/internal/conversation/finish.go) 的 `CompleteWithMealSearch` 已按 pending 比较并在同事务保存全部业务状态。[model.go](../../../hkustgz-mealmate-server/internal/agent/model.go) 的 `runDialogModel` 每次新建 Runner，单次上限 3/2。[cmd/server/main.go](../../../hkustgz-mealmate-server/cmd/server/main.go) 已有信号关闭顺序。拟新增 `internal/agent/turn_budget.go`、`turn_budget_test.go`，修改 `runner.go`、`model.go`、`provider.go`、`dialog.go`、`internal/platform/httpserver/turn_executor.go`、`lifecycle_test.go`。必要的事务取消用例置于 `internal/conversation/finish_test.go`。

- [x] **RED**　新增 `TestTurnBudgetAcrossRunners`、`TestTurnBudgetRejectsBeforeExecution` 和 `TestTurnCancelledBeforeCommit`（AF-R02/04/05/06，AF-AT18/21/23，另覆盖 AF-AT30 的旧工具部分）。可控模型在新 Runner 尝试第 7 次生成或第 5 次工具，断言真实调用数仍为 6/4。并发预扣最后一个名额时只允许一次。工具参数拒绝仍计一次。阻塞成功提交前，分别取消服务、耗尽 worker deadline、仅断开 SSE，检查原状态和终态事件。运行 `go test -count=1 ./internal/agent ./internal/conversation ./internal/platform/httpserver -run 'Test(TurnBudget|TurnCancelledBeforeCommit|ExecutionTimeoutIsReplayable|DisconnectDuringExecution|ExecutorStopsAndJoinsWorkers)'`。
- [x] **GREEN**　实现 `TurnBudget.reserve` 并在 `Request` 传同一指针，`runDialogModel` 接收本轮预算及 attempt 上下文。模型包装无论测试替身或 DeepSeek 都计一次，工具使用 SDK BeforeTool，旧 Go 后备入口在调用前预扣。可用 `WithCancelCause` 将致命工具错误传回 Go。供应商适配层继续验证 finish reason，耗尽或取消时停止等待后续帧。用可控 worker 或工具及 channel barrier 验证运行期取消，不引入专用算法依赖。将 `CompleteWithMealSearch` 移到 `runCtx` 内，状态读回与失败收尾共用独立的 5 秒。运行同一命令。
- [x] **补充 RED → GREEN → REFACTOR**　新增 `TestTurnUncertainCommitReadback`（AF-AT18/21）。在成功事务返回处注入“已提交但返回错误”、未提交且仍 pending、读回失败三类结果，比较原 `request_id` 的持久化状态、写失败次数、SSE 和幂等重放。按已批准规则读回，成功或已有失败终态均保留，确认仍 pending 后才走现有失败收尾。无法确定状态时保留待确认与诊断，禁止用推测结果发成功事件。运行 `go test -race -count=1 ./internal/platform/httpserver -run '^TestTurnUncertainCommitReadback$'`。该用例及读回实现属于 S-T17。

- [x] **REFACTOR**　保持旧路由的错误码和 `ErrNotPending` 行为。复用 `TestFailedResultWrite`、`TestInterruptedTurnCannotBeOverwritten`、`TestSlowSubscriberStillCommits`；加假供应商 HTTP 先可重试失败再成功的对照，比较两次物理请求与一次逻辑调用。跑 `go test -race -count=1 ./internal/agent ./internal/conversation ./internal/platform/httpserver`。AF-AT30 在 S-T17 只验 `lookup_fact`、`choose_card` 的原响应、短路、写入及共享计数。出现上下文或停服回归时停止启用本阶段，保留基线执行器与原错误/回放语义。后续阶段不在失败版本上接入。

**实施记录**　预算由每个新 worker 创建，Go 后备事实及选择入口、SDK 工具入口与重选均复用同一预算。模型包装器以指针注册到 SDK v1.11.2，满足 SDK 遥测对模型实例的比较要求。SDK 工具参数先计数再校验，工具或预算返回致命错误时停止后续模型调用。AF-AT30 本轮只执行旧工具部分。

**提交异常处理**　成功事务使用轮次 context。COMMIT 报错后，状态读回与失败收尾共用独立的 5 秒窗口。已完成或已失败的结果保留。仍 pending 才尝试写失败。读回故障时保留待确认。自动化使用真实临时 SQLite，在提交边界注入错误演练四类结果。S-T17 交付后等独立 Review。

**P1 复审修复（AF-AT21）**　先用正式 HTTP 路由启动轮次 A，独占 SQLite 连接并确认另一会话的请求 B 已进入连接池等待，再调用 `Handler.Close()`。连接仍被占用时，A 应收到取消，B 应结束受理。释放连接后，A 以 `server_interrupted` 收尾，B 没有轮次记录。实现先广播服务取消，再等待进行中的受理完成 worker 登记。受理事务同时响应 HTTP 和服务取消，已提交的受理仍要登记 worker。运行定向回归，再检查全量 Go 竞态测试。

### S-T12 · 接入 search_menu 工具往返

本轮先从正式 HTTP/SSE 路由运行缺陷复现，再把同一套夹具切到受控构造器。未迁移历史工具。合法的推荐和空集提议在当前阶段到达校验交接点，正式路由不得发布其推荐正文或卡片。安全澄清可沿用已有事务和公开澄清终态，因为没有待核验的菜单事实。生产配置继续使用原构造器，S-T14 接通最终核验后再启用。

**现状与文件**　[dialog.go](../../../hkustgz-mealmate-server/internal/agent/dialog.go) 的 `modelTurn.search → mealTurn.read` 用 `bindSearch` 后读取候选。旧菜单的部分业务结果经 `menuOutcome` 或闭包直接完结，超预算备选也有直接完成路径。`attempt` 处理工具和输出，存在以 `requireSearch` 重启同一轮模型的后备分支。[dialog_context.go](../../../hkustgz-mealmate-server/internal/agent/dialog_context.go) 的 `bindSearch`、`finish` 掌管条件和待确认状态。[provider.go](../../../hkustgz-mealmate-server/internal/agent/provider.go) 的 `deepSeekRequest` 根据字符串 `[]`/`null` 判定是否请求 JSON。涉及 `internal/agent/{dialog,model,provider,dialog_context,menu_args,menu_turn,menu_protocol}.go`、`internal/menu/{search,search_test}.go` 与 `internal/platform/httpserver/{dialogue_test,menu_tool_test,next_batch_test}.go`。

- [x] **RED**　用可控模型写 `TestPhase1MenuToolLoop`、`TestPhase1QueryScope`、`TestPhase1LegacyToolCompatibility`（AF-R01/02/03/06，AF-AT01–10、22、24–28）。AF-AT30 在 S-T12 接入后验证新旧路由分流，单人 `search_menu` 走新 ToolResult/Agent Proposal，`lookup_fact` 和 `choose_card` 走原路径。让模型读取带关联 ID 的五态结果再决定动作，检查两次逻辑调用、无预算、真实零价、已确认上限和已展示集合。重复查询替换 ID、冲突后旧候选停用，不接受跨轮或伪造的规格。加入明确范围外请求及旧状态的对照，V1 不进入旧计算或把共享预算当个人预算。用两道仍合格的部分结果、确认空集和明确忌口但无证据区分三种状态。用模拟读故障验证无业务空集。运行 `go test -count=1 ./internal/agent ./internal/platform/httpserver -run 'Test(Phase1MenuToolLoop|Phase1QueryScope|Phase1LegacyToolCompatibility|ToolResultContract|MenuProposalContract)'`。
- [x] **GREEN**　修改 `modelTurn.searchMenu` 与 `menuLookupTool`，用 S-T11 的结构体替代数组及正常查询短路。换批仍仅接受空参并按 `food_id` 排除已展示；一般查询绑定 Go 已核实条件，省略字段继承，只有关键条件不确定才澄清。时区仍由校园固定配置提供。让 `bindSearch` 的新菜单分支返回具体字段/原因，明确区别用户未给可选条件、模型参数冲突、证据缺失和存储故障。单餐以已验证候选生成状态。让现有个性化查询保留可能影响空集判定的未知价或未知营业摘要，独立反馈给新菜单分支。只把在其他已确认约束下仍可能合格的未知项计入证据缺口，公开查询和离线推荐仍用原筛选输出。空集备选只保留受核验引用。进入新路径时按单人范围绑定条件，范围外请求通过安全澄清说明可帮一人选餐。旧记录继续可读。每次调用后更新有效查询记录，继续使用 SDK tool-call 消息关联。模型拿到 ToolResult 后可继续原生调用或返回严格提议。`deepSeekRequest` 按结构化菜单消息与提示调整 JSON 模式，保留工具出参保护与流完结检查。保留旧工具解析与短路，无模型输出导致的额外初始搜索 Runner。以内部计划入口 `NewPhase1Dialogue(db *sql.DB, clock func() time.Time, m model.Model) Runner` 在测试中选择 Phase 1 路线，S-T14 完成前仅在受控夹具中暴露新路线。运行同一命令。
- [x] **REFACTOR**　`NewPhase1Dialogue` 复用 `NewDialogue` 的上下文装配和旧工具，避免复制整个 Agent。S-T12 新增 `(*modelTurn).runMenuAttempt(ctx context.Context) (menuProposal, error)` 供 agent 测试验证 SDK 调用和提议。S-T14 把提议接到 `verifyMenuProposal`；接通前受控路由不发布新的成功推荐，正式 SSE 成功断言在 S-T14 补齐。回归已有事实、选择、混合句、换批、跨会话续餐、离线菜单。执行 `go test -race -count=1 ./internal/agent ./internal/platform/httpserver`。未达标时保持生产构造器走原路径，撤回该受控入口的改动，无需迁移数据。

**实施记录**　等独立 Review。受控构造器 `NewPhase1Dialogue` 复用原会话装配、SDK Runner 和旧工具。每个 `modelTurn` 保存当前工具回执，新查询开始即废弃旧查询 ID；模型只能按目标数量从本次主候选选规格。菜单来源、证据缺口及备选由 Go 从菜单库生成。参数冲突回到同一个 Runner，允许模型在剩余额度内改正；技术错误直接结束。合法的 `recommend` 和 `no_results` 到达 `errMenuPublicationPending` 交接点，在受控路由依既有失败协议收尾，正文和卡片不发布。合法的 `clarify` 只能采用 Go 提供的措辞，写入成功后按现有 SSE 顺序发布。S-T14 负责同一快照下最终核验和推荐发布，S-T15 负责历史引用重试。

**P1 复审修复（AF-AT26、AF-AT28、AF-AT30）**　首次工具调用前，根据本轮原话及会话上下文确定选餐契约。明确选餐且模型直接给出终态时，只按严格 Proposal 解码，并用当前证据缺口核验澄清措辞。正式聊天回归验证旧格式预留承诺无法进入 SSE、定位、助手历史或同编号重试，模型只执行一次。普通闲聊、已核实的事实工具及口头选择沿用原路径。

**负责人验收**　S-T12 有条件通过，进入 S-T15。两项 P2 进入 [Phase 1 验收报告及 backlog](2026-11-26-agent-foundation-phase-1-acceptance.md)。

### S-T15 · 历史 card_ref 与失败重试

在当前后端工作树实现历史字段，在已有 React 工作树实现失败重试，保护两边现有改动。分页消息按会话保存，主动重试只使用同轮用户消息。无法找到原消息时提示加载历史；有字段但引用错误时禁止重试。以实际 HTTP 请求体核对旧编号读回与新编号执行。

**现状与文件**　[conversation/messages.go](../../../hkustgz-mealmate-server/internal/conversation/messages.go) 的 `AcceptWithCard` 先查重，再在受理事务验证 `CardRef.validate` 并把引用写入 [010 迁移已有表](../../../hkustgz-mealmate-server/migrations/010_turn_card_reference.sql)。`History` 的 `Message` 未选择 `reference_json`，`accounts.messageHistory` 直接编码 DTO。React 的 `src/types/api.ts` 已有 `CardRef`，`src/services/contracts.ts` 的 `parseMessage` 忽略引用，`ChatPage.retryHistoryMessage` 只取此前用户正文，`retryNew`/ `submitChatMessage` 已可带引用。后端改 `internal/conversation/messages.go` 与 `internal/platform/httpserver/messages_test.go`，仅当 DTO 转换需要时改 HTTP handler。Web 改 `src/types/api.ts`、`src/services/contracts.ts`、`contracts.test.ts`、`src/features/history.ts`、`history.test.ts`、`src/pages/ChatPage.tsx` 与 `src/services/chat.test.ts`。

- [x] **RED**　加 `TestHistoryKeepsFailedCardReference`（AF-R04/06，AF-AT15–17）。正式路由先显示两张不同卡、发送带原卡引用的问题并让其可重试失败。GET 中仅原用户消息有 `card_ref`，旧编号读回失败不重执行，改引用得 409；跨账号 404。React 输入同一次请求的分页、旧历史缺引用及错误消息，断言匹配原 `request_id` 而非相邻用户消息，最终 POST 发新 ID、旧正文和原实体。Go 用 `go test -count=1 ./internal/platform/httpserver -run 'Test(HistoryKeepsFailedCardReference|Message)'`，Web 用 `node --test src/services/contracts.test.ts src/services/chat.test.ts src/features/history.test.ts`。
- [x] **GREEN**　`History` 左连接 `turn_card_reference`，仅对用户记录扫描并解析有效快照，`Message.CardRef` 用 `omitempty`；无引用仍可旧读。保留原归属、游标和排序约束。Web `parseMessage` 解析可选引用，餐厅、源消息必需，规格存在时要求菜品。拟加 `findRetrySource(messages: readonly Message[], failed: Message): Message | undefined`，按 `request_id` 优先、已有旧客户端编号作唯一匹配，匹配不到时提示加载历史或刷新后再试。`retryHistoryMessage` 检查当前会话和账号视图，使用 `sendMessage(source.text, undefined, source.card_ref)`，复用现有本地待确认写入和新编号逻辑。运行同一组测试。
- [x] **REFACTOR**　复用 `CardRef` 与网络提交函数，增加坏引用不静默降级、旧历史无引用可重试和异会话迟到回调三条断言。执行 `go test -race -count=1 ./internal/platform/httpserver`、`npm run typecheck`、`npm test`。在 S-T16 用真实浏览器检查传输。后端字段先发布仍兼容旧页面，前端兼容历史无字段；失败时恢复本阶段调用/解析差异，保留 010 存储和同编号定位。

**实施记录**　S-T15 已通过独立审查。后端复用 010 的原引用，只在历史用户消息加 `card_ref`，保持旧编号重放和归属校验。React 保留当前工作树的分页加载，以 `request_id` 找同轮用户消息，无请求编号的旧记录用唯一的客户端编号兼容。页面绑定会话，丢弃旧会话迟到响应；新编号的重试复用发送及待确认存储。Go 正式路由验证旧卡失败、跨页引用、旧编号读回、变更引用 409、跨会话和账号隔离，及新编号重试读取原卡。React 生产构建另用模拟接口在桌面和手机视口验证了实际 POST、失效引用反馈、缺少来源和迟到历史。

**负责人验收**　2026-11-26 通过。见 [Phase 1 验收记录](2026-11-26-agent-foundation-phase-1-acceptance.md)。

### S-T14 · 原阶段拟案（未实施）

**现状与文件**　[menu_turn.go](../../../hkustgz-mealmate-server/internal/agent/menu_turn.go) 的 `verifySelection` 能复查普通推荐。旧预算备选与 `dialog.go:NewDialogue` 的打烊项追加使用不同读取时点。[menu/search.go](../../../hkustgz-mealmate-server/internal/menu/search.go) 的 `personalSearch` 和 `searchOpen` 已能传同一事务、过滤本人反馈，但现有返回无法区分被筛掉的未知事实和确认不合格。`recommend.go` 的 `answer`、`buildCard`、`addSources` 可复用。[HTTP 消息出口](../../../hkustgz-mealmate-server/internal/platform/httpserver/messages.go) 已具备从提交结果补 `text_delta` 的路径。涉及 `internal/menu/{search,search_test}.go`、`internal/agent/{menu_turn,dialog,recommend,dialog_reply}.go`、新 `menu_verify_test.go`、`internal/platform/httpserver/{messages,lifecycle_test,dialogue_test}.go`。获准切换时才改 `cmd/server/main.go` 或该文件使用的现有 `NewDeepSeekDialogue` 装配。

- [ ] **RED**　新增 `TestPhase1VerificationSnapshot`、`TestPhase1PublicationRejectsUnverifiedOutput`、`TestPhase1VerifiedSingleRecommendationsAndAlternatives`（AF-R01/02/03/05/06，AF-AT02/07/11–13/20/23/26–29）。WAL 双连接验证首读前价格变化能淘汰超预算项，首读后的原子多字段更新不混读；随后新查询可见新数据。合法 ID + 伪造内容不能成功，失效规格只允许一次重选，空集须重新判定。提交失败或提交前取消无成功正文、卡片或选择写入。运行 `go test -count=1 ./internal/menu ./internal/agent ./internal/platform/httpserver -run 'Test(Phase1|FailedResultWrite|VerifiedFactStream)'`。
- [ ] **GREEN**　实现 `WithDialogueSnapshot`、`DialogueSnapshot.Search` 与 `verifyMenuProposal`。查询对象用短事务复制事实，正常、不同菜式、原菜式超额和已打烊备选全部使用该 reader。只标记实际放宽的一个维度，忌口和“不喜欢”仍硬过滤。保存可影响空集判定的未知数据，确认没有合格项和证据缺口分别处理。按候选规格验证最新已知价、营业、忌口、反馈和来源。数据变更造成旧提议失效时从 S-T17 预扣重选并以当前集合回到模型。核对后使用 `buildCard`/ `addSources`，只提交同一记录生成的正文、卡片和 `MealSearchChange`。沿用 S-T17 提交路径，新菜单分支不发预览正文，HTTP 读已提交结果后发增量及终态。运行同一命令。
- [ ] **REFACTOR**　以临时库验证默认 journal 和 WAL，保留旧工具的提前验证预览与选择事务。运行 `go test -race -count=1 ./...`。实现候选译码、渲染和提交链可以先在受控构造入口集成。实际入口切换列为独立、可撤回的装配差异，启用前跑历史读回兼容。禁止执行失败后在同一请求静默切回旧 Agent。回滚仅影响未来新轮次，先收尾正在进行的轮次并保持已提交历史。

### S-T16 · 系统验收与交付证据

**现状与文件**　[旧校园用餐记录](2026-11-24-campus-dining-agent.md) 与 [旧 DeepSeek 实施记录](2026-11-25-deepseek-dialogue.md) 可复用真实对话形式；其结果来自此前代码。自动化复用 `internal/platform/httpserver/{dialogue_test,lifecycle_test,dialogue_choice_test,next_batch_test,menu_tool_test}.go`、菜单公开路由测试和 React 的 `src/services/{contracts,chat}.test.ts`。本阶段只增加缺口证据或修正对应任务的缺陷，交付报告随审查沟通，未经授权的源码与配置保持不变。

- [ ] **RED**　按下面矩阵跑正式接口、真实回环 SSE、Web 合约和浏览器，先记录每个失败的场景、事务/调用证据和归属任务。不能以 Fake Model 正常替代真实 DeepSeek 理解能力。AF-AT30 在此经正式 HTTP/SSE 完成单人选餐、历史事实和口头选择三条路径的系统验收。
- [ ] **GREEN**　后端跑 `go mod verify`、`go vet ./...`、`go test -race -count=1 ./...`，用 `go build -o "$MEALMATE_TEST_DIR/mealmate-server" ./cmd/server` 写入预先创建的临时目录。检查 `test -z "$(gofmt -l .)"`。Web 在实际 React 工作树运行 `npm run typecheck`、`npm test`、`npm run build`。文档跑 `python3 scripts/ci/check_docs.py`、`git diff --check`，本地与 CI 的 Taro/React 构建路径差别单列。用失败证据回到所属步骤修正后重跑。
- [ ] **REFACTOR / 交付**　对相同请求的 SSE、定位、历史和重放保存脱敏摘要，用量记录模型逻辑调用、工具调用、重选、物理传输重试、首个事件与终态耗时。区分自动化、真实 DeepSeek、浏览器及待验审批项。未通过的版本不切换实际入口。若已获批切换且出现回归，回到上一个获准的部署版本，仅影响未来轮次。保持数据库、历史及按编号重放一致。

## 测试与验收映射

| 层级 | 场景和执行证据 |
| --- | --- |
| Go 协议单元 | AF-AT24–26 全部状态/action、缺字段、重复键、null 与空数组、非法组合及错误分类。AF-AT23 的计数器边界测试。 |
| Go 菜单与 SQLite 集成 | AF-AT02/07–13/16–18/20–21/27–29。复查价格和资料、备选标签、WAL 快照、触发器写失败及取消。可控上下文使用 channel barrier，避免用固定 sleep 猜顺序。 |
| Fake Model + HTTP/SSE | AF-AT01–13/15–18/20–23/26–30。必须走正式 handler 和 SDK，模型读真实工具消息，逐帧检查事件。实际断线和停服使用随机回环端口。单个 worker 复用原编号，检查调用次数、对话状态与数据库行数。 |
| 真实 DeepSeek | AF-AT01/03–04/06–09/13/22/30 的开放表达抽验。使用临时 SQLite 和合成账号，按现有后端 README 和 `MEALMATE_AGENT_MODE=deepseek`、`MEALMATE_HTTP_ADDR=127.0.0.1:<空闲端口>` 与临时 `MEALMATE_DB_PATH` 启动。服务端本地提供 `DEEPSEEK_API_KEY` 和 `MEALMATE_MODEL`。测代选、无预算、换批、改预算、菜名/营业事实、缺过敏证据、口头选择。记录真实模型是否遵循协议，是否发生重选，并核对候选和终态。 |
| React 浏览器 | AF-AT15/17/21/28/30。Vite 用 `MEALMATE_PROXY_TARGET` 指向临时 Go 地址，在桌面和窄屏检查成功增量和失败态。用正式后端和可控模型制造一次历史失败并刷新，捕获 POST 的原引用与新编号。移动设备和模拟视口分别记录。浏览器真实模型正常链路用上行实测的独立账号再次验收。 |

## 旧配餐兼容性与迁移顺序

- **Go 路由。** `MEALMATE_AGENT_MODE=deepseek` 时，聊天消息经 `NewDeepSeekDialogue → NewModelMenu → NewDialogue`。旧 `search_menu` 调用在 `modelTurn.search` 中可以进入 `planAnswer`。这是现有通用聊天的旧分支，因而文档收口不能代替生产切换。保留旧工具、旧运行模式及回放访问。新单人路径按 [后端需求](../../../hkustgz-mealmate-server/specs/design/spec.md) 绑定条件，不自动启用该分支。源码见 [服务装配](../../../hkustgz-mealmate-server/cmd/server/main.go)、[旧搜索分支](../../../hkustgz-mealmate-server/internal/agent/dialog.go)。
- **SQLite。** 旧实现将可选 `serving_plan` 放在 `meal_search.state_json`，历史份数可存在 `conversation_turn.result_json.cards[].quantity`。工作区发现的 `mealmate.db` 与 `mealmate-preview.db` 以只读方式核对，均无 `meal_search` 表，已完成结果中含整数份数的卡片均为零。此结果仅适用于这两份文件。部署库在切换前按同样表与 JSON 字段做只读盘点。继续保留旧状态和快照，由单人路径忽略旧 `group` / `combo` 的共享预算及份数。源码见 [找餐状态](../../../hkustgz-mealmate-server/internal/conversation/meal_search.go)。
- **Web 与公开接口。** React 当前没有独立配餐页面、操作入口或专用 API，聊天输入使用现有消息端点。实际 React 工作树的 `src/services/contracts.ts` 和 `src/components/ResultView.tsx` 会解析并展示旧卡可选的 `quantity`。历史读取、请求定位、同编号重放和原卡引用继续遵循 [共享契约](../../specs/开发-spec.md)。旧结果中的份数和原顺序按快照显示，新协议产出独立单人选项。
- **迁移。** 先在受控 V1 路径验证历史含可选份数的快照、按编号重放和旧卡重试，再启用单人推荐的写入和发布。沿用同一数据格式，旧表、旧记录及迁移文件保留。未来若需要物理清理旧代码或字段，先核对部署库、下游读取与回滚要求，再另案审批。用户再次明确要求续用旧配餐时，先确认个人条件。

## 原评审问题与技术风险

| 项目与定位 | 推荐方案与影响 |
| --- | --- |
| **Spec 与本计划审批** | 负责人已批准 S-T11，后续任务仍须逐项授权。 |
| **P1 · 取消与 SQLite COMMIT 的竞态**　后端 Spec「整轮调用预算」「通用后台取消」 | `database/sql` 检查 context 后可能已进入驱动提交，Go 无法从外部逆转已经提交的事务。建议以成功事务的提交边界裁定。开始 COMMIT 前确认未取消，取消导致回滚则无成功事件，若 SQLite 已提交则成功终态保留。避免将时间与提交结果不同步的场景描述为可强制中止。用提交前阻塞及提交后取消的两个同步测试验收。驱动返回结果不确定时以原轮次 ID 执行持久化状态读回。 |
| **P2 · 澄清措辞的自由度**　后端 Spec「Agent Proposal 模型输出契约」 | 任意自然语言无法用词表证明没有事实断言。推荐由 Go 为当前缺口生成有限安全问句或说明，模型仅在其中选择或原样提交，超出时在预算内请求修正。负责人已确认此措辞边界，正式发布路径在 S-T12/14 接入并验证。 |
| **P3 · 旧历史与 V1 切换**　后端数据模型及共享 §6 | 先验证历史可读及原编号重放，再启用单人写入。保留既有字段和旧运行入口，线上数据范围在切换前另行盘点。 |
| **P4 · 旧专项设计与二轮 Spec 的期望差异**　多轮设计「本餐条件何时改变」与后端 AF-R02 | 历史设计把明确忌口但无逐菜依据写为零结果。新 `search_menu` 计划按二轮 Spec 用 `needs_clarification`/公开 `clarification` 说明无法核实。旧事实工具回归保持现有结果；负责人已确认此结果变化。 |
| **交付基线与运行证据** | 两个工作区已存在未提交实现，要在实施开始前锁定审核所依据的版本。保留已归属文件，先核对新增工作和既有差异。SQLite busy、供应商流异常、JSON 模式下继续工具等边界用回环模拟及真实模型分别验证。回归失败时依据任务边界回退，不自动更改生产 journal 或重写正式 API。 |

<a id="phase-1b-实施计划-送审"></a>

<a id="phase-1b-design-closure"></a>

## Phase 1B 实施计划（Scope Revision 3）

S-T12 实现基线为 `dev/jingxu@5d05450deb8e`。新设计见 [Phase 1B 后端 Spec](../../../hkustgz-mealmate-server/specs/design/spec.md#phase-1b-架构冻结送审)。原受控验收、S-T15 和 S-T17 的记录继续有效。S-T12 已获授权，S-T14 仍需单独授权。B 从正式 HTTP 路由通过显式注入做受控验收，生产切换须等待后续验收。既有启动配置用于兼容回归，B 不调用 A 的编排或自然语言规则。[闭环报告](../specs/MealMate_Phase_1B_Design_Closure_Review.md)

B 拟采用原生终态工具，复核拒绝能由 SDK 在同一调用中正常回填。继续使用自由终态 JSON 会先停止 SDK，恢复只能依赖当前未验证的注入能力或另起循环。使用外层重开 Runner 的方式虽可复用 A 的重选代码，但不符合 Phase 1B 的唯一循环约束。

### 当前调用链审计

正式启动 `cmd/server.run → NewDeepSeekDialogue → NewModelMenu → NewDialogue` 为 A。当前受控 B 为 `NewPhase1Dialogue → newDialogue → loadDialogContext/prepareResume → runMenuAttempt → modelTurn.attempt → runDialogLoop → Runner.Run`。其 `search_menu` 已给出结构化候选，推荐和空集提议仍以 `errMenuPublicationPending` 结束。下表的处理均针对 B；既有 A 的实现和语义回归继续保留。

| 当前 B 可触达的行为与代码 | 当前影响 | 处理 |
| --- | --- | --- |
| `dialog.go:newDialogue` 用 `phaseOneDish.MatchString(in.Text)` 设置目标。 `phase_menu_conditions.go:phaseGroupRequest/phaseEvidence` 匹配多人、总预算、单份及选餐动作。 | Go 再决定模型本应理解的份数和意图，已有“总预算”误判反例。 | **迁移到 LLM。** Go 只校验单学生范围和结构化 `target_count`。 |
| `phase_menu_conditions.go:phaseEvidence/bindPhaseSearch`、`menu_args.go` 用原话提取餐次、类别、中文金额及忌口，处理排除段和优先级，再与模型参数对照。 | 语序、措辞和词表会改变甚至拒绝同样的结构化输入。 | **迁移到 LLM。** 保留十进制金额精确转分、日期及枚举格式、精确原文、重复引文的邻接消歧和状态版本核验。结构化字面值可用于 SQL。 |
| `dialog_context.go:isNextBatch/explicitNewMeal/remainingSpeech/verifiedSpeech/partialSpeech/mixedMealLimits/pendingSpeech/finish` 与 `meal_followup.go:switchConditions`。`bindPhaseSearch` 在换批委托旧 `bindSearch`。 | Go 从“还是、换一批、明天”等词判定是否换餐、移除未解决的条件或写入状态。换批之前就改变了工具参数 schema。 | **删除 B 的语义调用。** 以 `scope`、显式补丁和版本选择，换批按已保存的目标数量和 food ID 去重。保存、撤销、继承都走结构化状态机。 |
| `dialog.go:attempt` 中 `menuTurn/phaseEvidence`、`bindPhaseSearch` 的预执行与预置澄清。 | Go 以意图分类决定启用哪套模型输出协议，可能抢先选择业务澄清。 | **删除。** B 所有终态统一进入原生 `finalize_turn`。Go 按当前证据登记 issue，模型选择澄清。 |
| `resume.go:prepareResume` 从固定短语识别询问及确认，跨会话读取并直接改变本轮条件。 | 在模型之前决定续餐，纯文本匹配兼任授权。 | **改为结构化校验。** 模型提议续接，读取及确认遵守所属账号、来源、版本、作用域和有效期。Go 不匹配「确认沿用」。 |
| `dialog.go:attempt` 用 `chooseCommand` 动态只注册选择工具，模型未调用时外层直接写入；`choice.go:chooseCard` 用 `factPositions` 再解读序号。 | 模型的其它动作可能被挡住或被 Go 代执行，写入意图凭关键词判断。 | **迁移到 LLM，写入改为结构化校验。** 选目标以后按已归属展示顺序、规格关系和有效确认判定，成功写入同终态事务。 |
| `dialog.go` 的 `lookup_fact` callback 在 `d.searched/resumed/retry/toolErr` 后拒绝，并在外层按 `venueListCount/cardPriceQuestion` 兜底主动查。 | 合法的先搜索再查事实可能被否决，Go 可把普通回复转换成其它动作。 | **删除语义否决及兜底。** 允许合法只读工具在同 loop 顺序调用，错误用结构化反馈。保留真正技术错误和先决条件守卫。 |
| `dialog_facts.go:dialogFacts/referencedFact/currentCardReply/wholeFactName/factPositions/hoursDate/previousFact`，`meal_followup.go:lookupFollowup`，`restaurant_facts.go:restaurantFacts/addRestaurantAdvice`，`venue_compare.go:compareVenues`。 | 因原话关键词否决实体、重选历史价或现价、解读序号和日期、拆分复合询价、选择位置/加项/比价/餐厅建议。事实工具依赖同一套原话判定。 | **迁移到 LLM。** 事实适配器以结构化实体、日期、时效、范围和已归属引用执行。保留 SQL 实体消歧、卡片关系、差价与加项金额计算、真实来源及安全渲染。 |
| `dialog_reply.go:asksDietaryFit/needsDietaryEvidence/directReplyOK/requiresGrounding/dietaryReply`。 | Go 可根据用户或模型文字在工具前后生成自己的动作，还通过词表识别无依据断言。 | **移除 B 对用户原话的二次语义判断。** Go 核验菜单事实，澄清由模型选 Go 模板。对用户明确提出的过敏安全请求，只渲染能力说明，可附已核实的独立菜单事实。非事实回应由 Phrase ID 的封闭语法验证并渲染。 |
| `menu/search.go:ReadCandidateProfile` 认定精确自由文本「无忌口」。`phase_menu.go:phaseCandidates` 和 `menu_turn.go:lacksMeatLabel` 根据候选名称/标签处理肉类或相近菜。 | 前者是用户资料自然语言判断，后者是菜单侧数据分类。两者语义来源不同。 | B 的资料分支只使用有来源的普通偏好；旧过敏相关原文保留，不进入筛选或长期记忆。菜品侧只**保留**已有可追溯标签、字面匹配及明确允许的备选计算，不从用户话语推断标签。 |
| `loadDialogContext/prompt`、`dialogueHistory.GenerateContent`、`LatestRecommendation/LatestDisplayedMenu`。 | 读取按账号、会话加约束，载入公开历史与卡片快照。 | **保留**归属、生命周期、冻结快照、上下文窗口和模型原角色。B 不从历史话语恢复确定的结构化授权，不使用生成内容作查证证据。 |
| `phase_menu.go:searchMenu/phaseToolResult/validateProposal` 与 `menu_protocol.go`。 | 查询已能把实际候选回填，但终态校验在 SDK 停止后，今日 B 推荐无法发布。 | **改为结构化校验。** 保留确定空集与证据缺口、严格解码及查询归属。拒绝、纠正及过期回执在 SDK 运行中反馈，终态工具负责核验和提交。 |
| `provider.go:phaseMenuModel/deepSeekRequest`。 | 包装器在菜单对话限制混合输出，且菜单回执后切换供应商 JSON 输出模式。这里没有再起模型循环。 | **保留**结构类型、单工具信封限制与自然向 SDK 转发，**移除 B** 的终态 JSON 强制。A 继续使用已有 provider 行为。 |
| `dialog.go:modelTurn.run` 的重选外循环、`attempt(requireSearch)` 的递归以及 `model.go:runDialogLoop` 每次新建 Runner。 | 前两项为 A 的 SDK 外补查/重选。现有受控 B 一般只运行一次，最终核验不在循环内。源码搜索没有发现现有 B 的 tool/回调自身创建 Runner 或直接请求模型；当前模型包装逐层委托同一次生成。 | A **保留**。B **禁止**接这两个外层路径，模型回到 SDK 工具结果，测试检查唯一入口及回调调用图。 |
| `turn_executor.go:execute` 和 `conversation/finish.go:CompleteWithMealSearch`。 | 现有成功在 Runner 返回后外部提交，事务已能原子保存状态、正文和选择，但没有复用最后核验的数据库视图。 | **保留**受理、取消、失败读回、事务写入器和幂等。B 把同事务能力接给终态工具，外层读回已提交对象。 |

### SDK 能力证据及设计限制

锁定版本以 `go.mod` 的 `trpc.group/trpc-go/trpc-agent-go v1.11.2` 和本机模块源码为依据。以下为该模块内部路径，已有可控运行证据仍见 S-T11/S-T17，本轮为源码核对。

| 能力 | SDK 证据 | B 的使用 |
| --- | --- | --- |
| `Run`、会话与循环 | `runner/runner.go:385,530` 创建 Runner 默认内存会话，按调用建 session key。 `internal/flow/llmflow/llmflow.go:181,242,289` 持续执行 step，遇 EndInvocation、终态或无事件退出。 | 同一个 worker 发一次 Run。仅 SQLite 保存权威跨轮数据，不通过重新 Run 恢复工具。 |
| 工具回执及回调 | `internal/flow/processor/functioncall.go:3426–3555` 展示 BeforeTool 先于执行工具，`CustomResult` 能短路实际调用，AfterTool 能替换回执。 `agent/invocation.go:1037` 提供关闭工具参数 JSON 修补的 Run 选项。标准函数工具在 `tool/function/function_tool.go`。 | 使用普通有类型回执反馈不适用或候选更新。业务回执的非成功状态不是 Go error。SDK 本身对技术错误可生成内部错误事件，B 主动终止且保留错误原因，不依靠模型自行修复数据库。 |
| 有条件停止 | `tool/callbacks.go:116–136` 声明 `AfterToolResult.SkipSummarization`，`internal/flow/processor/functioncall.go:380–384` 收到该标记将 EndInvocation 置真。 | 仅已确认提交时动态开启，重选回执保持 false。固定工具 `WithSkipSummarization(true)` 会把可恢复结果一起截断。SDK 普通终止文本没有已验证的续跑机制，不当作终态提交。 |
| SDK 限流与预扣 | `agent/llmagent/option.go:810–839` 的限制按 invocation。 `llmflow.go:2456` 模型入口计数；`functioncall.go:313–334` 以含 tool calls 的消息计一次迭代，不是逐个工具。 | B 在唯一一次 Run 设置 `WithMaxLLMCalls(6)` 和 `WithMaxToolIterations(4)`，分别限制 SDK 模型调用与工具迭代。S-T17 的整轮 6 次逻辑生成和 4 次工具尝试在实际执行前另行预扣，任一额度用尽后拦截下一次相应调用。每次已进回调的 `finalize_turn` 计一项工具，包括被拒和要求重选。明确不启用末次无工具总结，回调也不重建限额。串行配置无法阻止模型在同一响应附多个工具，B 的响应包装在 SDK 执行前拒绝整条非法信封。 |
| 重试、取消和日志 | `agent/llmagent/option.go:1565` 与 `tool/retry.go` 表明 SDK 工具重试策略可选。 `model/openai/openai.go` 由供应商客户端发起 Completions 调用。现有 S-T11 刻画显示一次模型逻辑调用可能包含多次请求。 | 保持无 SDK 工具重试。运输重试单独追踪且受轮次时限。关闭额外总结与 compaction 的模型路径，避免注册带嵌套模型的工具。SDK 错误路径可记录工具参数，正式 B 诊断必须以脱敏设置验证，不存原话、密钥或私有推理。 |

当前代码审计仍见旧路径和受控 B 共用的限制入口。启动入口走旧版 A。受控 B 的 `loadDialogContext → ReadCandidateProfile` 仍读旧自由文本，`phaseToolResult → phaseCandidates → SearchForPhase1` 会读取旧资料状态，并可因为 `exclusions` 或 `RestrictionCheckRequired` 返回 `dietary_evidence_missing`。这些是实现差距。S-T12 获批后以 B 的普通偏好适配与能力说明替代这些依赖。旧版 A 的原有解析和拒绝无依据事实照常运行。

### S-T12 Phase 1B 实施（受控验收）

1. 先通过正式聊天路由复现 RED，旧受控入口首次遇到不合法参数就中断。依赖 S-T17 的外层执行器和共享预算，接入 B 的一次 SDK Run，非法结构返回关联的工具回执。对应 AF-AT35、AF-AT36、AF-AT38。
2. 在该 Run 装配本人历史、卡片快照、普通口味上下文及已提交的 B 当餐条件。用带版本的补丁和精确引文查 SQLite、验证预算与推荐目标，保留空集、缺证据与技术故障的区别。对应 AF-AT31–AF-AT34、AF-AT39、AF-AT43、AF-AT44、AF-AT47、AF-AT48。
3. 复用菜单事实读取组件，校验当轮事实凭据、选择提议及 Phrase ID，形成受控的结构化终态。第四次工具调用仍可提交。工具纠错与参数校验均在同一 SDK invocation 内完成。对应 AF-AT35、AF-AT36、AF-AT38、AF-AT42、AF-AT46。

已核对的差异与交接点如下。

- `NewPhase1BDialogue` 是受控的 B 入口。合法 Proposal 产出供后续核验的数据，路由目前以既有失败契约结束，历史和重放没有未核验正文或卡片。S-T14 接入同一事务中的最终核验、菜单变动时的单次重选、持久化及 SSE 发布。当前代码不进行生产切换。
- 普通口味字段已能作为当餐条件或只读上下文。长期偏好的生产写入及可信存储、跨会话导入的确认承载仍待负责人确认。受控 S-T12 对缺确认的导入回澄清，不导入状态。当前用户消息作为条件变更依据，持久化的待确认来源仍需后续接线。
- S-T16 验证真实 DeepSeek、React、兼容性与上线门槛。S-T12 仅使用可控模型和临时 SQLite，保留旧入口及公共 HTTP/SSE 契约。
- S-T12 复审回归（AF-AT32/33/34/36/42）。同轮重查更新查询凭据，但沿用此前来源校验通过的当餐条件；明确修改仍须核对来源。点击菜品卡查现价以已验证的餐厅、菜品及已给定规格为准。工具收到冲突 ID 时在查询前返回冲突回执，不生成 `fact_id`。两项经正式路由与可控模型复现、修复后通过定向回归，等待独立复审。
- S-T12 目标日期变更（AF-AT33/34/44/48）。仅在 B 的 `bindSearch` 和 `search_menu` 接入经来源校验的校园本地日期，用目标日构造餐次时间传入 SQLite 菜单查询。未指定日期的新餐取校园今天；重查与换批继承当餐日期。“改成今天”只更新日期。未来结果依据收录菜单和营业安排，无法确认目标日实际供餐或库存。以周五、周六营业对照和预算边界做正式路由回归；跨轮验收预置状态，S-T14 核验和发布仍单独实施。

- [ ] **RED**　从正式 Handler 进入专用可控 B，先写 AF-AT31–AF-AT34、AF-AT36、AF-AT38、AF-AT42–AF-AT45、AF-AT47/48 的夹具。固定六种语句的结构化调用，对照入参相同却因 Go 语义规则变更的现状。脚本读取真实 SDK 工具消息决定纠正，禁止假模型绕过 SDK。记录 Runner 构造和 Run 次数、历史写入及工具计数。
- [ ] **GREEN**　在 `internal/agent/dialog.go` 与 `model.go` 分开 B 装配与一次 SDK 执行入口，`provider.go` 只保留同次调用的校验包装。在 `phase_menu.go`、`phase_menu_conditions.go`、`menu_protocol.go` 引入冻结稿中的结构化条件、版本校验、`not_executed` 和终态工具声明。使用精确引文执行普通当餐变更，重复匹配须凭相邻上下文唯一定位。当前会话的当餐状态与长期资料分别授权。已经展示条件的跨会话导入继续走独立确认。B 单独接入当次选择，并断言选择及普通查询不写实际饮食记录或长期喜好。只核对普通偏好的归属、来源及版本。本人明确要保存时允许专用写入。旧过敏文本不改写，B 不套用旧 `restriction_check_required` 或 `dietary_evidence_missing` 门槛。明确长期偏好的语义授权单测验收，生产专用写入是否并入本任务待审批。按 AF-B-D06 接入 1–3 道与缺省 3 道，换批继承当餐目标，核对长期资料零写入。把 B 的 SQL 及状态读写从 A 语义层下面提取。拟在 `dialog_facts.go`、`meal_followup.go`、`restaurant_facts.go`、`venue_compare.go`、`choice.go`、`resume.go` 建 B 可用的结构化适配器，既有 A 包装继续运行。未接通 S-T14 时受控入口可显示工具往返证据，不能发布事实或推荐成功。
- [ ] **REFACTOR**　B 对用户原话保持为模型输入和来源核对，把 Phase 1B 终态的社交输出限制为结构化 `phrase_ids`，完整发布校验安排在 S-T14。对履约状态用确定性验证，专门审计 profile 自由文本、选择、上下文指代、换餐和故障分支。运行 `go test -race -count=1 ./internal/agent ./internal/platform/httpserver` 及 A 旧用例。回滚只撤销新的 B 接线，A 工作区和旧数据可继续运行。

### S-T14 Phase 1B 接线（受控验收，待独立审查）

- [ ] **RED**　正式路由新增 AF-AT35、AF-AT37、AF-AT39、AF-AT41、AF-AT43、AF-AT46/48 断言，覆盖同一 Runner 的重选回执、第二次变化、四次工具耗尽、伪造正文、Phrase ID 非法组合、普通偏好与资料改版、能力说明与普通澄清、SQLite 写锁与提交前取消、COMMIT 成功后的异常读回和公开状态一致。注入并发更新、读写失败、未执行回执及真空集。
- [ ] **GREEN**　在 `internal/agent/phase_menu.go`、`recommend.go`、`internal/menu/search.go` 复用有类型的事实读取、候选筛选与渲染。 `internal/conversation/finish.go` 提供同事务内部写入能力，`internal/platform/httpserver/turn_executor.go` 将受限的提交协调器交给 B 最终工具。获取写保留权、首读取一致事实、校验引用与授权、渲染和事务提交。复用同一快照重验预算、普通排除、适用偏好及资料版本。按 AF-B-D03 验证 Phrase ID、无插值的封闭组合与已核验事实，只用固定短句及 Go 渲染正文，不新增模型调用。组合非法由原 Run 处理回执。回滚事务后才能返回重选回执。AfterTool 以持久化结果决定正常停止。COMMIT 不确定时按原轮次 ID 读回。 `messages.go` 仅在合法 `finalize_turn` 已成功持久化时，从已提交结果发布 B 正文及终态。
- [ ] **REFACTOR**　用默认 journal 与 WAL 演练两连接并发，重新执行 S-T17 的状态读回及断线保护测试。防止旧后置提交再次写成功。使用 `go test -race -count=1 ./...`，对照 A 的历史、SSE、选择和写入。停用 B 仅影响后续新轮次，保留旧编号定位、全量历史及已有状态。上线前需落实跨会话导入确认、普通偏好来源及 Phrase ID 呈现。

受控 B 的 `finalize_turn` 已接入绑定原请求和账号的事务协调器。最终工具先取得写保留权，再在同一事务读取菜单、偏好约束、反馈与事实来源，生成正文、卡片与当餐状态。核验发现候选失效时先回滚，再按共享预算向原 Run 返回替代查询凭据。确认提交后 SDK 结束，worker 和 HTTP 出口各自读回持久化状态；不确定的 COMMIT 由 S-T17 按原请求 ID 裁定。

正式路由回归保留原有 20 个 S-T14 场景，另覆盖提交后的跨轮换批和历史卡问价、较新的当餐版本保护、现价凭据撤销、普通排除复核，以及提交后的取消。长期普通偏好的可信存储、B 口头选择写入和生产入口切换仍按各自审批及发布门处理。

### S-T16 Phase 1B 验收及发布门

- [ ] 复用原 S-T16 的 Go、React、正式 HTTP/SSE、定位、幂等及改回 A 的发布检查，加入 AF-AT31–AF-AT48。
- [ ] 按 AF-AT40 冻结不少于 200 个独立场景，并按语义理解与动作同时正确核算总体 ≥95%。将原 24 个过敏类场景改为普通饮食偏好与条件理解。逐主分类汇报通过数、总数、通过率、失败场景和四类红线计数，分数门仍使用总体通过率。表达变体不计入独立分母，按 AF-AT40 另计组内鲁棒性。高风险复跑按获批方案逐次记录。硬约束、用户授权、数据隔离、公开事实零违规。记录自然表达、工具订正、恢复和延迟，可控模型契约结果和真实回归分开。
- [ ] 核对 AF-B-D01–AF-B-D06 的审批与实施证据。确认交互与 Phrase ID 目录须完成评审，结构化事实、选择、输出及已知失败须通过验收，同时评估真实模型发布门。未达标时正式入口继续运行旧版 A。
