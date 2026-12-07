# MealMate Go Backend — Architecture & Agent Loop Audit

**审计日期**　2026-11-26。后端取本地 `dev/jingxu`，HEAD `76da087` 加暂存、未暂存和未跟踪源码。React 取同仓库 `.worktrees/react-web` 的 `feat/react-web`，HEAD `97e9ff7` 加工作区。仅检出上述提交不足以还原本次审计对象。

**方法和证据边界**　静态追踪正常入口、分支、SQL、框架依赖实现和 React 消费端。未启动服务、执行测试、读写数据库或调用供应商。下文“1 次”“2 次”指在明确分支下推导的模型调用次数。没有本轮网络抓包；具体用户会话的工具参数、线上配置、命中率及延迟均属**尚未确认**。上下文给出的联调型号为 `deepseek-flash`；代码要求从环境取得模型名，没有写死该型号。

**代码位置约定**　行号对应上述工作区版本。下文 `A/` = `hkustgz-mealmate-server/internal/agent/`，`C/` = `hkustgz-mealmate-server/internal/conversation/`，`H/` = `hkustgz-mealmate-server/internal/platform/httpserver/`，`M/` = `hkustgz-mealmate-server/internal/menu/`，`S/` = `hkustgz-mealmate-server/`，`W/` = `.worktrees/react-web/hkustgz-mealmate-web/src/`。SDK 路径均以 Go 模块 `trpc.group/trpc-go/trpc-agent-go@v1.11.2/` 为根。

## Part 1 — Executive Summary

1. **当前架构。** 单个 Go HTTP 服务运行标准 tRPC-Agent-Go **LLMAgent 和 Runner**。项目另定义了业务函数类型 `agent.Runner`，把 SQLite、餐次状态、选菜规则和输出核验包在 SDK 外层。生产注册点创建标准 LLMAgent，没有找到另一个替代它的自定义 SDK Agent 实现。OpenAI 兼容适配器负责供应商通信。依据：`S/cmd/server/main.go:28 run`、`A/runner.go:32 Runner`、`A/model.go:24 NewDeepSeekDialogue、:53 runDialogModel`。
2. **一轮怎样运转。** 常规成功选菜是两次调用：第一次模型提出菜单查询，Go 返回真实候选，第二次模型选择规格 ID。Go 重查、组卡并写推荐正文。问候通常一次；多人配餐、空候选、条件不一致都可能在第一次工具执行后结束。依据：`A/dialog.go:91 search、:129 run、:185 attempt`，`A/menu_turn.go:218 verifySelection`。
3. **最大的三个架构问题。** ① 模型和 Go 都在判定用户是否具有有效选餐意图，普通委托可能变成要求填写四项条件。② 同一工具有时给模型返回数据，有时通过闭包直接决定用户终态；正常推荐和配餐因此走不同的回复与复核路径。③ 会话原话、结构化条件、历史卡和本次点击的引用分别传递；失败后从页面历史重试会漏掉当初所指的卡。证据、触发条件和严重度见 Part 8。
4. **应保留。** 双阶段选菜、候选 ID 白名单、价格和忌口核实、账号归属、请求幂等、选择与终态的事务、先持久化再发布最终结果。这些直接解决“模型编菜”“网络重试重复记餐”“页面成功而数据库未保存”的问题。依据：`A/menu_turn.go:218 verifySelection`、`C/messages.go:57 AcceptWithCard`、`C/finish.go:17 CompleteWithMealSearch`、`H/messages.go:134 sendMessage`。
5. **改动规模。** 值得重构的是 Agent 的业务控制流和工具契约。当前框架已经能把工具结果交回同一个模型，并允许继续调用。数据库、HTTP、SSE 和 React 没有整体迁移的技术前提。先改一条完整菜单链路，再决定扩大范围。

直接定位主要实现：[HTTP 受理和 SSE](hkustgz-mealmate-server/internal/platform/httpserver/messages.go) · [业务循环](hkustgz-mealmate-server/internal/agent/dialog.go) · [SDK 装配](hkustgz-mealmate-server/internal/agent/model.go) · [供应商适配](hkustgz-mealmate-server/internal/agent/provider.go) · [终态事务](hkustgz-mealmate-server/internal/conversation/finish.go)。

## Part 2 — Actual Architecture

~~~mermaid
flowchart LR
  UI["React ChatPage"] -->|HTTP POST /messages| API["Go ServeMux / accounts"]
  API --> E["turnExecutor 后台轮次"]
  E --> B["Context Builder 加载 SQLite 上下文"]
  B --> G["业务编排 modelTurn"]
  G --> R["tRPC Runner + LLMAgent"]
  R --> AD["dialogueHistory / deepSeekChat / OpenAI adapter"]
  AD <-->|Chat Completions SSE| DS["DeepSeek"]
  R --> T["FunctionTool 执行 Go 回调"]
  T --> D["菜单 / 事实 / 选择领域逻辑"]
  D <--> DB[("SQLite")]
  DB --> B
  T -->|部分工具结果| R
  T -->|业务终态或错误| G
  R -->|公开答复或规格 ID| G
  G --> E
  E -->|结束事务| DB
  E -->|进度与公开正文| API
  DB -->|已提交终态| API
  API -->|应用 SSE / 定位或历史 JSON| UI
~~~

