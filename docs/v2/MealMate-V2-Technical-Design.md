# MealMate V2 技术设计

总体方案已批准，切片一约束已冻结 · 2026-11-29 · 依据 PRD V1.0 §3–17 与 11 月 29 日《MealMate V2 项目交接与工程审计》（本机交付件 `output/MealMate-V2-Audit-20261129.DcYh4J/MealMate-V2-Project-Audit.md`）。本文的 **已核实** 指锁定源码或审计中的实库证据，**设计** 指 V2 拟实施的契约，**实验 E1–E6** 已在开发入口、隔离 SQLite 与可控模型上实跑，结果见[切片一验证记录](MealMate-V2-Slice-1-Validation.md)。迭代日期、测试与代码落点见[实施计划](MealMate-V2-Implementation-Plan.md)。

## 1. 从一句话到一份可信推荐

用户说“午饭三十以内，最好不要米饭”。模型可以先查菜，也可以先找餐厅再读菜单。工具只接受结构化条件，Go 用同一套菜单服务查询。提交前，Go 从固定目录快照复核所选规格与价格，并确认仍符合当前输入和条件。用户直接打开 Explore 时，同一个菜单服务立即返回目录结果，全程零模型调用。

```mermaid
flowchart LR
    Web[React 桌面工作区] --> API[Go net/http]
    API -->|Explore / 详情| Catalog[Catalog 菜单服务]
    API -->|发消息 / 追加 / 取消| Runs[Run Manager]
    Runs -->|一个 Run| SDK[tRPC Runner + LLMAgent]
    SDK <--> DS[DeepSeek]
    SDK -->|原生 tool call| Exec[注册表与执行器]
    Exec --> Catalog
    Catalog --> CDB[(只读 Catalog SQLite)]
    Exec -->|记录观察| RDB[(可写 Runtime SQLite)]
    Exec -->|带 Call ID 的观察| SDK
    Exec -->|finish| F[Finalizer]
    F -->|同一快照复核| CDB
    F -->|原子提交| RDB
    RDB -->|已提交事件 / 历史| API
    API -->|SSE| Web
```

| 模块（V2 拟建于 Go `internal/v2/`） | 负责的决定与边界 |
| --- | --- |
| `httpapi`、`identity` | 解析身份与请求、校验所有权、幂等受理、转发已发布事件。认证后的主体从服务端注入。 |
| `runs` | 每个会话最多一个活跃 Run。维护 `run_id → Runner/取消函数`、输入序号、预算和订阅。服务单实例，断开订阅与停止任务分开。 |
| `runtime`、Model Provider | 一次 `Run` 交给一个 `LLMAgent`。DeepSeek 决定意图、工具顺序、是否追问及候选。Provider 使用 SDK 的 OpenAI 兼容适配器与服务端密钥，受控模型实现相同 `model.Model`。 |
| `tools`、Observation | 注册声明、权限、参数和限额检查，调用服务，记录真实执行状态以及引用。SDK 把观察送回模型。工具和 Go 回调均不再启动模型。 |
| `catalog`、`preferences` | Explore 与工具共用查询及有效性规则。当前请求的筛选、会话内临时偏好、已授权长期偏好各有作用域。只有显式的偏好管理用例可以写长期项。 |
| `finalize`、持久化 | 校验当前轮、输入版本、实体与证据，从同一批事实生成正文、卡片或比较表。成功事务同时产生可重放的公开结果。 |

## 2. 数据库初始化与复用

**已核实。** V1 源快照有 11 家餐厅、831 条菜、831 个规格和 18 条 `review_hold`。V1 的 `food.variants_json` 保存原始规格及记录价，全库 831 个规格均有记录价。原始菜单有 35 组重名、104 种分类。菜品成分、制法、标签及别名在本批均为空。69 条商品图具有非占位 HTTP(S) 地址形态，可用性未逐条联网核实。两家店明确标注校外。V1 的 `ReadDetail` 可读停用菜，`ReadRestaurantMenu` 可包含待核对菜，旧搜索预设营业与推荐条件。V2 目录和推荐各自定义可见范围。[V1 菜单结构](../../hkustgz-mealmate-server/migrations/001_menu.sql) · [详情](../../hkustgz-mealmate-server/internal/menu/detail.go) · [目录](../../hkustgz-mealmate-server/internal/menu/restaurants.go)

**设计。** Python 离线初始化 Catalog SQLite。Go 启动时验证已发布目录并打开只读快照，另开可写的 Runtime SQLite 保存会话、运行状态和结果。两个连接的核验与提交边界见 §5。

