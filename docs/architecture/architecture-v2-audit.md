# MealMate Agent V2 架构审计

2026-11-27 · 审计基线 `5d05450deb8e451efb81233d3863204f783bc553` · `refactor/mealmate-agent-v2-audit`

**建议先在 Go 进程内拆出清楚的 Runtime 边界，第一刀只拆一个只读工具的执行入口。** A 的可用性来自真实菜单、上下文恢复和服务端纠错三者的组合。先用现有 A 行为建立对照，再把这些职责逐项分开。V2 由 LLM 决定下一步，业务层继续决定什么数据可以读、什么价格可用、什么操作有权写。

## 1. 为什么从这个提交开始

| 提交 | 查到的证据 | 结论 |
| --- | --- | --- |
| `121872e` | A 的菜单对话、会话恢复和轮次保护进入代码。到 `5d05450` 之间后端只有 Markdown 变化。 | A 的最后一笔功能代码基线。 |
| **`5d05450`** | 是首次引入 Phase 1B 实现的 `a20155b` 的直接父提交。树中没有 `internal/agent/phase1b.go`，生产入口仍提供 `demo`、`menu` 和 `deepseek`。 | 本次审计和分支的源码基线。 |
| `371e979` | 上次 A 服务二进制的 Go 构建元数据明确标示该 revision，且 `vcs.modified=false`。启动脚本选用 `deepseek`。从 `5d05450` 到此版本，A 的启动入口、对话核心、模型适配文件一致，共用执行器、菜单读层及持久化已有 B 相关改动。 | 真实联调二进制来源。日志可以证明 A 路径在运行，整棵代码树已含 B。 |
| `56461c8` | `feat/react-web` 的前端重设计提交。联调脚本校验前端 HEAD，运行记录也保存了此 revision。它与 `dev/jingxu` 的共同祖先是 `4dbd6c6`。 | A 的已知前端联调版本，前端从独立工作树构建。 |