- **版本与入口。** `S/go.mod:3–8,18` 声明 Go 1.27.0、go-sqlite3 v1.14.32、tRPC-Agent-Go v1.11.2，间接依赖 openai-go v1.12.0。`S/cmd/server/main.go:28 run` 打开已迁移库，按模式选择执行函数；空模式/demo 是固定回复，menu 是本地算法，仅 deepseek 创建供应商客户端。启动监听前运行遗留 pending 收尾。SQLite 以 rw 打开、启用外键并检查必需表，见 `S/internal/platform/store/sqlite.go:16 Open`。
- **协议边界。** `H/handler.go:26 NewHandlerWithRunner` 实际注册的是标准库 HTTP 路由，聊天、历史、菜单、资料和选择共用服务。客户端不经 tRPC 网络 Handler。本次检查的聊天链没有独立 Agent 微服务、外置持久化 SDK Session Service 或向量检索环节。
- **运行时与传输。** `A/model.go:24 NewDeepSeekDialogue` 使用服务端密钥、配置的模型名、base URL `https://api.deepseek.com/v1` 和 thinking enabled/disabled 创建 OpenAI 协议模型。Go 业务每次 attempt 经 `A/model.go:53 runDialogModel` 建 SDK Agent 和 Runner，再 Run、Close。SDK `agent/llmagent/llm_agent.go:101 New、:1531 Run` 与 `runner/runner.go:385 NewRunner、:530 Run` 给出实际构造与执行。适配器的 `model/openai/openai.go:1768 handleStreamingResponseWithEmitter` 在 1774 行调用 Chat.Completions.NewStreaming；openai-go v1.12.0 的 `chatcompletion.go:87 ChatCompletionService.NewStreaming` 拼接路径并执行 POST，得到 `https://api.deepseek.com/v1/chat/completions`。

## Part 3 — Actual Agent Loop

~~~mermaid
flowchart TD
  U["受理：认证、幂等、落 pending"] --> N{"首次受理？"}
  N -->|否| OLD["返回原轮次 JSON"]
  N -->|是| CT["Go 装配上下文、预处理沿用 / 忌口、注册工具"]
  CT --> L["SDK 调用 DeepSeek"]
  L -->|公开正文或澄清| CH["Go 检查依据，必要时改用已核实回复"]
  CH -->|应查菜单却没查，允许再提示一次| L
  L -->|tool_calls| F["SDK 解码并调用注册的 Go 函数"]
  F --> Q{"Go 工具结果"}
  Q -->|合格候选或可继续查证的营业名单| L
  L -->|JSON variant_ids| V["Go 对照 offered 并重读当前候选"]
  V -->|所选不足或失效，允许一次重选| CT
  V -->|通过| CARD["Go 组装推荐卡与正文"]
  Q -->|缺证据、空集、配餐、普通事实或选择回执| END["Go 给出业务终态，允许 SDK 跳过下一次调用"]
  CH -->|通过| SAVE["终态事务与请求定位"]
  END --> SAVE
  CARD --> SAVE
  L -->|上游中断、格式错误、超出调用上限| ERR["worker 保存失败"]
  V -->|伪造 ID 或重复 ID| ERR
  SAVE --> SSE["SSE result 或 error，最后 done"]
  SAVE -->|提交失败| ERR
  ERR --> SSE
~~~

1. **受理。** `H/messages.go:70 accounts.sendMessage` 从认证取 owner，校验正文、客户端编号，调用 `H/turn_executor.go:36 submitCard`。仅首次提交成功后启动 worker。该路径在鉴权失败、冲突或重放时不会进入 Agent。
2. **准备。** `A/dialog.go:23 NewDialogue` 调 `loadDialogContext` 和 `prepareResume`。`A/dialog.go:185 modelTurn.attempt` 可以先算好过敏说明，再决定开放哪些工具。`dialogInstruction` 及 prompt 同时携带业务约定、最近条件和本轮原话；确认沿用、要求补查及重选还有附加指令。
3. **框架内部循环。** SDK `internal/flow/llmflow/llmflow.go:181 Flow.Run` 在 237 行调用 `runOneStep`；同文件 2846 行的 generateContentSeq 在 2888 行调用 `GenerateContent`。首次与工具后第二次模型调用都经过此入口。模型包装器先插入角色历史，再强制供应商流式请求，最后只把经结束标记确认的完整回答交给 SDK。见 `A/provider.go:74 dialogueHistory.GenerateContent、:15 deepSeekRequest、:30 deepSeekChat.GenerateContent`。
4. **工具解析与执行。** 供应商适配器汇总分片；SDK 的 `internal/flow/processor/functioncall.go:2675 executeToolCall、:3662 executeTool` 分派工具，`tool/function/function_tool.go:227 FunctionTool.Call` 反序列化参数并真正调用 Go 闭包。结果由框架形成带调用 ID 的工具消息，见 `functioncall.go:3745 buildDefaultToolMessage、:3763`；下一步模型能看到它。业务的 `A/model.go:70–105 runDialogModel` 另读事件并检查工具名、参数和多个调用。它是事件消费者，不能把这里的检查当作工具执行前唯一的授权点。
5. **何时停止。** 业务闭包持有 `final/evidence/toolErr/offered`。当 final 或 toolErr 已设，after-tool 回调返回 `SkipSummarization`（`A/model.go:53–60`）；SDK 在 `functioncall.go:382` 设置 EndInvocation。营业证据可交模型再次查证，但最终发布的仍可取业务保存的 evidence。普通事实查询则可直接把 final 设好。见 `A/dialog.go:228–248,273–287 attempt`。
6. **结构化选菜与重试。** 非空菜单工具结果之后，`A/provider.go:15 deepSeekRequest` 才请求 JSON object；这是输出格式，ID 的业务合法性仍需验证。`A/dialog.go:299–320 attempt` 去除可选 JSON 代码围栏、反序列化并匹配 variant_ids。`modelTurn.run:129` 最多两次选菜尝试；`attempt:320` 附近另有一次 requireSearch 纠偏。每次新建的 Runner 串行执行，配置最多 3 次模型调用、2 轮工具。这个上限只管单个 Runner，不能写成整条用户消息最多 3 次。另有 `agent_unavailable` 等可重试终态；同编号重放只读回原结果。

