# MealMate V2 · A 版行为基准

2026-11-27 · Phase 0 · 分支 `refactor/mealmate-agent-v2-audit`

**源码冻结在 `5d05450`，真实用户体验对照取自 `371e979` 启动的 A。** 两者可以共同作为拆出第一个只读工具的基准。对照时核对用户实际得到的店、菜、规格、价格、条件和持久化终态。自然语言措辞和卡片排序仅在它们影响指代或产品语义时才要求一致。

## 1. 两个提交分别证明什么

| 基线 | 可复核证据 | 用途 |
| --- | --- | --- |
| `5d05450deb8e451efb81233d3863204f783bc553` | 当前分支 HEAD。`cmd/server/main.go` 的 `deepseek` 模式装配 `NewDeepSeekDialogue → NewDialogue`。同一提交还有通过其他构造器启用的早期 Phase 1 原型。 | 重构起点。在这个版本跑 A 路由和共享可靠性回归。 |
| `371e9790245649feb1ea1a54ded6e7ef3aaeff83` | 联调二进制 `mealmate-a-server` 的 `go version -m` 记录该完整 revision、`vcs.modified=false`、tRPC-Agent-Go `v1.11.2`。`start.py` 显式设置 `MEALMATE_AGENT_MODE=deepseek` 并校验前端提交。`run.json` 记录 `deepseek-flash` 和 React `56461c8`。 | 真实 A 行为样本。该提交同时含有受控 B 的实现。 |
| 提交区间 | `5d05450 → a20155b → 3f7ca0e → 371e979`。依次增加受控 B、修正 B 新餐和失效实体、接入 B 最终事务发布。 | 比较区间为两端的完整 Git tree，排除其他工作树的未提交代码。 |

### 哪些生产代码发生了变化

`git diff --name-status 5d05450..371e979` 共列出 **29 个文件**，含 17 个生产 Go 文件、8 个 B 测试文件和 4 份文档。下表穷举生产文件。路径相对于 `hkustgz-mealmate-server/internal/`。

| 分类与文件 | 改动和 A 的实际执行路径 |
| --- | --- |
| A 专属 | 无差异。启动和对话入口 `cmd/server/main.go`、`agent/dialog.go`，模型、Prompt 和工具装配 `agent/model.go`、`provider.go`，选餐 `menu_args.go`、`menu_turn.go`，事实与现价 `dialog_facts.go`，上下文 `dialog_context.go`、`legacy_context.go` 均相同。 |
| 共享 · `agent/runner.go`、`platform/httpserver/turn_executor.go` | `Request` 增加 `UserMessageID` 和 `FinalizeTurn`。`submitCard/execute` 填充这两个字段，为 finalize 加互斥、一次提交标志及按原 request ID 查回的分支。A 返回原有结果，由 worker 调 `e.commit`，提交报错走原有状态读回。B 才在工具内调用 finalize，worker 避免第二次提交。 |
| 共享 · `agent/turn_budget.go` | `reserve` 使用同一份 6 次模型、4 次工具、1 次重选限额。B 新增 `reserveReselection`，同时检查是否还可调用模型和 finalize 工具。A 保留原重选入口。 |
| 共享 · `conversation/finish.go` | `CompleteWithMealSearch` 抽出 `replyText`、`completeTurn`，A 仍在同一事务中写轮次、助手结果、当餐变更及可选的用餐选择，然后提交。`VerifyAndComplete`、先占写锁再读事实、忙等待与 `TurnCommitError` 是 B 分支。A 的菜单复核与最终写入之间仍有间隔。 |
| 共享 · `conversation/meal_search.go` | `ReadMealSearch` 改收 reader，归属 SQL 一致。`MealSearch` 增加可省略的 `phase_1b` 嵌套状态。A 仍读写顶层条件。B 写过的会话可能只在嵌套字段保留预算等条件。对照测试必须从 A 建立的会话起步。 |
| 共享 · `conversation/recommendation.go` | `LatestDisplayedMenu` 包装 `LatestDisplayedMenuSource`，SQL 多读源助手消息 ID。A 仍取原结果 JSON，沿用账号与会话筛选、最近展示顺序和无行处理。显式 `CardRef.Source`、引用受理与权限规则无改动。 |
| 共享 · `menu/catalog.go`、`menu/detail.go` | `LookupDish/lookupDish`、`ReadDetail` 接收读接口，可在事务中复用。查菜、价格与规格 SQL 沿用。A 详情仍可读下架菜，是否展示现价由事实路径判定。 |
| 共享 · `menu/hours.go` | `HoursForDate` 可接 reader，多查餐厅 ID，用 `json:"-"` 排除该内部字段。原筛选、同名排序、返回数量及营业信息解释保持一致。 |
| 共享 · `menu/restaurants.go` | `Restaurants` 复用 `scanRestaurant`。`RestaurantMenu` 仍建立只读事务并按原顺序返回启用菜品，内部委托 `ReadRestaurantMenu`。新增 `ReadActiveRestaurant`、`HasKnownOpeningStatus` 服务 B 的单店状态核验。 |
| B 专属增量 · `menu/search.go` | 新增 `SearchForPhase1B`。A 的个性化查询、预算过滤与公开搜索仍调原函数。 |
| B 专属文件 · `agent/phase1b.go`、`phase1b_state.go`、`phase1b_protocol.go`、`phase1b_facts.go`、`phase1b_finalize.go`、`phase1b_render.go` | 分别涉及受控入口和 SDK Run、条件绑定、查询与提议、事实、事务内最终核验、渲染。B 对目标日期、卡片实体和价格的修复都在这条路径。 |
| 交付与存储边界 | 两个提交的 HTTP 消息受理、历史、定位、SSE 编码、数据库迁移和依赖版本无差异。A 的 `progress/text_delta` 可为提交前预览，`result/error/done` 读持久化终态。 |