1. 取审计中的 `MealMate-V1-Integration-20261126.qHo74L/baseline.db` 作为菜单来源。以显式列清单只读提取餐厅、商品与来源，再按冻结 Inventory 复核拆分、移出、名称、规格价格和审核状态。以冻结版本为底稿，最后应用独立 Approval Overlay。三条兰州双人套餐在底稿为 `pending`，覆盖后为 `confirmed`。若以后使用活库，先取得 SQLite 一致备份。[导入顺序与覆盖](MealMate-V2-Import-Mapping.md)
2. V2 保留 `restaurant`、`food` 以及原 `code`、稳定 ID、停用标记和 `review_hold`。**`food_variants` 是 V2 运行时规格、价格与规格启用状态的唯一来源。** Catalog 和 Finalizer 从同一规格行读取。V1 `food.variants_json` 随源快照保留，仅作为离线导入与审计的来源凭据。面向接口的规格数组由规格行组装。`seed_manifest` 记录源、冻结底稿、覆盖摘要和三张目录表按主键排序的规范化摘要、版本及计数。目标使用新的临时文件。[V2 表结构](MealMate-V2-Database-Schema.md)
3. 检查 `quick_check`、`foreign_key_check`、ID 唯一性、店→菜→规格归属、价格精度和来源定位。源层核对 11/831/831/18，目标层核对 11/857/857/18，依次为餐厅、商品、规格及 hold。现有 857 条保留原 CSV 行号及工作簿摘要。数据库中两个字段均可空，未来没有对应表格来源时使用可回查的 `sources_json` 证据。确认目标只含目录表和清单，再原子发布新库。重新初始化使用另一个目标。[导入校验](MealMate-V2-Import-Mapping.md)
4. Slice 2 Phase 2 目录使用原菜名、`food.category` 和已收录的 `food.aliases_json`。按 `food_id` 保存人工确认的八种 `meal_role`，并用 `item_type` 与 `serving_scope` 表达售卖形态及适用人数。分类浏览返回原始分类与“其他/未分类”，门店信息沿用已收录地址。缺失图片用占位，未知地址、价钱和规格名分别留空。
5. 推荐要求店、菜、规格均启用且归属一致，商品通过 `review_hold` 检查，并属于人工确认的一人正餐。多人与附加项按结构化字段过滤。同名菜保持独立 ID。营业按目标日期和 `Asia/Shanghai` 时段核验，缺少记录时标为未知。规格价存整数分，零价与无价分别处理。偏好依据已核实分类、标签或用户选择的实体匹配，明确排除条件需要可核对的证据。实际库存须有独立证据。

**Phase 3 固定目录（D1，P3.1A）。** 启动时从已打开的发布文件复制到进程私有的临时目录，复制与 SHA-256 使用同一字节流。摘要符合配置后，SQLite 以 `mode=ro&immutable=1` 打开该快照并验证 Schema。查询、最终核验、连接池重连均读取这一份快照。启动时仍拒绝源路径持续变化及日志侧文件。正常关服在查询与事务退出后关闭目录连接池并删除快照，启动失败也清理快照。Runtime 写入单独的数据库。[只读目录装配](../../hkustgz-mealmate-server/internal/v2/catalog/open.go) · [P3-AT01–02 读取与路径替换回归](../../hkustgz-mealmate-server/internal/v2/catalog/read_contract_test.go)