## Part 4 — LLM Call Trace

以下计**逻辑模型调用**。正常无网络重试的单餐推荐恰为 **2 次供应商请求**。单独算 HTTP 发包时，底层 openai-go v1.12.0 的 `internal/requestconfig/requestconfig.go:166,242,428` 有默认重试及状态判断；未从生产流量确认过实际重发。以下表格不把 SQL 次数、进度事件数或同编号重放当作 LLM 次数。

| 场景 | 第一次调用 | Tool Call | 第二次及后续 | 合计及最终处理 |
| --- | --- | --- | --- | --- |
| 普通问候、自然澄清 | 模型给公开文本或 clarification | 无 | 直接回复校验通过，无第二次 | **1**，保存模型正文 |
| 需求不完整 | 模型提出查菜单，但本餐条件冲突 | search_menu | Go 保存业务澄清并结束 | **1**。另有误调工具且缺少选餐证据的分支，清除 toolErr 并返回空数组，模型再自然答复，为 **2** |
| 正常单餐 | 模型给查询参数 | search_menu 返回候选 | 模型给选中规格 | **2**，Go 重查、组卡 |
| 只有一或两道合格 | 同上 | 返回不足三道的候选 | 模型选全 | **2**，partial 与 warnings 说明不足，不因部分结果额外请求 |
| 少选或选后失效 | 先走正常两次 | 菜单重读发现数量不足 | 重选仍有候选且模型一次选对，再走两次 | 该分支 **4**。若重选工具已读到空集，则 **3**。伪造或重复 ID 直接失败 |
| 已确认的空集、无法核实的当餐忌口 | 模型尝试查 | search_menu 形成 menuOutcome | after-tool 结束 | 常规首查 **1**；若在选菜后最后复核才出现，已有 **2**。预算相关替代项可由 Go 单独查并标注 |
| 两人配餐、共享预算 | 模型提出查询 | search_menu 触发 planAnswer | Go 已计算结果，无需第二次选 ID | 首次命中 **1**，金额和组合来自 Go |
| 指定卡事实、口头选择 | 调事实工具或选择工具 | lookup_fact / choose_card | 直接终结分支无第二次 | **1**，选择写入随终态事务提交 |
| 查营业名单并追问依据 | 模型提出有 scope 的查证 | lookup_fact 返回已核实结果 | 模型确认，或再查一次后确认 | 一次工具后结束模型回答为 **2**；两轮工具后回答为 **3**。业务仍发布核实结果 |
| 第一次只答话，Go 判定必须查菜单 | 本次模型只回答 | 此次无 | 业务重新创建 Runner，补充要求查询 | 如果补查后正常选菜是 **1+2=3**；再次拒查会失败 |
| 查询失败、供应商异常 | 取上下文已出错则没有首次模型调用；首个工具内 SQL 出错时已有一次 | 可能执行 | 后续选择阶段出错时此前调用仍计数 | 分别可为 **0、1、2** 等，必须结合故障位置。工具参数解码故障与业务闭包设 toolErr 的路径也有区别 |
| 重放、未通过认证、受理前拒绝 | 无 | 无 | 无 | 新增 **0** 次；demo/menu 同样不调用供应商 |

上述分支来自 `A/dialog.go:91 search、:129 run、:185 attempt`、`A/model.go:53 runDialogModel`、`A/menu_turn.go:218 verifySelection`。`H/dialogue_test.go:120 dialogueRun.send` 是现有测试计数证据入口：比较模型请求数量、读取终态，再发同编号确认无新增调用。本次只读了测试源码。

## Part 5 — Context & Session Audit

| 上下文 | 实际持久化、读取与注入 | 边界 |
| --- | --- | --- |
| Conversation History，对话历史 | `C/messages.go:57 AcceptWithCard` 预写两条消息。`C/dialog.go:72 RecentDialog` 只取 owner + conversation 的 completed 轮次，按助手 seq 倒排取最近 6 轮，再恢复正序，每条用户与助手正文分别截到 400 字符。`A/provider.go:74 dialogueHistory.GenerateContent` 每次构建请求时在本轮首条 user 之前插入历史 user / assistant 对。 | 失败、pending、历史工具消息、完整卡片 JSON 和模型推理均不随这六轮正文注入。当前原话在 prompt 的 current_user_text，最多 4000 字符。 |
| User Profile，长期资料 | `S/internal/user/account.go:58 ReadProfile`、`M/search.go:164 ReadCandidateProfile` 按账号取偏好与忌口。`A/dialog_context.go:29 loadDialogContext、:83 prompt` 将资料带入模型，文本字段各截到 500 字符；查询时独立重读原资料。 | 无资料账号在 dialogue 路径可选餐。完整资料中限制文本经 TrimSpace 后不等于“无忌口”，会进入待核实状态。这里没有通用的自动长期资料写入工具。 |
| Current Meal Intent，本餐意图 | `C/meal_search.go:18 MealSearch、:33 ReadMealSearch` 保存时段、预算、关键词、偏好、排除、已展示 food_id、店铺、配餐及来源。`C/dialog.go:18 PendingMeal、:45 ReadPendingMeal` 另存待确认与 unresolved。Go 在 `A/dialog_context.go:240 base、:261 merge、:462 bindSearch、:583 finish` 决定继承、更新、清除。`C/finish.go:17 CompleteWithMealSearch` 与终态一起提交。 | 按校园日期使旧条件失效。已确认与待确认可以同时存在；普通插问不应清掉旧餐。跨会话沿用是有意设计的例外，见下文。 |
| Recommendation Snapshot，展示快照 | `C/recommendation.go:12 LatestRecommendation` 取会话最近已完成推荐的 result_json；`A/dialog_context.go:83 prompt` 仅把前几张卡的菜名和餐厅按展示顺序交给模型。`A/dialog_facts.go:247 factPositions、:277 snapshotReply` 可按序号读取原卡。`C/card_reference.go:19 validate、:60 Source` 验证显式引用的账号、会话、源助手消息和实体。 | 最近推荐和最近一次展示的菜单卡集合是两个读法。`C/recommendation.go:32 LatestDisplayedMenu` 也考虑餐厅和备选卡；口头选择用它避免误选旧菜。营业列表另以 `A/venue_query.go:25 previousVenues` 定位历史范围。 |