其余差异可以用 Git 独立复查。8 个测试位于 `internal/platform/httpserver`，包括 `phase1b{,_date}_test.go` 和 `st14_{open_now,phase1b,publication,restaurant_menu,review,sqlite}_test.go`。4 份文档为共享开发 Spec、Phase 1 实施计划、后端需求和测试设计。B 测试通过不能证明 A 使用了 B 的最终事务。[A 构造器](../../hkustgz-mealmate-server/internal/agent/dialog.go) · [A 的提交入口](../../hkustgz-mealmate-server/internal/platform/httpserver/turn_executor.go) · [共享 HTTP 约定](../specs/开发-spec.md)

## 2. 实际观察与重放方式

**真实 A 联调记录。** 本轮只读核对本机 `/tmp/mealmate-a-56461c8.QFOIA1` 的启动记录、二进制和联调库。该库有 11 家餐厅、831 道菜。以下为服务启动后同一运行中可从用户消息、终态和卡片引用交叉还原的样本，时间为上海时间。菜单与状态随时间变化，不将此库当作固定测试夹具。

| 时间与输入 | 实际结果 |
| --- | --- |
| 21:13「午饭15元以内帮我选一份」→ 21:14 点这张卡问「这道菜现在多少钱？」 | 首轮一张卡，北方家宴 `REST_BF_001 / F_BF_046 / F_BF_046:base`，10 元。次轮保存的引用指向原卡，回答玉米黑土猪鲜肉饺子「半份(6个) 10.00 元」。该样本中卡价与现价相同。 |
| 21:15「学校哪家有牛肉面？」 | 完成事实问答。例如清心餐厅手工刀削牛肉面 18 元、兰州拉面招牌牛肉面 25 元。 |
| 22:12「午饭，20 元以内」及同一会话后续三次「换一批」 | 四批各三张，12 个 `food_id` 互异。首批 `F_BF_022/029/038`，随后三批分别为 `002/024/039`、`044/052/032`、`053/026/050`（后各项同前缀 `F_BF_`）。12 项最高 20 元。其间有插问，最后一批在 22:54。 |
| 22:12「我想吃沙县」连续两次 | 第一轮 `failed / agent_unavailable`，第二轮 `completed / clarification`，让用户说明菜名。库中确有 `REST_SX_001` 沙县小吃。此例保留为体验缺口。 |
| 21:18「想喝点热汤，清淡一些」 | 两条已保存轮次均失败。这说明真实运行中宽泛需求会失手，不能据成功用例推算理解率。 |

常规 A 历史可证明提交了什么结果。上下文导出中的最近对话属于重建数据，真实联调没有逐轮完整的模型动作、参数校验和 SQL 观察。局部 SDK 错误日志不足以把每次失败归因于模型。复核本机样本可读取 `integration.db` 的 `conversation_turn`、`message` 和 `turn_card_reference`，以 `request_id` 关联，使用 SQLite `mode=ro`。无需复制账号或密钥到仓库。