P3.2A 的 Runtime 采用追加式 Migration。先验证既有 Runtime 的 `application_id`，再在同一事务内安装结构化存储并将 `PRAGMA user_version` 从 0 推进到 1。新旧 Runtime 共用这步迁移。版本号独立于 Catalog 文件与公开结果版本。迁移失败时保留旧版本和原有 Calculator 数据。保留数值型 `v2_observation` 及现有表。餐饮使用 Run 所属的 `v2_catalog_observation`、`v2_constraint_state`、`v2_constraint_change_audit` 和 `v2_recommendation_result`。复用 `v2_run` 的助手消息与终态、输入和调用账本及 `v2_event`。[Runtime 存储契约](P3.2A-Catalog-Agent-Tools-Contract.md#122-additive-runtime-storage)

**后续 Catalog 扩展（Slice 5）。** `catalog_map` 放到 Slice 5 的分类与中英检索扩展。这一阶段再将经人工核实的店内分类、餐厅区域和中英文别名按实体 ID 或原始键建映射，并记录语言、规范值和来源。Phase 2 的初始化、目录读取和最终核验均以已定义的目录表和 `seed_manifest` 为依赖。[实施计划](MealMate-V2-Implementation-Plan.md)

| V2 产品数据（逻辑结构） | 最小关联与约束 |
| --- | --- |
| `principal`、`auth_session` | guest/account 类型；账号用户名唯一、仅保存加盐密码哈希；会话凭据存摘要及失效时间。游客 cookie 对应随机主体。 |
| `conversation`、`message` | `owner_id`、标题、语言、任务状态和版本；消息有会话内递增 `seq`、原实体引用、`run_id`。助手正式正文读取终态快照。 |
| `run`、`run_input` | `run_id`、会话、`client_message_id`、请求摘要、状态、已接收/已送入模型的输入版本、结果或错误；唯一 `(conversation_id,client_message_id)`，活跃状态部分唯一索引。追加有独立 `client_input_id` 和唯一序号。 |
| `observation`、`run_event` | 观察按 `(run_id,tool_call_id)` 唯一，记录输入摘要、状态、`obs_id`、约束版本、实体/规格与最小证据；公开事件键 `(run_id,seq)`。终态结果、消息、上下文和终态事件同事务。 |
| `preference`、`preference_proposal` | 逐项记录所有者、内容、来源消息、授权/撤回时间、版本；提议有待定/同意/拒绝状态。登录账号可管理。历史自由文本与旧反馈不自动导入。 |

这些表只用于 V2。Agent 没有维护菜单的工具。公开字段用白名单，来源中的内部备注不直接返回。SQL 只在离线管道更新菜单；在线工具通过只读业务接口，终态事务允许写的表限定为会话及运行记录。

## 3. 锁定 SDK、上下文与运行控制

**已核实。** [完整 Go 的版本锁](../../hkustgz-mealmate-server/go.mod) 为 `trpc.group/trpc-go/trpc-agent-go v1.11.2`。下表行号对应该 tag；“源码支持”与“在 MealMate 装配中跑通”分别验收。[固定版本公开 API](https://pkg.go.dev/trpc.group/trpc-go/trpc-agent-go@v1.11.2/runner)

| 能力 | v1.11.2 实际行为 | V2 决定与切片一实验 |
| --- | --- | --- |
| 模型、工具与回执 | `NewRunner` 返回 `runner.Runner`；`Run(ctx,userID,sessionID,message,opts...)` 返回事件通道。工具执行上下文与结果保留提供方 `toolCall.ID`，普通结果序列化为 `role=tool, ToolID=原ID`。 | 每 Run 一个 Runner、一次 Run；构造后断言 `runner.SteerableRunner` 接口；显式 `agent.WithRequestID(run_id)`，同时记录独立 `invocation_id`。E1 用上一步才生成的值核对下一次真实 SDK 模型请求和工具 ID。[Runner](https://github.com/trpc-group/trpc-agent-go/blob/v1.11.2/runner/runner.go#L222) · [工具执行与回执](https://github.com/trpc-group/trpc-agent-go/blob/v1.11.2/internal/flow/processor/functioncall.go#L3434) |
| 终止 | `AfterToolResult.SkipSummarization` 可使工具结果设置 `EndInvocation`；空步、最终模型回复也可结束 flow。 | 仅持久化的 `finish` 成功时跳过总结；可纠正的调用返回普通观察，留在原 Run。E1/E4 验证无第二个 Runner、无提交的普通文本/通道关闭不能构成成功。[终止判断](https://github.com/trpc-group/trpc-agent-go/blob/v1.11.2/internal/flow/processor/functioncall.go#L382) |
| 追加 | `runner.SteerableRunner.EnqueueUserMessage(requestID,msg)`；关闭或未知的活动请求可返回 `ErrRunNotFound`。FIFO 在下一次模型循环开始前 drain。SDK 的 consumed 扩展标记只有状态，无业务消息编号。 | 按 `run_id` 鉴权和入队。为每条消息编码独立 `input_seq`；用**模型适配器收到的实际请求**绑定版本，提供方响应单独记证，禁按文本相等去重。E2/E3 分别验证工具执行中追加，以及追加与 `finish` 同时发生。[队列入口](https://github.com/trpc-group/trpc-agent-go/blob/v1.11.2/runner/runner.go#L1034) · [安全边界](https://github.com/trpc-group/trpc-agent-go/blob/v1.11.2/internal/flow/llmflow/llmflow.go#L387) |
| 取消 | `ManagedRunner.Cancel(requestID)` 返回是否找到活跃请求。`WithDetachedCancel` 会改变父取消传播；`WithMaxRunDuration` 与更早父 deadline 共同限制执行。取消可使 flow 直接退出。 | 从 Service Context 派生 Run Context，保持父取消传播。浏览器连接只控制订阅。E5 验证工具/provider 观察 `ctx.Done()`、服务关闭以及持久化结果。[SDK 生命周期](https://github.com/trpc-group/trpc-agent-go/blob/v1.11.2/runner/runner.go#L1015) |
| 预算与错误 | `WithMaxLLMCalls` 按 invocation 计模型调用，`WithMaxToolIterations` 按含工具的模型回复计步，一步可有多个调用。未知工具在进入 `BeforeTool` 前解析；SDK 可修复 JSON、记录原始参数。 | 计数包住完整模型请求/原生工具提议，每个调用独立预留额度，含错误工具及 `finish`。E4/E6 证明计数、重试和日志脱敏。禁参数自动修补、并行工具、附加模型循环。[限额选项](https://github.com/trpc-group/trpc-agent-go/blob/v1.11.2/agent/llmagent/option.go#L810) · [工具解析](https://github.com/trpc-group/trpc-agent-go/blob/v1.11.2/internal/flow/processor/functioncall.go#L2687) |

**上下文。** SQLite 是会话记录的权威来源。每次建立空的 SDK 工作会话，以 `sessionID=run_id` 隔开临时轨迹；Go 组装当前会话最近的已发布问答、排序后的展示对象及源消息、当前任务与约束版本、登录用户已授权的偏好、校园时间与用户当前输入。截断旧对话时保留被指卡片与生效条件。历史问价和现价都绑定原餐厅、菜及规格。SDK 的 `WithMessages` 仅为空 session 播种一次，`WithInjectedContextMessages` 可装入本 Run 的结构化背景。当前消息只进入一次；按模型请求抓包核对。以统一模型读取中英文、增量修改和历史指代；Go 仅核对结构、引用、状态和来源。

**运行与追加。** 受理事务保存消息和 `running` Run。追加先持久化客户编号与递增版本，再进入 SDK 队列。每次模型请求核对用户信封内的序号和随机凭据，记录本地分发版本。返回的 Call ID 绑定产生它的请求。`finish` 只接受该请求版本、最新已受理版本和实际分发版本三者一致的提议。版本落后返回 `input_changed`，让模型在同一 Run 处理新输入。终态已确定后新追加返回 `409 run_closed`。

**输入状态。** 前端从追加回执、Run 快照的 `inputs[]`、历史用户消息，以及 SSE 的 `accepted` / `input_state` 读取 `delivery_state`。旧 `state=applied` 与 `applied_rev` 仅表示本地适配器请求进度。`response_received` 表示包含这条输入的某次请求已有完整提供方答复。业务提议的有效性、模型是否理解用户各自独立。

| 可观察状态 | 证据 | 建议页面文案 |
| --- | --- | --- |
| `accepted` | 服务端已持久受理，可能仍在队列 | 已发送 |
| Run 活跃，收到 `progress(stage=model_request)` | 工作线程已发起逻辑模型步骤 | Agent 正在处理 |
| `dispatched` | 输入进入本地模型适配器的请求，远端收讫未知 | 新条件已进入模型处理流程 |
| `response_received` | 收到该请求的完整助手响应，业务核验尚可拒绝该提议 | 已收到模型响应 |
| `undelivered` | Run 结束时，该输入仍在队列 | 新条件未送达 |
| `uncertain` | 已分发，终态前缺少有效响应凭据，或历史库仅存旧 `applied` | 新条件送达状态不确定 |

**终态恢复。** 执行中的 Run 由 active 表持有 SDK Session。Runner 退出后释放执行资源，将原 Run ID、归属和预期终态转交收尾任务。每轮均读回数据库，包括工具声称已经成功的轮次。若工具自报成功而行仍活动，则以 `failed/missing_finish` 收尾。首次核对时为 `settling`。SQLite 暂时不可写或无法读回时进入 `recovering`，服务存活期间按退避重试。追加在此期间返回 `503 settlement_pending`，带 `Retry-After`。若快照仍为 `running` 且含 `settlement_phase`，页面显示“正在保存结果”。单次事务尝试受独立 250ms 截止时间约束，重试间隔从 25ms 增长至最多 1 秒。关服停止后续重试并等待退出。下次启动通过已持久的 Run 行恢复，遗留活动轮次收尾为 `failed/server_interrupted`。成功和先前已终结的行只读回。

**开发工具。** `runtime.Config.Tools` 是受信 Go 装配提供的定义列表，控制 SDK 可见声明、参数预检和执行。默认集合为空。测试和要求 `-dev-calculator` 的本地命令显式调用 `WithDevelopmentCalculator`，成对注册 Calculator 及其算术 `finish`。后续业务工具通过自己的定义注册。

**预算建议值。** 切片一初值为每 Run 8 次逻辑模型调用、8 个独立工具提议（含 `finish`）、1 次核验后重选、45 秒总时限。用 SDK 双限额兜底，模型适配层预留每次模型调用及每批工具额度；重复调用也计尝试，执行按 Call ID 去重。模型每份响应最多一个工具调用。完整响应在 SDK 派发前计数并预检；多调用整批拒绝，finish 单独调用。可恢复校验用普通回执纠正；无法安全配对的畸形协议以明确错误结束。SDK HTTP 重试单独计数，初始禁自动重试，超时继承剩余时间。额度不足不得再查或新开 Run；切片三根据真实任务完成率和耗时调整这些工程初值。

## 4. 工具契约

Catalog 工具结果统一为 `{status, obs_id?, input_rev, data, code?, warnings, next_cursor}`。`status` 的取值为 `ok`（实际查询或执行成功）、`empty`（实际查询后确认无匹配）、`insufficient_evidence`（已读数据但证据不足）、`not_executed`（参数、权限或引用阻止执行）。技术错误另作受控可重试错误或 Run 失败。业务未知用 JSON `null`，空集合用 `[]`，无后续页时 `next_cursor` 为 `null`。被拒绝的调用省略 `obs_id`。已执行且证据不足的查询保存带 `obs_id` 的诊断观察，授权范围见 §5。观察 ID 由服务端生成，绑定主体、会话、Run、Call ID、输入版本、约束版本、目录摘要、查询范围及对象。相同 Run、Call ID 和规范化参数重交付可复用原回执，参数改变报协议冲突。过期观察回放保留原版本，不能授权新版条件下的 `finish`。

Catalog `finish` 在确认 Runtime 提交后返回 `status: "ok"` 和持久化结果引用，并由执行器发出 SDK 内部的 `committed` 信号。`committed` 不属于 Tool Receipt 的状态枚举。详见 [P3.2A 工具契约 §3 和 §5.5](P3.2A-Catalog-Agent-Tools-Contract.md)。

菜品详情引用为 `{restaurant_id, food_id, variant_id?, source_message_id?}`。查菜单引用采用表中独立形状。Slice 3 Task 3.1 在菜品详情中通过 `source_message_id` 绑定同会话的历史推荐结果。用户附带的单个实体优先约束本次指向，冲突返回 `entity_conflict`。比较可以引用当前会话中多条已核实候选。P3.2A 筛选使用原始 `category`、名称或已收录别名、精确 ID、整数分价与带时区的 `at`，规范化分类、菜系、区域及按类型排除留待后续。

查询可收窄当前条件。`search_dishes` 和 `search_restaurants` 共用服务端 Run Constraint State，显式变更使用 `changes[] = {field,op:set|clear,value?,source_input_seq}`。省略即继承，`null` 不代表清除。Go 验证输入归属、字段、版本与操作，再在 Runtime 原子应用整组变更并递增版本一次。事实询价只读。模型理解自然语言条件，真实表达评测验证这一点。搜索依据来自原名、已核对别名、分类、预算及指定餐厅。默认取 3 项，最多 5 项。
同会话后续 Run 从已提交、同 Catalog 摘要的条件状态继承预算等字段。用户明确要求换批时，模型只提交结构化换批意图，Go 从同会话既有推荐结果提取排除的 `food_id`。旧消息用于对话理解。本轮修改条件仍以本轮已受理输入为来源。

游标绑定 Run、工具、查询范围、排序键、页大小、输入版本、条件版本和 Catalog 摘要。失真或跨范围的游标返回 `invalid_cursor`。同 Run 同工具的合法游标在输入、条件版本或目录摘要变化后返回 `stale_cursor`，版本检查先于有效筛选检查。拒绝发生在目录查询和条件更新前。[完整检查顺序](P3.2A-Catalog-Agent-Tools-Contract.md#34-cursor-binding-and-rejection-order)

| 工具 / 权限 | 输入 → 输出 `data` | 业务、错误与首要测试 |
| --- | --- | --- |
| `search_dishes` · guest/account 目录读 | `{purpose:discover或recommend或alternatives, filter?, changes?, cursor?, limit?}` → `{items:[{ref,name,variant_label,price_fen,category,match,evidence}],total?,effective_filters}` | 探索允许无预算；推荐应用单餐资格，预算筛每个规格。`alternatives` 仅在已执行的同版查询确无完全匹配后使用，返回带 `unmet` 的独立集合，不修改原筛选。分页稳定；换批排除已展示 `food_id`。测等价中英条件、15.00/15.01/空价、只有单点白饭、实际空集与证据不全。 |
| `search_restaurants` · 目录读 | `{purpose:discover或recommend或alternatives, filter?, changes?, restaurant_ids?, cursor?, limit?}` → `{items:[{restaurant_id,name,area,address,hours_state,eligible_dish_refs,menu_count}],effective_filters}` | 指定店 ID 优先。预算或菜品条件须有符合条件的代表规格。显式 `changes[]` 与查菜共用 Runtime 条件状态及原子版本更新。菜单数只计当前收录的可见商品。 |
| `get_dish_details` · 目录读 | `{ref,variants:original或all,as_of:current或shown}` → `{ref,category,image_url,description,variants:[{variant_id,label,price_fen}],source_refs}` | 核对店、菜及规格 ID。`shown` 从准确的历史消息读取原卡事实，`all` 也仅限原卡已展示规格。引用历史消息查询 `current` 时先核对原卡，显式 `all` 才列该菜当前有效规格。 |
| `get_restaurant_menu` · 目录读 | `{restaurant_id?,ref?:{restaurant_id,obs_id},at?,cursor?,limit?}` → `{restaurant,hours,groups:[{category,items}],total,total_scope}` | 精确 ID 可单独使用。Go 验证观察属于当前 Run 且包含所引餐厅，显式 ID 与有效引用冲突时先拒绝。默认每页 20 个 food，最多 50 个，超出范围返回 `invalid_arguments`。每个 food 携带全部有效规格，`total` 计符合可见范围的 food 总数。历史卡片引用延后。 |
| `finish` · 当前 Run 终态权限 | `{kind,refs[],alternative_refs?,reason_codes?,comparison?,issue?,knowledge_obs?,locale}` → 成功回执的 `data: {run_id,result_ref}` 或纠正回执 | `kind` 取 `recommend/search/compare/detail/clarify/no_results/knowledge/chat`。`no_results` 只接受同一输入版本下已执行的 `empty` 观察，证据不足用 `clarify`，其 `issue` 恰好为 `{obs_id,code}`。`refs` 项为 `{obs_id,entity_ref?}`，`alternative_refs` 只接受替代观察。比较为 `{dimensions,preferred_ref?}`，由 `refs` 给出比较对象。问候用本地化短语，知识答案引用通用知识观察及来源。模型只提交引用与提议。 |
| `web_search_food` · 用户主动询问通用知识 | `{topic,question,source_input_seq}` → `{snippets:[{claim,source_url}],scope:general_food}` | 仅食材常识、制法、菜系、风味、文化。最小查询发送固定检索供应商，不上传账户、对话或门店资料。网络错误明确告知；来源与通用说明同显，门店事实校验拒绝此类观察。测把通用菜谱冒充店内配方、网络失败。 |
| `get_user_preferences` · 已登录本人 | `{}` → `{version,items:[{id,value}]}` | 不接受模型自报用户 ID；可直接把已授权摘要放入上下文。测游客无权限及跨账号隔离。 |
| `propose_preference_update` · 已登录本人 | `{value,source_input_seq}` → `{proposal_id,state:awaiting_consent}` | 仅创建一条授权提议，重复 Call ID 幂等。用户独立点击同意或拒绝，Go 才应用；拒绝时保留当前会话条件。测拒绝、重放、并发版本和外部账号确认。 |

`clarify.issue.code` 初始支持 `price_unknown`、`price_not_listed`、`hours_unknown`。Go 核对该观察的主体、会话、Run、输入与条件版本、Catalog 摘要，要求状态为 `insufficient_evidence` 且同名 warning 由服务端记录。Go 依据核验后的 code 和 locale 生成文案。模型自由文本或无效 issue 返回 `invalid_arguments`，观察状态或 warning 不匹配返回 `invalid_observation`。[澄清输入及验证规则](P3.2A-Catalog-Agent-Tools-Contract.md#clarification-evidence)

五个首批工具共用运行循环，后三项在辅助切片接入。单独的“比较工具”暂不需要，模型可选择查询顺序，Go 由多条观察构建对齐的比较行。完整菜单或“给我全部”的结果用服务端确认的分页集合与可继续游标展示，不将全部菜名塞入上下文；只有覆盖全部匹配时才标记完整。

## 5. 核验、发布与恢复

Phase 3 遵循 D1 和 D2。目录工具和 Finalizer 共用一份按 SHA-256 校验的只读 Catalog 快照。Runtime 单独保存观察、条件、结果及事件。目录读取结束后，由 Runtime 的单一写事务提交终态。每个成功餐饮 Run 对应一份不可变的 `RecommendationResult`。Runtime 通过 Run 主键约束及只写一次的入口防止插入重复结果、更新或替换既有结果。历史、重放和恢复统一读这条记录。

Slice 3 Task 3.1 通过同会话的 `source_message_id` 读取这份不可变结果。`shown` 的价格、规格和餐厅信息来自原卡，无法确认的字段保留未知。Finalizer 再次核对来源，按原展示顺序生成历史比较，继续在 Runtime 原子保存 `text` 和 `items`。确认预算等条件继续适用，只有历史证据足以验证的比较对象才参与发布。详情和比较可以引用 `shown`，新推荐需要当前目录证据。[历史卡片工具契约](P3.2A-Catalog-Agent-Tools-Contract.md#slice-3-task-31-historical-card-extension)

```mermaid
sequenceDiagram
    participant UI as 浏览器
    participant R as Run Manager
    participant A as SDK 与模型
    participant F as 工具与 Finalizer
    participant C as 只读 Catalog 快照
    participant D as 可写 Runtime SQLite
    UI->>R: 创建 Run，再订阅事件
    R->>A: Run，绑定 run_id
    A->>F: 查询
    F->>C: 查同一份目录快照
    F->>D: 持久化已执行的查询观察
    F-->>A: 带 Call ID 的 Observation
    opt 用户在工具执行中追加
        UI->>R: 追加条件
        R->>A: EnqueueUserMessage
        A->>A: 在下一模型请求应用新输入
    end
    A->>F: finish，引用候选与观察
    F->>D: 读取当前 Run、条件版本与观察
    alt 当前目录事实
        F->>C: 只读复核所选规格及业务事实
    else 原卡显示事实
        F->>D: 复核源消息、实体和已保存的原卡事实
    end
    alt 引用或资格失效且可纠正
        F-->>A: 返回结构化纠正
    else 已确定公开结果
        F->>D: 复查版本，原子写入结果、消息、状态与事件
        D-->>F: 确认 COMMIT 或按原 run_id 读回已提交状态
        F-->>A: status ok 与内部 committed
        D-->>R: 已提交的终态
        R-->>UI: result，随后 done
    end
```

1. 接受 `finish` 时从 Runtime 读取观察及当前条件，校验主体、会话、Run、Call ID、输入版本、条件版本、目录 SHA-256、查询范围与候选集合。模型可选择对象、比较维度及理由代码。Go 从核验值生成中英文正文、卡片、比较表及有据的建议。问候和通用知识使用各自的结果类型。
2. 在生成观察时使用的同一只读 Catalog 快照复核餐厅、所属商品、规格、整数分价、营业、启用状态与单人推荐资格。核验结果用于检查已确认的硬条件。完成后释放目录读取资源，再开始 Runtime 写事务。锁竞争服从 Run deadline。SQLite 事务内的操作限于本地校验和持久化。[目录事实读取](../../hkustgz-mealmate-server/internal/v2/catalog/query.go)
3. 通过核验的候选才能进入结果。部分通过时发布有效子集并说明数量，全部失效且仍有重选额度时将纠正回执交回同一 SDK Run。`no_results` 依赖同一输入版本、有效条件及目录摘要下已执行且确认无匹配的 `empty` 观察。证据不足的 `clarify` 需通过 §4 的状态与 warning 双重校验，公开说明由 Go 生成，`items` 与 `alternatives` 均为空数组。数据库故障走受控错误或失败终态。价格未知的规格不能证明满足硬预算，替代项单列 `alternatives[]`，逐项保存 `unmet[]` 并保留原条件。
4. 在一个 Runtime 写事务内重新核对所有权和活跃状态，CAS 校验已受理与已应用的输入版本、条件版本及目录摘要。结果使用了已授权偏好时，一并复查对应版本。原子保存不可变结果、助手消息、Run 终态及 `result` 和 `done` 事件，并保存该结果依赖的展示顺序和任务状态。确认 Runtime COMMIT 后才返回 Tool Receipt 的 `status: "ok"`、发出 SDK 内部 `committed` 信号并发布已持久化结果。此前可传输已发生的工具进度，正式正文和卡片从提交后的记录读出。[Runtime 终态及读回](../../hkustgz-mealmate-server/internal/v2/runs/ledger.go)
5. **取消竞争**由最终持久化裁定。取消入口先登记停止意向并广播 Run Context，正在运行的工具可立即退出。终态更新互斥，只允许从活动状态迁移。取消的终态条件更新先于提交时，核验不能再写成功；提交前最后一次检查观察到取消也须回滚；若 COMMIT 已成功则取消返回已完成结果。COMMIT 已发出而结果未知时，在有界独立清理 Context 以原 `run_id` 读回，已完成则仅重放、已取消/失败则保留。读回明确仍活动才可 CAS 失败或取消，库暂不可读则保留轻量恢复任务，在服务生命周期内继续重试。SDK 通道关闭与超时均不能覆盖已提交结果。
6. 重启时先核对持久化终态，单实例独占服务后将遗留活动轮次 CAS 为 `failed/server_interrupted`，标记未消费追加消息。已完成结果在历史与重放中相同。失败后主动再试用新客户端编号和原实体引用。每次定位、重放、重试均重新校验所有权。

## 6. HTTP、SSE 与桌面应用

以下为 V2 新契约草案，统一 `/api/v2`；现有 `/api/v1` 保留原义。除目录外，所有资源都按服务端 principal 授权，不向调用方泄露其他用户对象是否存在。JSON 错误为 `{code,message,retryable}`。

| 操作 | 路径与最小响应 |
| --- | --- |
| 传统检索与详情 | Phase 3 实装 `GET /catalog/restaurants`、`/catalog/restaurants/{id}`、`/catalog/restaurants/{id}/menu`、`/catalog/dishes`、`/catalog/dishes/{id}` 和 `/catalog/dishes/{id}/image`。公开读取启动时核验的同一份 Catalog。列表为 `{items,next_cursor,total,catalog_sha256}`，支持对应的关键词、原始菜单分类、地址范围、价格与目录营业时段筛选。 |
| 身份与个人资料 | `POST /auth/guest` 幂等取得匿名会话；`POST /auth/register`、`/auth/login`、`/auth/logout`、`/auth/change-password`，`GET/PATCH /me` 读账号或设置界面语言。登录时轮换凭据，密码变更撤销旧凭据。建议游客身份用浏览器会话 cookie，游客历史同一会话可刷新恢复；登录后不自动合并匿名历史。 |
| 会话与定位 | `GET/POST /conversations`，`GET/DELETE /conversations/{id}`，`GET /conversations/{id}/messages?cursor=`，`GET /conversations/{id}/requests/{client_message_id}`。活动 Run 时删除返回 `409`，停止后可删本人的会话及其消息/状态。 |
| 发送、进度、控制 | `POST /conversations/{id}/runs` 输入 `{client_message_id,text,entity_ref?}`，返回 `202 {run_id,status,events_url}`。同一编号同内容返回原 Run，同编号异内容 `409`。`GET /runs/{id}` 定位；`GET /runs/{id}/events` 订阅；`POST /runs/{id}/inputs` 接受 `{client_input_id,text,entity_ref?}` 返回 `202 {seq,state}`；`POST /runs/{id}/cancel` 幂等，取消处理中返回 `202`，终态返回持久化状态。 |
| 偏好 | `GET /me/preferences`；`PATCH/DELETE /me/preferences/{id}` 带版本；`POST /me/preference-proposals` 提交手工新增项，`POST /me/preference-proposals/{id}/decision` 带 `{decision:accept或reject,version}`。手工新增也走提议与明确保存。游客可保留当次条件。 |

**流协议。** SSE 使用 `id: <run内递增seq>`、`event: <type>`、`data: <json>`，每条含 `run_id/conversation_id/seq`。事件为 `accepted`、`progress{stage}`、`tool_activity{tool,state}`、`input_state{input_seq,state}`、`result{message_id,kind,text,items,alternatives,comparison?,sources?}`、`error{code,retryable}`、`done{status}`。持久化后可分段传输已核验正文，初版直接发布一次 `result`。成功 `result→done(completed)`；失败 `error→done(failed)`；用户取消 `done(cancelled)`。事件可重复传输，客户端按 `(run_id,seq)` 去重。用 `Last-Event-ID` 或 `after=seq` 读后续；游标失效则取 Run 快照和消息历史。SSE 只作通知，断线后仍可读出终态。运行日志以 run/conversation/invocation/call/obs/input_rev 关联；不记录凭据、原始提示、私人偏好、内部推理或未过滤的 SDK 错误。

**目录范围。** REST `area` 仅投影目录原始地址已明确标注的校内、校园宿舍或校外归属，其余保留未知。餐厅自身分类尚无结构化记录，`menu_category` 按有可见菜品的原始菜单分类筛店。目录 GET 不创建 Run。聊天中当前正式 Fact 的无筛选餐厅目录，可用 Observation-only `finish search` 提交整份经 Catalog 复核的目录；显式实体引用继续按精确目标发布。[目录路由](../../hkustgz-mealmate-server/internal/v2/httpapi/catalog_discovery.go)

**前端接线。** `/` 的输入创建会话后跳 `/agent/:conversationId`，以同一个客户端编号自动发送一次。`/explore`、`/restaurants/:id`、`/dishes/:id`、`/profile` 为同页应用真实 URL，支持服务器 fallback、浏览器后退、Ctrl/Cmd+Click。会话滚动锚点与 Run 订阅位于页面之上。进入详情可携一个可移除的实体，返回原会话后由用户发送；从 Explore 进入且没有原会话时，建议点“在新会话询问”再创建。右侧消息流按菜卡网格/餐厅列表/比较表/详情渲染；桌面持久侧栏，平板或手机收起。中英文 UI 可切换并保存，Agent 按会话语言应答，餐饮名称保留原始数据。guest/account 使用 HttpOnly、SameSite、生产 Secure cookie，写操作校验 Origin/CSRF，登录/游客模型调用限流，凭据不进模型。具体文件、验收门和展示降级见[实施计划](MealMate-V2-Implementation-Plan.md)。