**两种 Session 的关系。** 每次 runDialogModel 新建 SDK Runner；没有传入共享 SessionService，SDK 在 `runner/runner.go:385 NewRunner` 配置自己的内存服务，`:530 Run、:602、:840、:879` 获取 session 并记录调用内事件。固定的 current-user/current-turn 属于这个临时 Runner；跨 HTTP 轮次的业务身份来自认证与 SQLite。框架保存本次工具往返，业务重新注入以往完成的公开答复。包装器复制请求再插入历史，不会在同一原请求上不断追加旧消息。没有从这条路径确认跨账号串线；将来若共享 Runner 或改变 SessionService，固定键必须先替换。自然语言里出现上次的菜名与结构化卡同时提及同一道菜，这是上下文冗余，与重复存两份会话历史有区别。

**上下文可能不一致的三处。** 一是模型只见截短文本和少数卡名，可能无法消歧，工具必须从完整快照读取。二是 `A/dialog_context.go:583 finish` 再次解析原话才能保存部分来源；`:504–540 bindSearch` 可按子句成功绑定，两个判定未必给出相同结果。条件已经生效但来源轮次可能缺失。三是失败历史 DTO 含 text 和 request_id，却缺原 card_ref，详见 Part 8。跨会话继续上一餐限本人显式提出并确认，来源状态由摘要指纹和校园日期绑定，见 `A/resume.go:14 prepareResume`、`C/resume.go:14 PreviousMeal、:43 LastResumeOffer`。

## Part 6 — Tool & Recommendation Audit

### 实际注册的工具

| 名称与开放条件 | 输入、描述和输出 | 执行路径与错误 |
| --- | --- | --- |
| search_menu，普通模式 | 可选 meal（breakfast/lunch/dinner）、keyword、十进制字符串 max_budget_yuan、完整原话数组 exclusions、preference。当前支持的菜式与偏好有限。描述要求菜单候选符合原话和已确认条件。正常返回 option 数组，每项仅有 variant_id、food_name、restaurant_name、可空 price_yuan。 | `A/model.go:45 menuLookupTool` → `A/dialog.go:185 attempt 中的 search、:91 search` → `A/dialog_context.go:462 bindSearch` → `A/menu_turn.go:78 read`。menuArgs 拒绝 null 和未知键，金额和关键词另行校验（`A/menu_args.go:16 menuArgs、:24 UnmarshalJSON、:58 criteria`）。条件冲突通常变业务澄清；系统错误走 worker 失败。模型误调且无饮食证据时也可能得到空数组再自行回复。 |
| search_menu，已保存的换批 | 同名函数切到空结构体 schema，时段、预算、忌口及已展示集合由服务端读取。 | `A/model.go:45 menuLookupTool`、`A/dialog_context.go:462 bindSearch`、`A/menu_turn.go:78 read`、`A/next_batch.go:90 saveSearch`。按 food_id 去重，改规格也不会绕过。没有可沿用条件时澄清。 |
| lookup_fact，普通模式 | kind 为 restaurants、restaurant_menu、dish、hours、snapshot、compare；按需传 scope、name、date、从 1 起的 positions。营业范围支持 open_now、previous_matches、other_hours。声明的 Go 返回类型是 string。 | `A/dialog.go:228 attempt 中的 facts` → `A/meal_followup.go:47 lookupFollowup` → `A/dialog_facts.go:57 dialogFacts` 或 `A/restaurant_facts.go:22 restaurantFacts`。特定营业查询将核实的 answer 序列化成文本返回模型，可在同轮继续查；很多其他查询返回空字符串，同时将完整答复留在 final。不可辨识实体通常澄清。重复调用会受到阶段、查询日期及指代检查。 |
| choose_card，仅明确口头选择 | Go 识别“就吃/就选第几个”等整句后，只注册此工具，输入空对象。描述指向用户实际看到的卡片序号。工具返回空字符串，最终业务答复经事务写入 choice 回执。 | `A/choice.go:13 chooseCommand、:15 chooseCard`；`A/dialog.go:249,289 attempt`。越界、最近仅有餐厅卡、含不适用的显式引用都不会写入。合法时先暂存 SelectServing；实际写入发生在结束事务，见 Part 7。模型没有发起工具调用时也存在 Go 按明确命令执行的后备路径。 |

工具串行；一次 SDK 运行最多两轮工具迭代。该限制与“最多查两次 SQLite”无关：一次工具可能查资料、营业时间、多个规格或两种备选。后台轮次共享 30 秒 deadline。未见为每个工具独立配置的业务超时或统一重试次数；重新选菜、HTTP 重放、供应商传输重试是三个不同机制。`A/model.go:53 runDialogModel`、`H/turn_executor.go:87 execute`、`A/serving_plan.go:241 budgetAlternatives`。

### 谁做决定，谁提供事实