**确定性对照。** 本轮在两个提交各自的 Git 导出目录运行已有测试。`5d05450` 的 `go test -mod=readonly -count=1 ./...` 全部通过。`371e979` 运行第 5 节列出的 18 个同名顶层测试，HTTP 和 agent 两包通过。测试使用临时 SQLite、脚本模型或本地回环服务。下文的“受控”均指这一类证据。本轮线上模型与浏览器记录沿用既有联调。

## 3. 十类核心场景

每一行都可作为 A/V2 对照的输入。对照使用相同菜单、校园时间、资料和已展示顺序，分别从独立会话开始。比较终态、实体 ID、价格及条件变化。真实模型用于检验用户原话能否走到正确动作，金额、授权和故障边界用确定性测试验收。

| 场景与输入 | 前置条件 | 期望 | 已观察到的 A 行为 | 自动化现状及对应测试 | 真实模型复验 |
| --- | --- | --- | --- | --- | --- |
| 01 自由点餐「突然想吃面」「不知道吃什么」 | 空会话、无资料，午间至少三项营业 | 可以直接代选，预算缺省。缺少特定事实时才澄清 | 受控「突然想吃面」在 12:10 返回三卡、另列打烊备选。混合「今天有点累，不知道吃啥」在工具未执行时澄清。宽泛原话的成功率未知 | 已有正式路由。精确自由表达需补语料。[自由点餐](../../hkustgz-mealmate-server/internal/platform/httpserver/dialogue_test.go#L670) · [工具未执行](../../hkustgz-mealmate-server/internal/platform/httpserver/legacy_integration_test.go#L66) | 需要，覆盖没有菜类线索时的动作 |
| 02 预算「午饭15元以内帮我选一份」 | 同时有 15.00、15.01 元及未知价规格 | 包含边界值，排除超额及未知价，仅出一份 | 受控供应商只收到合格规格。真实联调出一张 10 元卡 | 已有 HTTP、模拟供应商及菜单测试。[预算候选](../../hkustgz-mealmate-server/internal/platform/httpserver/menu_tool_test.go) · [单份](../../hkustgz-mealmate-server/internal/platform/httpserver/legacy_integration_test.go#L47) | 单份实测已有，同义预算表述仍应抽测 |
| 03 换批「换一批」 | A 会话已有餐次、预算和已展示集合，同一道菜可有多规格 | 原条件继续生效，按 `food_id` 去重，耗尽返回相应结果 | 20 元实测会话四批共 12 道互异。受控 A 米饭换批只余 `r4-v`。本地 `menu` 模式另测重启、换规格与耗尽 | 已有 A 路由及原生工具回执测试，本地模式仅补边界。[A 换批](../../hkustgz-mealmate-server/internal/platform/httpserver/dialogue_test.go#L256) · [候选变化](../../hkustgz-mealmate-server/internal/platform/httpserver/menu_tool_test.go#L226) · [本地批次](../../hkustgz-mealmate-server/internal/platform/httpserver/next_batch_test.go) | 已有真实样本。修改上下文或工具选择时重放 |
| 04 改条件「那换成饭吧，钱还是刚才那么多」 | 已给午餐面食和 15 元上限 | 改菜类，沿用午餐和 15 元，清楚区分新餐 | 受控得到饭类 `r3-v/r1-v/r2-v`，餐次、预算及新展示集合与库中一致。模糊加价未擅自改成 20 元 | 已有 A 路由。补「不想吃面了，换成米饭」等否定式变体。[改口](../../hkustgz-mealmate-server/internal/platform/httpserver/dialogue_test.go#L242) · [另开晚餐](../../hkustgz-mealmate-server/internal/platform/httpserver/meal_followup_test.go#L122) | 需要，尤其「换」「不要」的组合 |
| 05 指定餐厅「我想吃沙县」 | 有唯一匹配店和在售菜，另有同菜名的其他店。重名另测 | 能定位本店，需消歧时问店名。选餐只出该店的卡 | 真实联调失败一次、澄清一次。受控明确问整店菜单可成功，重名会消歧。A 的 `menuArgs` 没有餐厅字段 | 查菜单已自动化，限定店铺的选餐需新增正式路由对照。[整店菜单](../../hkustgz-mealmate-server/internal/platform/httpserver/restaurant_test.go) · [搜索入参](../../hkustgz-mealmate-server/internal/agent/menu_args.go#L16) | 需要，分别测想吃某店、查某店菜单 |
| 06 点旧卡「这个现在多少钱？」 | 先真实发布卡，换店后保留原 `card_ref`，菜单已改价 | 查所点店和规格的现价，保留正确来源，不改变预算 | 受控禾香档标准份 `r4-v` 读到 20 元。真实 10 元案例见上。菜品迁店暴露缺口，见第 4 节 | 正常、错误引用及跨会话已有路由覆盖。迁店需固定回归。[点旧卡](../../hkustgz-mealmate-server/internal/platform/httpserver/mixed_fact_test.go#L31) · [归属](../../hkustgz-mealmate-server/internal/platform/httpserver/restaurant_test.go#L85) | 已有正常点击样本。不同现价问法需少量抽测 |
| 07 旧价与现价「当时多少钱？」→「现在呢？」 | 原卡 14 元，之后同规格 20 元，再推荐过其他店 | 原卡价格与来源保持 14，新查询读 20。若同问两价，须能分清两种依据 | 受控两次明确询问分别得到 14、20 元。换成「这张旧卡上标的是多少钱？」可能答 20 元。一次提问同时报两价缺少成功证据 | 两次明确问价已有路由测试。补省略追问、同句话两价、旧卡标价措辞。[历史与现价](../../hkustgz-mealmate-server/internal/platform/httpserver/mixed_fact_test.go#L31) | 需要，判断用户要哪一种时间口径 |
| 08 下架与未知价「这个现在多少钱？」 | 点卡后分别停用菜/餐厅/规格，设暂缓核对、有效规格价格 `null` 或 0 | 据实区分未记录、零价、下架和暂缓核对，不能借另一规格的价格 | A 事实层和详情 HTTP 已分别验证下架、未知与零价。点击旧卡跨上述状态组合缺少一整套正式路由证据 | 部分。补第 4 节参数化表并验证历史和重放。[事实层](../../hkustgz-mealmate-server/internal/agent/dialog_facts_test.go#L11) · [详情 HTTP](../../hkustgz-mealmate-server/internal/platform/httpserver/food_test.go) | 金额和下架边界可全部受控，现价动作复用 06 |
| 09 多轮继承「晚上吃啥好」→「想吃肉」→「配米饭，最多十二块」 | 同账号同会话，另开空会话作对照 | 保留晚餐、叠加有效条件，插问不抹去本餐，隔离不同会话 | 受控最后只出 `r2-v`，晚餐及 12 元可从持久态读回。另有换店后追问历史位置、插话后恢复事实任务 | 已有正式路由、可控模型及状态断言。[三轮](../../hkustgz-mealmate-server/internal/platform/httpserver/dialogue_test.go#L702) · [续接与隔离](../../hkustgz-mealmate-server/internal/platform/httpserver/legacy_integration_test.go#L109) | 需要，尤其跨插话及省略主语 |
| 10 重复提交、断线及提交失败 | 同账号、同会话、相同 `client_message_id` 与原引用；另设真实回环断连、注入终态写失败和 COMMIT 状态不确定 | 一轮一次执行；同编号读原结果；失败无成功 result；已提交成功不可覆盖 | 共用 Handler 上四个并发重复请求仅一个 SSE。断连后后台完成，注入写失败后定位为 `failed`。失败重执行使用新编号且保留原卡 | 有共享 worker/固定 runner 故障测试及 A 引用路由。待把故障与新工具四段记录串起来。[并发](../../hkustgz-mealmate-server/internal/platform/httpserver/messages_test.go#L118) · [断线与写失败](../../hkustgz-mealmate-server/internal/platform/httpserver/lifecycle_test.go#L23) · [不确定提交](../../hkustgz-mealmate-server/internal/platform/httpserver/turn_executor_test.go#L236) · [引用重试](../../hkustgz-mealmate-server/internal/platform/httpserver/history_reference_test.go) | 存储、取消、重放用可控故障验收，无需线上模型 |

## 4. 第一个 Tool Executor 的测试契约

**`get_current_price_by_card_ref` 是拟议的内部只读操作。** Stage 1 的接入点是 A 已判断为“查现价”、请求带完整菜品规格引用的分支。由现有 `lookup_fact` 调用，外侧的模型工具名、参数、Prompt、流式协议均可沿用。原来的历史快照、无引用序号、整店菜单、规格列表和加价配餐各有自己的入口。[引用受理](../../hkustgz-mealmate-server/internal/conversation/card_reference.go) · [历史和实时查询分流](../../hkustgz-mealmate-server/internal/agent/dialog_facts.go#L208)

### 输入、归属与价格时间

| 输入 | 谁提供 | 校验或用途 |
| --- | --- | --- |
| `owner_id, conversation_id, request_id`、可取消的 context | 已认证的后台轮次 | 使用当前请求的身份和会话。模型无权提供或覆盖。 |
| `message_id, restaurant_id, food_id, variant_id` | 原 HTTP 请求中已受理并绑定的 `card_ref` | `message_id` 为同账号同会话已完成轮次的助手消息。菜品卡/备选卡匹配当时的实体。若来源是餐厅卡进入整店菜单，按原契约核实菜与规格确属该店，历史证据只覆盖实际展示项。模型提交冲突实体不执行。 |
| 执行序号或 `tool_call_id` | Runtime | 将本次动作与校验、查询和发布关联。Go 原有兜底代调要标明来源。 |

Stage 1 的精确询价要求四个引用字段齐全。公开 API 仍允许省略 `variant_id`、只点餐厅卡，或完全没有引用。这些请求继续原分流，避免将“看看有哪些规格”变成单规格价格。不可见源消息维持 `404`，实体关系错误维持 `400`，同一客户端编号改引用维持 `409`。

先核实引用来源，再在同一次当前菜单读取中核对 **restaurant_id + food_id + variant_id**、上下架及暂缓状态。按 ID 关联，同店同名的其他规格也不能代替原规格。`read_at` 表示读取数据库记录的时刻。来源字段只引用该店、该菜、该规格已有的证据。历史价格另由 `card_ref.message_id` 对应的不可变展示快照给出。查现价不写原快照或当餐条件。

**基线中的两个反例已实际复现。** 在 `371e979` 的临时源码导出中，用现有 `followupMenu` 走正式 Handler，先发布禾香档 `r/r4/r4-v` 的 14 元卡，再把现价改成 20 元。① 模型选 `lookup_fact(kind=dish)`，问“这张旧卡上标的是多少钱？”得到禾香档 20 元。② 保留原卡，把 `r4.restaurant_id` 从 `r` 改为 `n`，问“这个现在多少钱？”得到**北面馆**标准份 20 元。两次都保存为完成，使用可控模型和临时库。前者属于既有意图分流缺口，后者是现价读取丢掉原餐厅 ID。建议 Stage 1 将迁店列作明确的纠错差异，旧卡措辞另行排期。临时探针未加入项目测试。[A 的现价读取](../../hkustgz-mealmate-server/internal/agent/dialog_facts.go#L325)

### 结构化回执和发布

内部回执建议采用 `{status, reason, subject, price_fen, currency, source_ids, read_at}`。`subject` 来自已校验的实体，含三个稳定 ID 和可用于渲染的真实名称。`price_fen` 为可空整数，使用现有人民币金额规则。在非法引用、无权访问和技术失败时，不返回未获授权的实体、价格或来源。

| 内部 status | 测试输入 | 可发布的语义 |
| --- | --- | --- |
| `priced` | 同店同规格有效、价格为 20.00 或 0.00 | `price_fen=2000` 或 `0`，`currency=CNY`。来源与所引规格对应。 |
| `price_unknown` | 同规格有效、价格 `null` | `price_fen=null`，明确该规格未记录价格。 |
| `unavailable` | 菜或餐厅停用、该规格停用/删除、菜已删除、暂缓核对 | 细分 `restaurant_inactive / food_inactive / variant_unavailable / food_missing / review_hold`。分别保留下架、菜单查无、正在核对等原有语义，金额为空。 |
| `reference_mismatch` | 已获授权的旧卡所属餐厅和现目录关系不符，或模型另指定实体 | 不返回另一家店的信息。校验阶段已发现冲突时跳过菜单读取。只有读当前目录时才能发现的迁店记为“已查、关系不符”。 |
| `invalid_reference` | 不可见源、来源不是已完成助手消息、实体拼接或缺少精确询价所需对象 | 按受理边界区分无权和格式，禁止泄露其他会话的存在；合同内不猜规格。 |
| `execution_error` | SQLite 读取出错、超时或取消 | 通过原失败通道收尾，不发布“未记录”或“没有这道菜”。轮次的最终状态按持久化记录确定。 |

`reason` 是内部可枚举字段。保留现有对外 `kind`、错误码和空卡片行为，例如 A 对已删除菜可回 `no_results`，对已下架或未知价格可用 `answer` 解释。单元测试检查字段和整数分，路由测试检查用户实际拿到的店名、规格、价格语义以及终态持久化。A 的部分正文增量属于预览，失败路径独立断言没有成功 `result`。

**重复调用。** 工具只读。同一轮同一次调用若被重复交付，按 `(request_id, tool_call_id)` 识别并复用第一次观察，同 ID 异引用拒绝。新动作可以重新读取价格，带新的观察时间。一旦轮次已持久化，旧 `client_message_id` 的重放只返回原结果，即使再改价也不能重查。已失败轮次的主动重试使用新编号和原引用，查现价时允许观察到新价格。查询后提交失败不能把一次成功读取记为成功发布。

### 四个可观察的边界

| 事件 | 记录什么 | 验收如何区分问题 |
| --- | --- | --- |
| `model_decision` | `request_id`、本轮决策序号、模型实际发出的工具名及规范化参数摘要；另记 A 最终执行的动作及 `origin=model/go_fallback` | 可见模型选择了什么。遇 Go 代调时保留分歧；模型私有推理无需采集。 |
| `tool_validation` | 同一调用 ID、受理引用的匿名关联键、归属和实体校验结果、拒绝原因 | 模型传错 ID 与 Go 拒绝正确参数可单独复核。HTTP 受理前就拒绝的请求只有受理记录。 |
| `tool_execution` | 同一调用 ID、菜单 SQL 是否执行、内部状态、经核实的实体与分价、来源、读取时间、耗时或技术错误 | 权限查库和菜单读取分别记录，可区分「没查」「查过但未知」「读库失败」。 |
| `result_publication` | `request_id`、所用调用/观察 ID、助手消息 ID、提交结果、已存终态及 SSE 结果事件或断连 | 查价成功而提交失败，只有失败终态。断线后能按同编号查到成功也不代表客户端收到过该帧。 |

诊断只留必要字段。每轮允许多个动作和多次读取，最终发布引用实际采用的观察。回放沿原 `request_id` 查询，不制造第二个模型决策。现有 A 的供应商请求和 SQLite 终态记录不足以补出历史的四段事件。

## 5. 重放与进入 Stage 1 的门槛

在独立 Git 导出、`hkustgz-mealmate-server` 目录内运行。Go 依赖使用已有缓存，回环测试需要本机临时端口。线上密钥不参与。

```sh
# 5d05450 的全部包
env -u DEEPSEEK_API_KEY GOPROXY=off go test -mod=readonly -count=1 ./...

# 371e979 的同名受控对照，固定为本次运行的 18 个顶层测试
cases='TestCasualMealStart|TestLegacyIntegrationRepairs|TestNextBatchChat|TestChangeFoodWithinMealAndStartDinner|TestRestaurantMenuFacts|TestRestaurantAdviceUsesMenuEvidence|TestReferencedHistoricalPriceAfterSwitch|TestHistoryKeepsFailedCardReference|TestDialoguePublicFactsAndUnsupportedClaims|TestDinnerPreferenceAcrossThreeTurns|TestDialogueRestartRollbackAndIsolation|TestFixedReplyRoundTrip|TestFailedResultWrite|TestDisconnectDuringExecution|TestTurnUncertainCommitReadback|TestSpokenMenuConstraints|TestFoodDetailRoute|TestFoodSearchRoute'
env -u DEEPSEEK_API_KEY GOPROXY=off go test -mod=readonly -count=1 -run "^($cases)$" ./internal/platform/httpserver ./internal/agent
```

**建议批准后只实施卡片现价读取。**

1. 先复用 `followupMenu` 真正发出两家店的卡，保留第一轮助手消息。加入 `14 → 20`、零价、未知价、迁店、被删规格仍有其他有效规格、店/菜停用、暂缓和读库错误用例。把旧 A 观察与期望纠错结果分别记录。
2. 保持 `lookup_fact` 的模型接口和 A 分流，在原查现价处调用只读 Executor。其余路线继续原实现。迁店场景的行为修正随本设计交负责人确认。
3. 以真实 HTTP Handler 验收一条成功、一条校验拒绝、一条查询失败、一条提交失败。断言 SSE 终态、请求定位、助手历史、同编号重放一致。改价后重放不得再调用模型或查询现价。交叉账号或会话都不得得到价格。
4. 四段记录能定位失效环节，原测试通过，再用独立测试账号在 A 与实验路径各跑一次“点旧卡问现价”。指定店推荐、宽泛点餐及同句双时态保留作后续对照。只有这个能力达到上述门槛后，再决定是否拆下一项工具。

**Phase 0 结论。** 已具备进入 Stage 1 单工具实施评审的基线。指定店推荐、自由表达覆盖率以及历史价口语分流仍有缺口。当前交付是行为记录与测试设计，阶段切换由负责人批准。