复核使用了 Git Graph、提交路径差异、`git ls-remote --heads origin` 和 `go version -m`。远端读回 `dev/jingxu@371e979`、`feat/react-web@56461c8`、`main@4bd52d1`、`dev/rihan@d7fcfec`。旧 A 的应用源码按 `5d05450` 定位，真实联调证据标注实际二进制提交。旧的受控 Phase 1 原型也存在于这个基线，只有测试构造器接线，和生产 A 入口、后来的 Phase 1B 各自独立。[A 入口](../../hkustgz-mealmate-server/cmd/server/main.go#L40) · [A 与受控原型构造](../../hkustgz-mealmate-server/internal/agent/dialog.go#L23)

## 2. A 当前实际架构

```mermaid
flowchart LR
    Web["React · HTTP / SSE"]
    HTTP["Go HTTP · 登录与会话"]
    Worker["后台轮次执行器"]
    A["A · 对话、规则、结果校验"]
    SDK["tRPC-Agent-Go · 每次尝试一轮工具循环"]
    Model["DeepSeek"]
    Tool["A 的工具闭包"]
    DB[("SQLite · 菜单、用户、当餐、历史")]
    Web <-->|发送、流式事件、历史| HTTP
    HTTP --> Worker
    Worker --> A
    A --> SDK
    SDK <-->|模型输入与输出| Model
    SDK <-->|调用与回执| Tool
    Tool --> A
    A <-->|读取业务事实| DB
    Worker <-->|轮次持久化| DB
    HTTP -->|读取已提交终态| DB
    classDef focus fill:#EAF0FF,stroke:#3159B7,color:#1D1D1F
    class A focus
```

### 一条真实入口上的请求怎样走完

1. **启动。** `cmd/server.run` 读 SQLite 配置。产品联调选 `MEALMATE_AGENT_MODE=deepseek`，经 `NewDeepSeekDialogue → NewModelMenu → NewDialogue` 注入 `NewHandlerWithRunner`。环境变量留空时是固定回复的 `demo`，`menu` 是本地规则模式。A 使用 tRPC-Agent-Go v1.11.2 的 OpenAI 兼容模型适配器，配置 DeepSeek endpoint 和 thinking。数据库启动检查、权限和端口仍由 Go 装配。[main.go](../../hkustgz-mealmate-server/cmd/server/main.go#L32) · [model.go](../../hkustgz-mealmate-server/internal/agent/model.go#L25) · [go.mod](../../hkustgz-mealmate-server/go.mod)
2. **受理。** `POST /api/v1/conversations/{id}/messages` 验证 Bearer、会话归属、消息编号、文本和可选 `card_ref`。 `AcceptWithCard` 检查同编号的原文和引用，约束同一会话仅一条 pending，并在事务中写用户消息、助手占位和请求引用。相同编号与内容返还已有轮次，改正文或引用有冲突。[messages.go（HTTP）](../../hkustgz-mealmate-server/internal/platform/httpserver/messages.go#L70) · [AcceptWithCard](../../hkustgz-mealmate-server/internal/conversation/messages.go#L57)
3. **进入后台。** `turnExecutor.submitCard` 启动由服务生命周期管理的 worker，HTTP 连接可先收 `accepted`。轮次超时 30 秒，浏览器断线与 worker 生命周期分离。关服取消等待中的受理和在途执行。事件队列的预览不会让慢客户端阻塞提交。[turn_executor.go](../../hkustgz-mealmate-server/internal/platform/httpserver/turn_executor.go#L42)
4. **拼上下文与预判。** `newDialogue` 加载历史、资料、当餐和待确认状态，尝试解释续餐及旧版意图。系统指令是代码内常量。当前用户消息包成 JSON，含校园时间、资料、卡片标签和当餐条件。适配器在每次模型调用前补入此前成功轮次的 user/assistant 消息。[dialog.go](../../hkustgz-mealmate-server/internal/agent/dialog.go#L33) · [dialog_context.go](../../hkustgz-mealmate-server/internal/agent/dialog_context.go#L31) · [provider.go](../../hkustgz-mealmate-server/internal/agent/provider.go#L155)
5. **模型与工具。** `modelTurn.attempt` 建本次工具闭包，`runDialogLoop` 建 SDK agent/runner。模型可返回原生工具调用或结束正文。工具回调先扣额度、校验参数，SDK 调闭包和接回执。一次 SDK 尝试最多 3 次模型调用、2 次工具迭代，禁并行工具。整条用户轮次共用 `TurnBudget`，上限为 6 次逻辑模型调用、4 次工具调用、1 次重选。供应商 HTTP 重试可能增加请求数，计数在 SDK 模型边界预留一次。[dialog.go](../../hkustgz-mealmate-server/internal/agent/dialog.go#L236) · [model.go](../../hkustgz-mealmate-server/internal/agent/model.go#L87) · [turn_budget.go](../../hkustgz-mealmate-server/internal/agent/turn_budget.go#L20)
6. **工具结果与选菜。** `search_menu` 正常会返回候选 JSON，DeepSeek 吃到工具观察后输出 `variant_ids`。 `deepSeekRequest` 在菜单回执之后切换为 JSON 响应形态。事实与选择有另一条结尾路径，闭包可以设置已核对的 `final`，`AfterTool` 通知 SDK 跳过总结。部分餐厅范围查询会把证据回传模型供继续调用，Go 随后仍可以发布已核对的事实。[dialog.go](../../hkustgz-mealmate-server/internal/agent/dialog.go#L257) · [provider.go](../../hkustgz-mealmate-server/internal/agent/provider.go#L36) · [AfterTool](../../hkustgz-mealmate-server/internal/agent/model.go#L111)
7. **终止与复核。** 直答、澄清、已核对事实、口头选择、无结果都能结束。推荐先查验所选规格确在本轮候选里，再读取当前菜单和个人条件，核实数量、规格、营业及价格。发生可修正变化时 `run` 重新尝试一次。部分明确点餐却答成闲聊的情况，会额外触发要求查菜单的尝试。非法解码、异常工具、缩截流或耗尽额度可以结束为失败。[dialog.go](../../hkustgz-mealmate-server/internal/agent/dialog.go#L177) · [补偿与终止](../../hkustgz-mealmate-server/internal/agent/dialog.go#L453) · [verifySelection](../../hkustgz-mealmate-server/internal/agent/menu_turn.go#L231)
8. **保存及交付。** `CompleteWithMealSearch` 将终态、助手正文、待确认条件、当餐变化及必要的选择写入事务。提交结果不确定时用请求 ID 查回状态再收尾，失败更新约束在 pending。HTTP 从已保存的轮次读 `result/error/done`，同一轮也可从历史和定位 API 找回。A 的 `progress` 与部分 `text_delta` 是提交前预览，推荐事实复核与最终写事务间仍有时间窗口。[finish.go](../../hkustgz-mealmate-server/internal/conversation/finish.go#L17) · [收尾与异常读回](../../hkustgz-mealmate-server/internal/platform/httpserver/turn_executor.go#L98) · [SSE 终态](../../hkustgz-mealmate-server/internal/platform/httpserver/messages.go#L134)

### 工具从哪来，谁实际决定

| 工具 | 注册与参数 | 执行、回传与耦合 |
| --- | --- | --- |
| `search_menu` | `menuLookupTool` 用 `menuArgs` 生成 schema。餐次、关键词、预算、普通偏好和原话忌口等是可选项。换批由 Go 判断，模型看到无参数版本。 | Go 用 `bindSearch` 重新解释原话并绑定已确认条件。能正常查时回候选。特殊规则可能拦截、重定向到事实查找或结束澄清。 |
| `lookup_fact` | 在 `attempt` 内注册，参数为 `kind/name/scope/positions/date` 等。支持餐厅列表、店菜单、菜品、营业、历史和比较。 | `dialogFacts`、`lookupFollowup`、`restaurantFacts` 查 DB 或历史，读取实时价格与原卡价的选择同原话规则耦合。部分事实直接成为最终答复，部分范围查询会返回观察供模型继续。 |
| `choose_card` | 只有 `chooseCommand` 命中时暴露无参工具，替代常规查询组合。 | Go 依据展示顺序和状态核对目标，暂存选择，随本轮事务保存。模型没调用时 A 也有服务端补偿分支。 |

现在新增一个工具通常要改类型、`dialog.go` 内的闭包和可用列表、`model.go` 的校验分支及提示词，再决定如何终止、渲染和测试。注册、调度、领域动作会一起变。A 的 Go 也会在工具前后用中文规则识别预算、续餐、询价、换店、参考对象和食用风险，一部分判断甚至在生成结果后重新跑一遍。这个补偿解释了 A 为什么能接住一些模型漏调工具的场景，也解释了为什么同义表达会有分歧。[注册与工具可用性](../../hkustgz-mealmate-server/internal/agent/dialog.go#L300) · [参数结构](../../hkustgz-mealmate-server/internal/agent/menu_args.go#L16) · [校验分支](../../hkustgz-mealmate-server/internal/agent/model.go#L61) · [当餐绑定](../../hkustgz-mealmate-server/internal/agent/dialog_context.go#L471)

### Session、上下文和记忆

| 层次 | 真实状态 | 主要边界 |
| --- | --- | --- |
| HTTP 登录 | `user.Sessions` 是进程内令牌表，24 小时有效。 | 令牌归账户，重启需重新登录。 |
| 产品会话 | SQLite `conversation/conversation_turn/message` 和 `turn_card_reference`。 | 持久、按账户及会话检查归属。运行时历史默认读最近 6 个已完成轮次，每条 user/assistant 正文最多 400 字。 |
| SDK 工作状态 | 每次 `runDialogLoop` 新建一次 runner。SDK 的 `current-user/current-turn` 是本次调用的临时标识。 | 工具观察与模型交互留在本次尝试。持久产品会话由应用自己恢复。 |
| 本餐工作记忆 | `MealSearch` 保存日期、餐次、预算、普通偏好、排除、来源、已出菜和餐厅焦点。 `PendingMeal` 保存未确认限制。 | 按校园自然日失效。跨会话续餐读同账号旧状态，先提供续餐提议再确认。处理原话的 `bindSearch`、`finish` 与旧规则之间有重复。 |
| 用户长期资料 | `user_profile` 的偏好/忌口文本显式保存。`food_feedback` 与 `meal_choice` 持久化。 | 已有可用的结构化业务记录。当前没有从任意对话自动归纳并写入长期记忆的机制，也没有技能管理器。用餐选择仅说明用户选了什么。 |

现有 `loadDialogContext`、`prompt()`、`dialogueHistory.GenerateContent`、历史事实工具和菜单读取分别加载或解释状态，存在多次查询及同一条语义反复绑定。V2 应装配一次有边界的请求快照，工具和最终核验再按明确标识读取实际证据。[用户与资料](../../hkustgz-mealmate-server/internal/user/account.go#L47) · [登录会话](../../hkustgz-mealmate-server/internal/user/session.go#L16) · [RecentDialog](../../hkustgz-mealmate-server/internal/conversation/dialog.go#L75) · [MealSearch](../../hkustgz-mealmate-server/internal/conversation/meal_search.go#L18) · [续餐确认](../../hkustgz-mealmate-server/internal/agent/resume.go#L14)

## 3. Go 的职责边界与关键技术债

| 类型 | 当前代码表现 | V2 的归属 |
| --- | --- | --- |
| 理解、计划、选工具 | `legacyIntent`、`verifiedSpeech`、`factPositions`、`chooseCommand` 从原话判定动作。`attempt` 可改路由或要求再搜。 | LLM 根据可见上下文提交明确动作与实体选择。A 的现有补偿留在 A 路径直到替代场景验收。 |
| 执行与可靠性 | 同一个 `modelTurn` 同时持有 DB、模型、提示词上下文、候选、事实和待保存结果。 | Runtime 管轮次和下一步调度，Executor 管 schema、资格、配额和错误。Provider 只管模型协议。 |
| 餐饮规则 | `internal/menu` 处理价格精度、营业安排、可用规格、反馈过滤。`agent/menu_turn.go` 还混有同餐换批和最终复核。 | 分钟、价格分、活动状态、候选去重和快照正确性保留为确定性业务能力。LLM 挑选或说明取舍。 |
| 数据、安全和交付 | 用户、餐馆、选择、会话表与事务仍通过 Go。HTTP 管归属、幂等、SSE 和历史。 | 即使 Runtime 换语言，保留业务侧所有权、写入权限、实证与最终提交机制。 |

**最重要的架构问题是职责耦合与证据断点。** 用户意图、工具参数及业务拒绝经常在同一个闭包里变成澄清或直接完成，成功则可能跳过模型总结。最终只看用户回复，无法稳定判断错在理解、参数、执行还是发布。另一方面，A 已有不少明确的保真机制，移走语义判断时必须分别保住预算限制、历史卡顺序、旧价/现价区别、未执行和空查询的语义。其他债务包括多 runner 重入带来的脱节、提示词配同义词补丁、历史窗口有限、内存登录态、复核与提交之间的价格变化窗口、提交前预览与最终失败分歧。[执行闭包](../../hkustgz-mealmate-server/internal/agent/dialog.go#L236) · [旧意图分支](../../hkustgz-mealmate-server/internal/agent/legacy_context.go#L143) · [输出事实防护](../../hkustgz-mealmate-server/internal/agent/dialog_reply.go#L91)

**业务后端必须继续决定**账号/会话归属、可见数据和引用权、规格是否有效、金额上限及未知价的处理、菜单时间与来源、写入是否获得授权、状态版本、事务、幂等、取消与重新定位。模型可以选择「第二张卡」「改预算」或「保存偏好」，业务层负责检查其所指对象和授权。没有成分证据时只说明数据限制，营业安排也只证明记录中的时段。工具不提供配料安全或实际库存保证。把这些限制作为业务契约，避免把口语判定塞回 SQL 或事务代码。

## 4. 测试证据与目前已知限制

| 验证面 | 现有覆盖 | 证据边界 |
| --- | --- | --- |
| SDK 循环与模型协议 | `TestFrameworkToolLoop` 验证模型收到候选再回 ID。`TestNativeStreamEndsBeforeFinish` 与 `TestNativeStreamCompletesOneToolCall` 覆盖流边界。`TestTurnBudgetAcrossRunners` 等验证预算、网络重试与取消。 | 可控模型/本地供应商，能验协议。 [循环](../../hkustgz-mealmate-server/internal/agent/recommend_test.go#L125) · [供应商](../../hkustgz-mealmate-server/internal/agent/provider_test.go#L65) · [预算](../../hkustgz-mealmate-server/internal/agent/turn_budget_test.go#L53) |
| Agent 工具与多轮 | `TestLegacyIntegrationRepairs` 的 D01–D10，`TestDialogueMealChangesAndHistoricalFacts`、`TestNextBatchChat`、餐厅范围/卡片选择。 | 已覆盖模拟的错工具、续接、日期、旧卡与会话隔离。受控的 Phase 1 协议测试另计。 [A 错工具与续接](../../hkustgz-mealmate-server/internal/platform/httpserver/legacy_integration_test.go#L38) · [多轮](../../hkustgz-mealmate-server/internal/platform/httpserver/dialogue_test.go#L214) · [换批](../../hkustgz-mealmate-server/internal/platform/httpserver/next_batch_test.go#L25) |
| HTTP/SSE、持久化和数据 | `TestFixedReplyRoundTrip`、`TestDisconnectDuringExecution`、终态失败写回、提交不确定读回、卡引用重试、并发选择、菜单预算/开门边界、SQLite 启动/迁移。 | 固定回复和故障夹具证明接口/事务行为。真实模型决策需独立复测。 [SSE](../../hkustgz-mealmate-server/internal/platform/httpserver/messages_test.go#L78) · [生命周期](../../hkustgz-mealmate-server/internal/platform/httpserver/lifecycle_test.go) · [提交](../../hkustgz-mealmate-server/internal/platform/httpserver/turn_executor_test.go) · [菜单与 DB](../../hkustgz-mealmate-server/internal/menu/search_test.go) · [SQLite](../../hkustgz-mealmate-server/internal/platform/store/sqlite_test.go) |
| 既有真实 A 联调 | 独立库记录含 11 家餐厅、831 道菜。已读到牛肉面事实问答、15 元午饭单卡、换批出卡、点卡现价成功轮次。前端 `56461c8` 与 A mode 后端 `371e979` 对应上述运行。 | 该库也有澄清和失败。常规 A 日志没有逐步模型参数与工具回执。数据库终态证明用户所得，不能逐条推断模型为何这样决定。 |

本次从 `5d05450` 的临时独立快照重新执行关键路由测试、`go test -mod=readonly -count=1 ./...`、`go vet -mod=readonly ./...` 和临时目录构建，均通过。数据库夹具由现有测试在临时目录创建。本次真实模型证据来自已有联调记录。

A 的自然语言规则有已知边界。短句「不知道吃什么」可按现时查询，带情绪或多个修饰的说法可能澄清。过去时间、未来实际供餐、未知成分需要证据说明。「沙县」这样的店名能走餐厅菜单事实能力，A 的推荐工具参数没有餐厅 ID，这类话的动作选择需要区分。历史价取自展示快照，问现价要查当前规格。不能把受控工具选择正确等同于真实模型对日常说法的覆盖率。

## 5. 目标架构 · Hermes-inspired

```mermaid
flowchart LR
    Client["React · 现有 HTTP / SSE"]
    Host["业务后端 · 权限、任务受理与发布"]
    Runtime["Agent Runtime · 一轮控制"]
    Loop["Agent Loop · 决策与观察"]
    Provider["Provider Adapter"]
    LLM["LLM · 理解、规划、选工具"]
    Context["Prompt / Context Builder"]
    Memory["Memory Manager"]
    Skills["Skills Manager · 按需"]
    Registry["Tool Registry · 明确允许项"]
    Executor["Tool Executor · 结构与权限"]
    Tools["MealMate Domain Tools"]
    Data["Business / Data Layer · SQLite"]
    Client <--> Host
    Host <-->|轮次输入与结果提议| Runtime
    Runtime --> Context
    Memory --> Context
    Skills -.-> Context
    Memory -->|授权读取| Data
    Context --> Loop
    Runtime --> Loop
    Registry -->|可用工具与 schema| Loop
    Loop <-->|决策与观察| Provider
    Provider <--> LLM
    Loop <-->|调用与回执| Executor
    Registry --> Executor
    Executor --> Tools
    Tools <--> Data
    Host <-->|核验、提交、读回| Data
    classDef focus fill:#EAF0FF,stroke:#3159B7,color:#1D1D1F
    class Loop focus
```

Hermes 将模型与工具的交互、工具注册与调度、供应商协议适配，以及提示词和记忆的装配做成独立职责。MealMate 可以沿用这些边界。这里的 ReAct 指可验证的动作、观察和继续决策。它可以由现有 SDK 承载，V2 Runtime 只拥有一个循环，避免围着 SDK 再叠一套模型重试逻辑。可纠正的参数失败返回同轮工具观察。用户真缺关键信息才问。技术失败有专门的错误语义。阶段一只需小型显式注册表、一个 DeepSeek provider 和现有数据。技能采用可选的版本化餐饮指引，后续有需求再接入。[Hermes 循环](https://hermes-agent.nousresearch.com/docs/developer-guide/agent-loop) · [工具运行时](https://hermes-agent.nousresearch.com/docs/developer-guide/tools-runtime) · [供应商扩展](https://github.com/NousResearch/hermes-agent/blob/main/website/docs/developer-guide/adding-providers.md) · [提示词装配](https://hermes-agent.nousresearch.com/docs/developer-guide/prompt-assembly) · [记忆](https://hermes-agent.nousresearch.com/docs/user-guide/features/memory) · [技能](https://hermes-agent.nousresearch.com/docs/user-guide/features/skills)

### 十个目标模块如何从 A 迁移

| 目标 | A 中的起点 | V2 设计 |
| --- | --- | --- |
| Agent Runtime | `Runner/Request/Update` 由 `turnExecutor` 注入，`newDialogue` 接口已可换实现。 | 保留宿主注入点，让 Runtime 接收受信的轮次、状态、取消及额度，产出可核验提议。 |
| Agent Loop（ReAct） | `runDialogLoop` 加 `modelTurn.run/attempt`，内外都有停止和重入逻辑。 | 模型做动作选择，工具观察进入同一循环。定义正常终止、可恢复错误、受控澄清、上限和超时。 |
| Tool Registry | 靠 `attempt` 的闭包列表及校验 switch。 | 使用显式注册的名称、schema、读写类别、权限要求和 handler。一个来源生成发给模型的 schema。 |
| Tool Executor | `BeforeTool/AfterTool` 加闭包内部执行。 | 独立入口先核验结构和授权，再执行。回执区分缺业务证据、空结果、可纠正参数错、执行失败。 |
| Model Provider Adapter | `NewDeepSeekDialogue`、`deepSeekChat`、`turnBudgetModel`。 | 保留流完整性与取消，统一 tool call ID、finish reason、观察、协议错误。模型计数放在整轮边界。 |
| Prompt / Context Builder | `dialogInstruction`、`dialogContext.prompt`、`dialogueHistory` 三处拼装。 | 一处结合固定规则、当轮快照、允许工具和历史观察。将历史回复、菜名、资料视为输入数据，按需要限长度。 |
| Memory Manager | `RecentDialog`、`MealSearch/PendingMeal`、用户资料/反馈。 | 复用归属查询和持久记录，分别管理当轮观察、当餐状态和明确授权的长期资料。 |
| Skills Manager | 餐饮工作方式混在 `dialogInstruction` 和 Go 守卫。 | 有重复工作流再提取少量版本化的指引。载入技能不改变工具权限，默认无需安装/自写技能能力。 |
| MealMate Domain Tools | 已有菜单、菜详情、营业、历史与反馈/用餐选择能力。 | 优先暴露只读、结构化的现价和历史价。随后扩展菜单查询、已证实条件、反馈和用户确认过的选择或资料写入。 |
| Business / Data Layer | `internal/menu/user/feedback/conversation`、SQLite、HTTP/SSE。 | 保留权威数据和事务。提供窄的类型化查询与写接口供 Runtime 调用，保持客户端契约。 |

模型只提交业务动作和引用。候选 ID 必须属于本轮已执行查询，历史引用归当前用户和会话。最终渲染用业务凭据与公开数据，提交成功后才发布终态。按四个环节记录可观察证据。`model_decision`（工具/动作）、`tool_validation`（结构与授权的结果）、`tool_execution`（是否查询、结果类型与凭据）、`result_publication`（事务状态与已保存结果是否到达 SSE）。这些字段用 `request_id` 和调用 ID 串联，可控回放可区分模型选错、参数错、Go 拒绝和发布问题。记录按需脱敏并限制留存，避免写入密钥或模型私有推理。

## 6. 现有代码处置清单

表中是迁移建议。测试栏对应基线中可找到的用例。

| 分类 | 路径及核心符号 | 现有职责和调用方 | 测试覆盖与处置理由 |
| --- | --- | --- | --- |
| KEEP | [cmd/server/main.go](../../hkustgz-mealmate-server/cmd/server/main.go) `run`、[httpserver/handler.go](../../hkustgz-mealmate-server/internal/platform/httpserver/handler.go) `NewHandlerWithRunner` | 开库、读取模式、装配 API 与 worker。 | 由 HTTP 集成覆盖端点装配。保留 A 入口，V2 通过已有注入点在试验模式接入。 |
| KEEP | [httpserver/account.go](../../hkustgz-mealmate-server/internal/platform/httpserver/account.go)、[user/account.go](../../hkustgz-mealmate-server/internal/user/account.go)、[user/session.go](../../hkustgz-mealmate-server/internal/user/session.go) `Authenticate/ReadProfile/SaveProfile/Sessions` | 登录、访问身份、资料，由账户路由和上下文调用。 | `TestAccountProfileLifecycle`、`TestSessionExpiry`。保留认证、用户确认和数据归属。 |
| KEEP | [httpserver/messages.go](../../hkustgz-mealmate-server/internal/platform/httpserver/messages.go)、[conversation/messages.go](../../hkustgz-mealmate-server/internal/conversation/messages.go)、[card_reference.go](../../hkustgz-mealmate-server/internal/conversation/card_reference.go) `sendMessage/AcceptWithCard/History/LookupTurn/CardRef` | 客户端流、历史、幂等、引用和归属。由 HTTP 与执行器调用。 | `TestFixedReplyRoundTrip`、`TestHistoryKeepsFailedCardReference`。V2 接入时沿用会话和流契约。 |
| KEEP | [platform/store/sqlite.go](../../hkustgz-mealmate-server/internal/platform/store/sqlite.go) `Open`、[迁移](../../hkustgz-mealmate-server/migrations)、[导入器](../../pipeline/import_menu.py) | 启动约束、持久结构和校园菜单导入。 | SQLite 启动/迁移、脚本测试。运行时切换不需要更换存储或移动表。 |
| KEEP | [menu/detail.go](../../hkustgz-mealmate-server/internal/menu/detail.go)、[search.go](../../hkustgz-mealmate-server/internal/menu/search.go)、[restaurants.go](../../hkustgz-mealmate-server/internal/menu/restaurants.go)、[hours.go](../../hkustgz-mealmate-server/internal/menu/hours.go) `ReadDetail/SearchOpen/ParseBudgetYuan/PriceFen/RestaurantMenu/HoursForDate` | 权威菜单、营业、价格与规格。调用方为 HTTP 菜单路由及事实/推荐工具。 | 菜单查询、零价、下架及营业测试。复用确定性数据读能力。 |
| KEEP | [feedback/store.go](../../hkustgz-mealmate-server/internal/feedback/store.go)、[feedback/choice.go](../../hkustgz-mealmate-server/internal/feedback/choice.go) `Read/Set/CreateChoiceTx/ListChoices` | 反馈与用餐选择，由业务 API 及口头选择提交调用。 | `TestConcurrentFoodFeedback`、`TestMealChoiceReplayAfterReopen`、口头选择事务测试。保留独立授权、幂等和事务。 |
| KEEP | [agent/provider.go](../../hkustgz-mealmate-server/internal/agent/provider.go#L107) `deepSeekChat.GenerateContent`、[turn_budget.go](../../hkustgz-mealmate-server/internal/agent/turn_budget.go) `TurnBudget.reserve` 与 [runner.go](../../hkustgz-mealmate-server/internal/agent/runner.go) `Request/Runner` | 供应商完整性、整轮额度和可注入宿主接口，供 SDK 与轮次执行器调用。 | `TestNativeStreamEndsBeforeFinish`、`TestTurnBudgetAcrossRunners` 与各路由测试。保留协议保护和耗时预算，V2 可在同一宿主边界接入。 |
| REFACTOR | [turn_executor.go](../../hkustgz-mealmate-server/internal/platform/httpserver/turn_executor.go)、[finish.go](../../hkustgz-mealmate-server/internal/conversation/finish.go) `execute/CompleteWithMealSearch/StatusByRequestID` | 后台生命周期和持久终态，调用 Runner。 | `TestTurnUncertainCommitReadback`、断线/取消/慢订阅测试。保留业务提交，后续把核验快照与发布边界明确化。 |
| REFACTOR | [dialog_context.go](../../hkustgz-mealmate-server/internal/agent/dialog_context.go)、[provider.go](../../hkustgz-mealmate-server/internal/agent/provider.go) `loadDialogContext/prompt/dialogueHistory`。[conversation/dialog.go](../../hkustgz-mealmate-server/internal/conversation/dialog.go)、[meal_search.go](../../hkustgz-mealmate-server/internal/conversation/meal_search.go) | 多处读资料、恢复历史、装配上下文、管理待确认和当餐。被 A 入口与工具调用。 | `TestDialogMealContinuity`、`TestDialogExpiryAndOwner`、跨轮路由测试。读和写状态的能力复用，语义解释交给 LLM，提示词只装配一次。 |
| REFACTOR | [agent/menu_turn.go](../../hkustgz-mealmate-server/internal/agent/menu_turn.go)、[recommend.go](../../hkustgz-mealmate-server/internal/agent/recommend.go)、[next_batch.go](../../hkustgz-mealmate-server/internal/agent/next_batch.go) `read/verifySelection/optionsFor/buildCard/saveSearch` | A 及本地推荐共用候选查询、复核与卡片构造，混有点餐条件解释。 | `TestMenuDecisions`、`TestRecommendationFillsCurrentTarget`、`TestNextBatchChat`。分出查询与核验，复用发布的事实和去重规则。 |
| REFACTOR | [dialog_facts.go](../../hkustgz-mealmate-server/internal/agent/dialog_facts.go)、[restaurant_facts.go](../../hkustgz-mealmate-server/internal/agent/restaurant_facts.go)、[meal_followup.go](../../hkustgz-mealmate-server/internal/agent/meal_followup.go)、[venue_query.go](../../hkustgz-mealmate-server/internal/agent/venue_query.go)、[venue_compare.go](../../hkustgz-mealmate-server/internal/agent/venue_compare.go) `dialogFacts/referencedFact/restaurantFacts/lookupFollowup/scopedVenues/compareVenues` | A 的事实闭包调用这些函数，同时取事实、猜指代和输出人话。 | 零价、历史价格、列表范围、比较、闭店事实等用例。拆出按明确对象读数据的接口，保留原展示快照与来源。 |
| REFACTOR | [agent/choice.go](../../hkustgz-mealmate-server/internal/agent/choice.go)、[conversation/choice.go](../../hkustgz-mealmate-server/internal/conversation/choice.go)、[agent/resume.go](../../hkustgz-mealmate-server/internal/agent/resume.go)、[conversation/resume.go](../../hkustgz-mealmate-server/internal/conversation/resume.go) `chooseCard/SelectServing/prepareResume/PreviousMeal` | A 判断口头选择和续餐确认，业务事务和存储保证归属、原目标与结果可恢复。 | `TestChooseDisplayedCardRollback`、`TestChoiceDisconnectAndRestart`、`TestResumeCannotApplyStaleOffer`。保留写入约束，把动作推断和执行分开。 |
| REPLACE | [agent/model.go](../../hkustgz-mealmate-server/internal/agent/model.go)、[agent/dialog.go](../../hkustgz-mealmate-server/internal/agent/dialog.go) `runDialogLoop/modelTurn.attempt/run` | 每次尝试装配工具和模型并调度。调用方为 A 和受控 Phase 1 模式。 | `TestFrameworkToolLoop`、路由回归。V2 替换内部编排与注册，A 路径继续担当回归参照。 `deepSeekChat` 的协议验证和整轮预算可复用。 |
| REPLACE | [legacy_context.go](../../hkustgz-mealmate-server/internal/agent/legacy_context.go) `legacyIntent`、[dialog_context.go](../../hkustgz-mealmate-server/internal/agent/dialog_context.go#L187) `verifiedSpeech`、[dialog_reply.go](../../hkustgz-mealmate-server/internal/agent/dialog_reply.go) `requiresGrounding/directReplyOK` 及 [catalog.go](../../hkustgz-mealmate-server/internal/menu/catalog.go) 的原话辅助查找 | A 在理解、事实路由和正文阶段用自然语言规则做兜底。 | D01–D10、`TestDirectReplyGrounding`。逐个以 LLM 动作与结构化证据替代语义规则，实体校验及事实缺口判断继续由业务保证。 |
| DELETE CANDIDATE | [model.go](../../hkustgz-mealmate-server/internal/agent/model.go#L21) `NewDeepSeekMenu` | 对 `NewDeepSeekDialogue` 的旧包装，基线全仓 Git 搜索只见声明。 | 没有独立调用覆盖。待确认外部引用与发布契约后再决定。 `NewLocalMenu` 和固定回复仍是有效入口。 |
| DELETE CANDIDATE | [phase_menu.go](../../hkustgz-mealmate-server/internal/agent/phase_menu.go)、[phase_menu_conditions.go](../../hkustgz-mealmate-server/internal/agent/phase_menu_conditions.go)、[menu_protocol.go](../../hkustgz-mealmate-server/internal/agent/menu_protocol.go) 和 `NewPhase1Dialogue` | 受控 Phase 1 的结构化工具/提议，生产模式未选择。测试通过新构造器调用。部分常量和校验也被供应商及共享代码引用。 | 有 `TestPhase1MenuToolLoop`、`TestPhase1ProposalCannotPublishUnverifiedFacts` 和结构契约测试。仅评估旧试验入口的退役，须保留共享能力及替代测试。 |
| KEEP | [serving_plan.go](../../hkustgz-mealmate-server/internal/agent/serving_plan.go) `parseServingPlan/cheapestMeal/planAnswer` 及旧配餐状态 | A 实际包含组合配餐和历史数量字段，部分点餐规则直接调用。 | `TestMealPlanning` 等在。保留 A 的既有分支和历史读取，V2 是否提供配餐等产品范围确认后再决定。 |

## 7. Runtime 先用 Go，何时值得独立 Python

| 维度 | Go 进程内 Runtime | 独立 Python Runtime + Go 业务服务 |
| --- | --- | --- |
| 改动成本 | 可直接沿用 `Runner`、context 取消、业务查询、SSE 和原有测试夹具。先用现有 SDK 的边界。 | 需要定义内部传输、统一消息格式、服务身份、授权范围、取消传递与策略同步。 |
| 可靠性 | 单进程、单宿主控制轮次，事务和终态的归属清楚。模型 I/O 仍走网络。 | 新增网络和故障面，需要处理重复请求、部分执行、超时不一致、死信或版本错配。Go 保持单写者。 |
| 维护与部署 | 一个服务、语言和 CI。适合逐模块迁移。 | 支持独立发布与扩缩容，可复用确有价值的 Python 能力。需要额外运行时、部署、观测和回滚演练。 |
| 可替换性 | 用类型化工具、结果和轮次边界使未来迁移有落点。 | 成本可用明确的收益抵消，例如团队长期维护的 Python 工具或实际独立伸缩需求。 |

本阶段推荐 Go。语言迁移的决定等有真实瓶颈或新的复用收益再做，并以同一套回放验收衡量延迟、失败恢复、幂等和运维开销。独立服务若启用，应只做理解与调度，调用受约束的业务工具，业务后端继续独占数据库写入及客户端 SSE 发布。

## 8. 渐进迁移与可验收标准

每阶段只变一个核心边界，A 模式持续可用。对照用同版本模型、同份菜单、同一校园时间、相同资料的**独立会话**。真实模型检验自然表达和动作选择，可控模型检验工具规则和故障路径。对照关注用户拿到的实体、金额、条件继承和操作结果，文案比较以信息和语义为准。

| 阶段 | 只动这一块 | 验收与回滚 |
| --- | --- | --- |
| 0 · 建 A 对照 | 从 A 记录建立验收脚本和预期结果。覆盖自由点餐、预算、换批、改口、指定店、历史卡询价、写入/失败重试。 | 案例能区分现价/快照价、预算继承、错工具、空集/未执行、用户授权和 SSE/历史一致。固定夹具与真实模型报告各自标注版本。保留实际表现不佳的样本。 |
| 1 · 工具执行边界 | 从 A 的 `lookup_fact` 先拆一个只读现价工具。原提示词、工具列表、HTTP 入口和最外层时序保持等价。补可关联的验证、执行与终态事件，模型输入输出只记录必要摘要。 | 同卡同规格价格一致，未授权引用被拒，未知价不会变成零价。刻意传错参数、查 DB 失败和终态写失败能够分别定位。A 既有路由、回放和 SSE 测试全绿。调用器仍可选原闭包。 |
| 2 · 注册表 | 将已拆的只读事实工具逐个接入显式定义。首个对照从历史快照继续。 | schema 只来自同一注册项，未知工具或未开放写能力无法执行。旧卡历史价格与当前价格分开测试。可切回旧注册。 |
| 3 · 供应商边界 | 把现有 DeepSeek 包装成内部 Provider Adapter。 | 模型工具调用与回执 ID 配对，流式中断、限流、重试、取消的含义一致。保留现有深度思考开关与上限。失败用旧 provider 配置回滚。 |
| 4 · 上下文装配 | 集中装配历史、首选菜和当前餐次，不迁移数据。 | 同一请求只加载必要上下文。换批、改菜类、未来日期、更新预算、卡片顺序和跨账号测试通过。用旧 builder 回滚。 |
| 5 · 单一 Runtime 循环 | 实验路径接入工作轮次。逐个将动作选择还给模型，遇参数可纠正时由原 Run 取回具体回执。加入推荐搜索。 | 六类冻结场景都走真实 A/V2 对照，A 已通过的场景在 V2 得到同等业务结果。可控回归全部通过。工具计数和停止原因可解释，技术失败不会进入「没有合适的菜」。只有经核验的候选能出卡。实验模式可切回 A，避免同一请求在两边重复写入。 |
| 6 · 可核验发布 | 衔接最终业务事实核验与原有提交。 | 并发改价、下架、取消、提交状态不确定、请求重放、断线读回都能验证。事务内依据与已发布卡片一致，终态只在持久化成功后发布。按模式回滚。 |
| 7 · 记忆与技能 | 先收拢已有持久状态接口。长期资料写入或技能能力按需独立引入。 | 当餐改口不自动写长期资料。不允许未授权跨会话继承。技能按版本和允许列表加载，权限保持一致。可单独关闭新增能力。 |
| 8 · 切换与退役评审 | 通过同口径回归后，另行决定是否更换默认模式及清理旧代码。 | 写入授权、预算、归属、事实相符等红线零违规。真实 A/V2 逐类报告成功率、通用澄清率、错误率与延迟。保留每类失败样本和证据，供切换决策复核。切回 A 能恢复已有会话，确认无回归后才提交退役清单。 |

**第一步落地建议为阶段 1 的 Tool Executor，只切「通过已验证卡片查现价」一条。** 它已有成功、引用、归属和重放的证据。配上规格下架及提交故障的用例，就能验证从模型、校验、查询到交付的记录。先跑阶段 0，保留 A 原结果。等这个边界清楚，再拆菜单推荐、长期资料和模型循环。这比先换语言或重写整套 Prompt 更便于定位退步。

本次构建和测试在隔离快照验证，未执行重构、数据迁移、前端接线或远端发布。现有 A 的行为与 V2 的设计建议分别作为此文档的运行证据和后续评审材料。