| 职责 | 当前责任人与证据 |
| --- | --- |
| 理解意图、提取条件 | DeepSeek 从原话提议工具和字段；Go 用 verifiedSpeech、pendingSpeech、bindSearch 和 menuArgs 再解释、合并或拒绝。见 `A/model.go:38 dialogInstruction`、`A/dialog_context.go:181,462,625`、`A/menu_args.go:58 criteria`。 |
| 决定工具与补查 | 模型从开放的工具选；Go 可只开放 choose_card、要求重新调用 search_menu、查某张卡价格或名单。外层 run 决定是否重选。见 `A/dialog.go:129 run、:249,289,320 attempt`。 |
| 执行查询、价格与忌口 | SDK 调 Go 函数；SQLite 提供事实，Go 判营业时间、过滤反馈、比较预算。模型不接收账号 ID 参数，也不执行 SQL。见 `M/search.go:136 personalSearch、:193 searchOpen`、`M/detail.go:86 PriceFen、:110 matchingVariants`、`A/menu_turn.go:78 read`。 |
| 选哪些菜 | Go 先排序、压缩候选；常规路径由模型在已提供的规格里排序选择。多人同店、数量和共享预算由 Go 的组合算法决定。见 `A/recommend.go:123 optionsFor`、`A/menu_turn.go:218 verifySelection`、`A/serving_plan.go:111 cheapestMeal、:193 planAnswer`。 |
| 最终正文与卡片 | 纯对话正文可由模型生成；推荐摘要、理由、许多事实及安全说明由 Go 生成。卡片、币种、价格、餐厅、位置、图像、来源引用由 Go 组装。见 `A/dialog.go:185 attempt`、`A/dialog_reply.go:118 directReplyOK、:139 dietaryReply`、`A/recommend.go:206 renderSelection、:240 addSources、:265 buildCard`。 |

### 候选到最终卡片的校验链

1. `M/search.go:136 personalSearch` 在只读事务中取得本人资料与菜单。`searchOpen:193` 匹配名、别名和标签，排除停用店、停用或暂缓菜、加点和指定的单点主食，排除本人不喜欢的菜，喜欢项优先。Go 按上海时区和营业记录分开开放、打烊与未知。普通搜索接口另有语义，推荐过滤仅在有 owner 的个性化查询生效。
2. `M/detail.go:86 PriceFen、:110 matchingVariants` 对预算按整数分比较。未知价格在有上限时排除，无上限时允许作为未知，零元仍为零。`A/menu_turn.go:78 read` 对当餐 exclusions 直接给出缺乏逐菜依据的结果；`M/search.go:164 ReadCandidateProfile` 对长期忌口保守处理。**卡片路径有确定性限制；自由文本的过敏保证检查仍有语言识别边界。** 后者见 `A/dialog_reply.go:63 asksDietaryFit、:91 needsDietaryEvidence`。不能仅靠这些正则证明所有自然语言答复都安全。
3. `A/recommend.go:123 optionsFor` 每道菜挑一个实际规格，优先最低已知价，最多 36 道；用 offered 映射保存变体及完整菜单对象。`A/menu_turn.go:218 verifySelection` 拒绝缺少集合、超出三道、伪造或重复 ID；以最新合格集合再次匹配 variant_id 和原 food_id。猜到其他菜品的 ID 不能使其进入这次正常推荐。
4. 复核是再次查询有效规格、本账号反馈和限制，故可能舍弃刚涨价、下架或已不喜欢的菜。数量必须达到 min(3, 当前合格候选数)，否则回外层再试一次；如果最终确实空集可以得到 no_results。价格、来源来自此次读取。事实对应的是读取时刻，读取与终态写入之间仍存在变化窗口。`A/dialog.go:129 run`、`A/recommend.go:206 renderSelection`。
5. **几个重要例外。** 少于三张时有 partial 和数量原因。正常主卡和 alternatives 含义不同：后者可以是已打烊、预算内其他菜式，或明确标出超额的同菜式，不能计为合格主推荐。多人配餐从当前读取的菜单按分计算总预算，可以合并数量；该分支直接完成，跳过常规模型选 ID 后的第二次读库。见 `A/dialog.go:103–122 search`、`A/serving_plan.go:193 planAnswer、:241 budgetAlternatives`、`A/recommend.go:277 addClosed`。

## Part 7 — Streaming & Reliability Audit

**两条不同的流。** DeepSeek → SDK 是供应商 SSE。SDK 聚合工具参数、内容和结束标志，项目适配器过滤部分帧，要求恰一项完整 choice，普通文本必须 stop，工具必须 tool_calls；上游提前 EOF、长度截断等不能当作有效完结。`A/provider.go:15 deepSeekRequest、:30 GenerateContent` 和 SDK `model/openai/openai.go:2603 emitStreamingFinalResponse、:2717 createFinalResponse`。浏览器收到的是应用 SSE，来源为 Go 的公开进度、已核实正文及已提交快照。不会逐 token 转发供应商文本、工具 JSON 或私有推理。工具循环可以产生多个 progress；正常单餐先生成一次完整摘要。复合事实可以先发布核实的位置，再发布下一段价格。见 `A/meal_followup.go:47 lookupFollowup`、`A/dialog.go:23 NewDialogue、:129 run`。

| 应用事件 | 内容及语义 |
| --- | --- |
| accepted | 受理事务提交后发送 request_id、用户消息 ID、助手消息 ID。 |
| progress / text_delta | 均可零次或多次，正文是临时预览。工具回调发公开进度；未发过预览时，Handler 在成功提交后可从结果补一次正文。 |
| result → done(completed) | 重新按 owner、会话、client_message_id 读到已提交结果才发布。result 是完整正文和卡片。done 表示本业务轮次已结束，与供应商的一次 finish_reason 含义不同。 |
| error → done(failed) | 失败已持久化，含 code、message、retryable。连接提前断开或终态读回失败时，可能收不到 done。 |

协议端点见 `H/messages.go:18 registerMessageRoutes、:70 sendMessage、:135–158`。React 在 `W/services/chat.ts:84 submitChatMessage、:130` 用 fetch 消费 POST 响应，区分 SSE 与重放 JSON。多次模型请求不重复创建聊天消息；前端以终态替换预览，历史保存一次最终正文。工具确实可以重复查库、发多个进度。慢订阅者缓冲 64 条，写满后停止该轮实时预览，提交不被堵塞。见 `H/turn_executor.go:36 submitCard`。

**持久化的两个事务与取消语义**

- **受理事务。** `C/messages.go:57 AcceptWithCard` 先按 owner + 会话取得 SQLite 写锁，再比较旧 client_message_id 的文本与 card_ref。同内容返回旧轮次，异文或异引用冲突；已有不同 pending 返回 busy。新请求预留 request_id 和两个消息 ID，写用户正文、空助手占位及可选引用，最后提交。`S/migrations/005_turns_messages.sql:3,17` 约束会话内客户端 ID 唯一、每会话最多一个 pending。不同会话可分别执行，SQLite 写入仍受数据库锁约束。
- **后台执行。** HTTP 断线结束当前订阅，worker 使用服务级 context，继续执行。关服显式取消，工作协程等待收尾；轮次执行限 30 秒，终态持久化另有 5 秒上下文。当前聊天路由没有面向用户的取消任务接口。`H/turn_executor.go:25 newTurnExecutor、:69 close、:77 invoke、:87 execute`。panic、deadline、供应商错误和存储失败映射到错误终态；客户端应看状态字段。
- **成功或失败。** `C/finish.go:17 CompleteWithMealSearch` 只允许 pending → completed，助手正文、本餐变更、待确认变更和可选用餐选择随同一事务提交。`Fail:64` 只对 pending 写失败；失败保留可追踪的用户消息与助手占位，普通预览不会成为成功历史。若连 Fail 都不能写入，worker 只记日志，pending 可能滞留。`C/finish.go:79 InterruptPending` 在服务启动前全量标为 interrupted：适合单实例，同库多实例重启时可能中断别人仍在处理的轮次。
- **口头选择与点击。** 口头“就吃第二个”走聊天工具，普通“就吃这个”不匹配当前序号命令。业务在 `A/choice.go:15 chooseCard` 先标记待写，`C/choice.go:18 chosenServing.save` 使用服务端请求 ID 派生幂等键，在终态事务内调用 `feedback.CreateChoiceTx`。规格消失时改为澄清；回执只在提交后可见。独立 HTTP 创建/读取/删除使用 `H/choices.go:14 mealChoices`，同一领域写入入口见 `S/internal/feedback/choice.go:41 CreateChoice、:55 CreateChoiceTx`。撤销是按 owner 的单条原子 UPDATE，保留 deleted_at 和占用的客户端编号，重复删除不会重置时间（同文件 `:110 DeleteChoice`）。
- **刷新与重放。** 用户可按会话和客户端编号定位原轮次，页面恢复默认最多查询 15 次、间隔 2 秒。失败时同编号 POST 仍得原失败；希望重新执行时要发新编号。未确定时可再次读取，不代表服务器没执行。`H/messages.go:40 lookupTurn、:52 messageHistory`、`W/features/recovery.ts:27 recoverTurn`、`W/pages/ChatPage.tsx:403,739,745`。状态主线为 pending → completed 或 pending → failed，服务重启不续跑未完成的模型推理。

## Part 8 — Problems & Severity

分级按发生时的影响。源码可直接确认的条件分支与潜在风险分开描述。**本次未确认 P0 事件。** 静态阅读不能证明生产环境不存在数据泄露或竞态。

| 等级 / 发现 | 触发条件与影响 | 代码证据 | 建议 |
| --- | --- | --- | --- |
| **P1 代选意图被拦在工具前** | 用户已把决定交给助手，未给预算或主食。模型即使选择查菜单，Go 仍要求从用户原话及状态重建条件。“不知道吃啥”本身已被 mealSuggestion 识别。例如，当用户只表达代选、会话尚未确认餐次，而模型根据上轮助手提议擅填 dinner 时，matchesFixed 会拒绝该参数。这里本可省略餐次按当前时间查询，却可能变成四项通用追问。截图中的文案来源已定位，那次请求的实际参数尚未确认。 | `A/dialog_context.go:176 mealSuggestion、:181 verifiedSpeech、:293 restrictionQuestion、:462 bindSearch、:555；A/menu_args.go:252 matchesFixed`；`A/menu_turn.go:28 genericClarification`；`A/dialog.go:215 attempt` | 接受无新增筛选项的代选，继承已有条件。将预算、忌口、歧义等具体校验结果交回模型，去掉整句获准才可查询的门槛。 |
| **P1 不同推荐分支的复核时刻不同** | 普通选 ID 路径会重读菜单和反馈；配餐、预算备选由 completedPlan 直接完成。初次读取后、发布前若有菜单或资料更新，后两条路径可能继续使用较早的数据。源码确认存在分支差异，本次未注入并发变更，未观察到实际越界卡片。 | `A/dialog.go:103–122 search、:143–155 run`；`A/serving_plan.go:193 planAnswer、:241 budgetAlternatives`；`A/menu_turn.go:218 verifySelection` | 建统一的发布前核验入口，分别验证主卡、多人总价和有标签的备选。保留各自业务语义。 |
| **P1 大份数配餐缺少业务上限和可取消的计算** | 自然语言人数被接受到 MaxInt32，组合搜索按份数循环并累计条目。可重复选择且预算不构成有效约束时，计算和内存需求随人数增长；函数内没有 context 检查。30 秒 worker 时限不能强制中止纯 Go 循环。生产发生频率与资源影响尚未确认。 | `A/serving_plan.go:24 parseServingPlan、:111 cheapestMeal、:159–175`；`H/turn_executor.go:87 execute` | 按产品支持的聚餐规模设置上限，算法传入 context，及时停止；用小规模可控边界测试验证。 |
| **P1 条件性部署风险：重启会结束同库所有 pending** | 若两个后端实例同时使用同一数据库，其中一个启动时会把另一个实例正在执行的轮次统一标失败。单实例正常重启时，此设计用于结束遗留轮次。 | `S/cmd/server/main.go:73 run`；`C/finish.go:79 InterruptPending、:17 CompleteWithMealSearch` | V1 明确单实例部署约束；需要多实例时先引入执行者归属、租约和定向回收，再水平扩展。 |
| **P2 工具通过多个通道传递结果** | 同一工具可以返回真正数据、空字符串、nil 加闭包状态或作为 error 类型传递的业务成功。即便事实已回模型，最后可能忽略模型措辞；还可能在模型回复后由 Go 再执行查询。维护者很难从 tool schema 判断下一步和调用成本。 | `A/dialog.go:185 attempt、:228–249、:273–299`；`A/menu_turn.go:24 menuOutcome`；`A/serving_plan.go:15 completedPlan`；`A/model.go:53 runDialogModel` | 用稳定的业务结果类型区分事实、空集、歧义、条件冲突与操作回执；真正的运行异常继续使用 error。 |
| **P2 历史重试丢失 card_ref** | 点击卡片提问，轮次失败后整页刷新再点“再试一次”。新请求只发旧正文，多张卡时指代可能改变。首次请求及服务端受理表已有引用。 | `C/messages.go:57 AcceptWithCard、:127 Message、:143 History`；`W/pages/ChatPage.tsx:739 retryNew、:745 retryHistoryMessage`；`W/services/chat.ts:84 submitChatMessage` | 历史用户消息返回经授权的原引用，刷新后重试透传；区分按旧编号读回与用户新发一次请求。 |
| **P2 “旧卡标价”可能取成现价** | 有合法旧卡引用、用户没说“当时”、模型传 kind=dish 时，referencedFact 可提前读当前菜单。若已改价，语义偏离。此项在前序项目决策中已延期。 | `A/dialog_facts.go:208 referencedFact、:217、:325 currentCardReply`；`C/card_reference.go:60 Source` | 让事实工具显式携带历史或当前时间范围；歧义时只确认价格口径。 |
| **P2 新条件的来源信息可能丢失** | bindSearch 可以通过逐子句回退得到合法条件；结束时 finish 用原话再跑一次 verifiedSpeech，成功才设置普通字段来源。条件和来源可能不同步，后续解释“预算从哪一轮来”会受影响。 | `A/dialog_context.go:504–540 bindSearch、:583–603 finish`；`A/next_batch.go:90 saveSearch`；`C/dialog.go:12 SetOrigins` | 在绑定成功时产生一份带来源的条件对象，提交时直接使用。 |
| **P2 错误归因粗、失败收尾也可能写失败** | 供应商、工具、选 ID、输出核验多种失败对外合并为 agent_unavailable。若保存终态和失败补写都失败，轮次可能一直 pending，阻塞同会话的新请求直到修复或重启。 | `A/model.go:70–103 runDialogModel`；`H/turn_executor.go:87–117 execute`；`C/messages.go:57 AcceptWithCard` | 保留对用户稳定的错误码；服务端按请求记录失败阶段和安全的原因分类。对长时间 pending 设计可观测的回收机制。 |
| **P3 同名 Runner 和重复择价规则提高阅读成本** | 业务 Runner 是函数，SDK Runner 是带 session 的运行器；普通候选和多人配餐各自实现“优先最低已知规格”。改择价规则时容易漏一处。 | `A/runner.go:32 Runner`；`A/model.go:61 runDialogModel`；`A/recommend.go:123 optionsFor`；`A/serving_plan.go:66 mealServings` | 区分两个执行层的名称；提取共同的单菜择规格逻辑，保留各自候选上限。 |

## Part 9 — Keep / Refactor / Remove

| 决定 | 对象与理由 |
| --- | --- |
| **Keep** | 标准 LLMAgent/Runner 和 OpenAI 适配器；网络层已具备多步调用能力。保留只向模型给合格候选、按 ID 复核、整数分计算与来源绑定。保留 SQLite 业务会话、同编号重放、终态与选择原子提交、已核实文本的 SSE。依据见 Parts 2、6、7。 |
| **Refactor** | 首先改 `A/dialog.go:185 attempt` 与三个工具的返回契约，再改 `A/dialog_context.go:462 bindSearch`。将硬限制、授权、展示顺序、数据有效性留在 Go，将理解用户、选择工具、继续查证和组织答复交给模型。 |
| **Remove，满足替代条件后** | 统一工具结果和输出协议后，删除四项通用澄清与同一事实的双向终态通道；把 `optionsFor` 与 `mealServings` 中相同的单菜择规格代码合并。事件消费侧的第二套参数解析可在确认工具入口验证完备后缩减。保留独立的幂等、身份、最终复核。demo/menu 是现有独立对照调用方，不能仅凭名称相似删除其实现。 |
| **Defer** | 多 Agent、换语言或框架、把关系型菜单迁入向量库、额外的意图提取模型调用、分布式消息队列。现有问题可由工具契约、权责和状态修正解决。这些组件需要新的业务或部署证据。 |

## Part 10 — Recommended Target Architecture

建议的 **V1** 是单一模型工具循环，外面包一个可靠的轮次执行器。业务事实由确定性工具提供，模型对正常业务结果作下一步决策。本节是目标，与 Parts 2、3 的现状图分开。

| 决定 | V1 做法与理由 |
| --- | --- |
| 1. 保留常规两阶段调用 | 模型先查询，看到真实候选后再选，能降低虚构菜品的风险。闲聊允许一次；需要消歧时可多一步；调用次数由任务与总时限约束。 |
| 2. 保留标准 LLMAgent | 现有 SDK 可声明工具、调用模型、接收工具结果与继续迭代。减少业务层自己维护协议的面积。 |
| 3. 保留 SDK Runner 和外层可靠执行器 | SDK 管一次模型运行；外层管 HTTP 受理、持久化、断线与幂等。先保持临时 SDK session、SQLite 跨轮记忆，避免引入两个跨轮权威数据源。 |
| 4. 由 SDK 执行工具循环，DeepSeek 决定业务下一步 | search_menu 可空参并继承原条件。工具返回 candidates、歧义对象、缺失证据、条件冲突或操作回执。事实和澄清反馈给模型；由模型决定继续查、只问一个具体问题或结束。整个用户轮次共用可观测的调用与时间预算。 |
| 5. 单一上下文构建 | 认证后生成本账号、本会话的有限角色历史、已确认与待确认条件、来源轮次及稳定的展示/点击引用。模型只提议条件变化；Go 绑定归属、保存明确限制；涉及过敏等硬限制而无法核实时保持待确认。这样可减少整句必须匹配白名单的场景。 |
| 6. 统一最终回复 | 模型提交“公开正文 + 引用已核实事实/候选/暂定操作”的提议。Go 验证语义一致性和结构；价格或归属不符时把具体差异交回模型。安全断言必须有相应数据，无逐菜配料证据只能报告未知。系统故障或到限返回既有失败协议。操作成功回执必须在事务提交后发布。 |
| 7. 复用现有 SSE | 保留 accepted、progress、text_delta、result/error、done。进度来自真实动作；只有可核实正文才发布，历史统一读终态。这样无需对 React 做协议迁移。 |
| 8. 数据可信 | ID 必须来自本轮允许集合；主卡、配餐与备选在发布前分别校验餐厅、规格、价格、个人限制、金额与来源。备选明确标注放宽的维度。数据库事实附来源或读取时刻，模型不能把未知值写成零或安全。 |

## Part 11 — Refactoring Roadmap

各阶段的测试是建议的后续验收，本轮没有运行。优先保留当前调用方和已提交数据的兼容性。

| 阶段 | 涉及文件与改动 | 前置条件 | 验收标准与回归 |
| --- | --- | --- | --- |
| **Phase 0 修复明确缺陷** | `A/serving_plan.go` 约束人数和处理取消；`C/messages.go`、`W/services/chat.ts`、`W/pages/ChatPage.tsx` 保留历史引用。将开放代选、旧卡价口径和工具短路录为可复现行为。 | 确定支持的人数边界；为两家同名菜、改价前后和失败历史准备合成夹具。 | 超限在计算前得到业务反馈；同编号重放无第二条选择；旧卡失败刷新重试实际发送原引用。普通无引用旧消息仍可重试。延期的旧卡价格 P2 可单列。 |
| **Phase 1 明确职责** | 从 `A/dialog.go`、`A/menu_args.go`、`A/menu_turn.go` 开始，让 search_menu 返回候选或具体冲突。允许代选用空参数；集中硬限制与候选核验。再迁 lookup_fact、choose_card。 | 先冻结工具输入、输出、写入授权及结果合同。 | 固定同一句代选输入，改变“有候选 / 空集 / 所选涨价”三个工具结果，观察模型确实收到结果并选卡、解释或重选；错误条件不能进入候选、公开正文或历史。保留真假零价、未知价、重复 ID 回归。 |
| **Phase 2 整理上下文** | `A/dialog_context.go`、`A/provider.go`、`C/dialog.go`、`C/card_reference.go` 共用带来源的本餐状态和展示引用；统一“最近展示”和“显式点击”的边界。 | 有旧数据样本，明确缺字段默认语义和允许跨会话的入口。 | 不同账号、不同会话、跨日、服务重启、同一轮加入限制并追问、旧卡点选均可追踪。比较实际模型请求，每条已选历史只出现一次。 |
| **Phase 3 统一响应** | `A/dialog_reply.go`、`A/recommend.go`、`H/messages.go`、`W/services/chat.ts` 建统一的模型提议及服务端发布路径，保持原事件名和重放格式。 | 确定公开证据、待核实事实和暂定操作的语义。 | 完整接收时增量拼接与 result.text 一致；工具 JSON、半截文本和推理不外泄；中途故障、慢客户端及口头选择不出现伪成功。沿用 `H/lifecycle_test.go:288 TestVerifiedFactStream`。 |
| **Phase 4 简化 Agent loop** | `A/model.go`、`A/dialog.go` 合并重复纠偏入口；按每条业务请求记录 attempt、模型次数、工具类别、候选数、终态和延迟；保留合理的二次模型调用。 | Phase 1–3 跑通，可区分模型选择、工具结果、校验失败和用户可见文字。 | 两次正常选菜、部分结果、再查、重选及费用上限均能解释；替换模型输出也不能超预算或生成无依据保证。再用真实 DeepSeek 做小样本验收，分别报告逻辑次数与网络重试。 |
| **Phase 5 完善可靠性** | `H/turn_executor.go`、`C/finish.go`、`S/cmd/server/main.go` 完善失败落库告警、陈旧 pending 回收与单实例启动约束。若部署需要多实例，另设计执行租约。 | 确定部署拓扑、允许的最长 pending 时间和回收责任。 | 注入数据库短时不可用、超时、断线、崩溃和并发提交；同一轮最多一个终态，选择与终态一起提交或一起回滚。多实例发布以前必须验证一实例重启不终止另一实例的活跃请求。 |

**交给下一位架构顾问的首个决策。** 先用一个可观察的菜单查询合同证明“改变工具返回，模型会改变下一步”，同时以相同案例验证预算、忌口和幂等。只有这条链稳定后，再迁其他工具；两次调用本身无需优化掉。
