# MealMate Agent V2 · 目标架构

**Phase 0.1 评审稿。** 下文规定 V2 的目标行为。Phase 1 只开放点击历史菜品卡查现价，菜单推荐等能力按迁移计划后续接入。 在同一个 Go 服务内，以 DeepSeek 和 tRPC-Agent-Go v1.11.2 运行一个工具循环。用户可以说“我饿了”直接让助手代选，也可以先问“学校哪家有牛肉面”。模型决定是否查菜单、查哪类事实、继续查还是追问。后端对每一次具体读取、写入及最终公开内容负责。[现状与版本](current-architecture.md) · [决策记录](architecture-decisions.md)

```mermaid
flowchart TD
  H["现有 HTTP Handler · 认证、幂等受理"] --> W["Worker · 独立 deadline"]
  W --> C["Context & Memory · 本轮可见数据"]
  C --> R["Agent Runtime · 一个 SDK Run"]
  R --> M["DeepSeek · 理解与动作选择"]
  M -->|原生工具调用| T["Tool Registry · 声明与处理器查找"]
  T -->|查价| E["Executor · 归属与原规格现价"]
  E --> D["Go 领域服务"]
  D --> DB[("SQLite")]
  E -->|观察或纠正| R
  T -->|finish| F["Finalizer · 核验、渲染、提交"]
  F --> DB
  F -->|纠正或已提交凭据| R
  R -->|Run 结束| W
  W -->|按原 request_id 读终态| DB
  W -->|持久终态| P["现有 HTTP/SSE 发布器"]
```

## 模块与调用边界

| 职责 | 必要性 | 输入、输出及依赖 |
| --- | --- | --- |
| Agent Runtime | 一次用户请求可能涉及多次工具读取、一次纠正和一次最终答复，调用记录和限额须属于同一轮 | 输入已受理的 turn 和上下文视图，装配 LLMAgent、已注册 tools 和 provider。SDK 处理 assistant tool call → tool result → 下一次模型调用。输出已提交的终态引用或技术失败。仅依赖模型、工具集合、轮次上下文、终态处理能力。 |
| Tool Registry | 同一名称必须始终指向同一声明与处理器 | 登记名称、说明、输入 Schema 和处理器，生成当轮可见声明，按名查找。启动时检查重名和空处理器。执行时的访问控制由 Executor 或 Finalizer 负责。 |
| Tool Executor | Schema 合法的调用仍可能越权、跨店或引用已停用的规格 | 接受已认证的 turn scope、参数及 SDK call ID，验证权限和实体，查询领域服务，返回结构化观察或错误。执行器没有模型客户端、Runner 或 SSE writer。 |
| Finalizer | 观察到的数值到提交时可能已经改变 | 接受模型选择的答复类型及本轮观察引用，用同一短事务复核原卡和事实，渲染公开 DTO 并提交。输出纠正回执、持久终态引用或技术错误。 |
| Context & Memory | 模型既需要看到用户原话，也需要知道已确认的预算及“第二个”所指的实体 | 构造只读的近期对话、当餐条件、长期普通偏好、按展示顺序的卡片及显式引用。提供可追溯的历史查询。写入经授权、版本核对及终态事务。 |
| Go Infrastructure | 每次选择要能解释给用户，断线后也要有同一份历史可读 | 认证、SQLite、事务、worker、超时、请求定位、日志与 SSE 复用现有模块。终态处理使用短事务核验事实和渲染公开 DTO。HTTP 不需要知道用的是哪种模型。 |

建议的内部调用形状如下。名称用于讨论契约，最终可直接采用已有函数类型。只有出现不同调用者或需要注入故障时才抽取 Go interface。

```text
Context.Load(authenticatedTurn)                  → ContextView
Registry.Tools(allowedCapabilities)             → []SDKTool
Executor.Execute(ctx, turnScope, args, callID)  → Observation | technicalError
Runtime.Run(turnCtx, contextView, tools, finish) → committedRequestID | error
Finish(ctx, scopedDraft)                        → committed | correction | error
```

`turnScope` 中的 owner、conversation、request、源用户消息、已验证点击来自受理层。模型只能提交业务字段或当前可见引用。价格回执绑定源助手消息、餐厅、菜、适用规格、时间口径、读取时刻、来源和 observation ID。客户端编号属于受理层，SDK call ID 只在本轮内标识一次投递。两个编号用途不同。

## Agent Runtime Execution Contract

每个新受理的轮次由 worker 创建一个 LLMAgent Runner，调用一次 SDK Run。客户端重连和同号重放读取原轮次。一个 Run 可以包含多次 DeepSeek 请求；SDK 将工具回执按原生 call ID 放入下一次模型请求，由模型决定下一步。工具、回调、纠错和宿主都没有另建 Runner 的入口。

| 执行点 | V2 契约及可观察结果 |
| --- | --- |
| 模型与轮次预算 | 进入 provider 之前预留逻辑额度，上限 6；同一次逻辑调用的底层 HTTP 尝试单独计数。SDK 设置 MaxLLMCalls=6。30 秒 deadline 属于整个后台轮次，模型、工具、事务共享。 |
| 串行与工具额度 | 关闭 Parallel Tools，一条有效模型消息恰有一个有 ID 的原生工具调用。SDK MaxToolIterations=4 限制带工具响应的迭代；宿主另在工具回调前逐次预留额度，上限 4，含 finish、参数被拒和重复投递。非法多调用帧不得产生任何业务执行。模型应在剩余额度内预留一次 finish；额度耗尽且未提交即走失败协议。 |
| 参数与去重 | 关闭 SDK 的工具参数 JSON repair。缺 ID／无法配对的调用不执行、不伪造 ID。可配对的非法参数返回 not_executed，禁止隐式补参数。整轮以 (request_id, SDK call_id) 缓存工具名、规范化参数、可信作用域指纹与原回执。相同投递复用同一 observation_id，零次额外业务读取；同 ID 变参或换工具返回冲突，原观察保持原样。新 ID 可重新读；不同请求独立计数与授权。 |
| 纠正与终止 | 能纠正的工具或最终核验问题回到当前 Run。重新选餐最多 1 次，计入既有模型和工具预算；Phase 1 查价没有选餐动作。成功 finish 取得持久化证明后，AfterTool 返回 SkipSummarization，SDK 结束 invocation；worker 读回同一终态。缺少该证明时禁止成功结束。 |
| 故障与取消 | 供应商错误、不可配对的响应、DB 读取／写入故障保留技术错误来源；可纠正的参数、缺证据、失效实体以业务回执交给模型。断线仅停订阅；服务关闭或轮次 deadline 取消后台操作。提交前取消回滚，提交后取消保留已完成结果。COMMIT 不确定按原 request_id 独立限时读回。 |
| 宿主兜底与诊断 | 仅允许权限拒绝、结构校验、按证据缺口限制安全措辞，以及预算／取消／提交异常的收尾。Phase 1 没有宿主代查价格的入口。每次决策记录 origin=model 或 host_guard、SDK call_id（宿主自发动作留 null）、被拒工具及原因、是否读库、关联观察和终态。模型触发后遭拒时同时保留原模型调用与宿主裁定。权限失败不泄露其他账号实体。 |

源码依据为 `371e979` 的 [LLMAgent、BeforeTool、AfterTool 与 Run](https://github.com/Luk4sy/hkustgz-mealmate/blob/371e979/hkustgz-mealmate-server/internal/agent/phase1b.go#L104)、[模型入口](https://github.com/Luk4sy/hkustgz-mealmate/blob/371e979/hkustgz-mealmate-server/internal/agent/provider.go)、[轮次计数](https://github.com/Luk4sy/hkustgz-mealmate/blob/371e979/hkustgz-mealmate-server/internal/agent/turn_budget.go)、[提交后终止与纠正](https://github.com/Luk4sy/hkustgz-mealmate/blob/371e979/hkustgz-mealmate-server/internal/agent/phase1b_finalize.go)。tRPC-Agent-Go v1.11.2 的 functioncall processor 将串行工具的 SkipSummarization 传播为 EndInvocation。B 检查单个合法原生调用和非空 ID；跨工具的通用幂等缓存属于 V2 要实现和测试的契约。

## Phase 1 唯一业务工具

`get_current_price_by_card_ref` 只问**用户所点历史菜品卡上那个规格的当前价格**。模型在同一 Run 内还可调用基础设施工具 `finish` 提交答复。参数 Schema 如下。

```json
{"type":"object","properties":{},"additionalProperties":false}
```

1. **受理。** Handler 以认证账号与路径会话核对请求中的 card_ref、源助手消息及原展示卡。显式非法、越权引用使用现有 HTTP 错误，不启动模型；已受理但缺点击、餐厅卡或缺规格时，允许指引用户点开具体菜品规格，没有有效查价观察。
2. **使用。** 模型可以选择查价或澄清。合法查价输入只有 `{}`。owner_id、conversation_id、restaurant_id、food_id、variant_id 以及源消息和 card_ref 均从宿主取得。模型传入覆盖字段在执行前被拒。即使最新一批仅有一张卡，也不能替换用户点的卡。
3. **读取。** Executor 核对源卡归属和餐厅、菜品、规格的完整关系及有效性，读取该规格的当前分价、币种、读取时刻和依据。回执包含 status、reason 和本轮 observation_id（成功时绑定原卡及事实）；真实零价有效。迁店返回实体不符，原规格停用或删除返回原规格不可用，价格缺失返回证据不足。上述结果均无替代价格；未执行和技术失败均不能说“菜单没有结果”。
4. **答复与核验。** 模型根据回执组织结构化答复，选用本轮观察及适用措辞。finish 拒绝自报金额、未知或跨轮观察。Finalizer 在持有写权的短事务内复核原源卡和实体关系、规格与分价，在同一快照生成正文与卡片并持久化。若首次 14 元、核验时 20 元，结束当前事务并返回绑定原规格的新观察；模型可在原 Run 内再次 finish。第二次仍复核，预算不足按失败收尾。全程不持事务等待模型。
5. **后续拆分。** 搜索候选、列整店菜单、查询营业、按序号读历史标价、列全部规格和写入选择，各有不同的查询对象、证据或权限，应按实际用例逐项设计和验收。旧 `lookup_fact(kind=...)` 只用作行为参考。Phase 1 不向模型注册这些能力；序号、点名或全规格请求可以让用户点原卡，不能代理成一次更宽的查价。

执行回执在内部区分以下情况。成功命中携带可复核的原实体与观察。证据不足说明哪一项缺失，例如 price_unknown；原规格失效或原店不匹配带具体原因。未执行须注明参数被拒或缺有效引用，不能当作零条结果。只有完成了对应范围的实际查询才允许报告真实空集。SQLite 或 provider 技术错误记录失败阶段，沿轮次错误协议收尾。失败和拒绝都不签发可报价的观察。上述内部状态不扩展公开 HTTP/SSE。

## 上下文、引用和授权

- **普通聊天历史**取本人本会话的有限近轮作为语言上下文。完整用户原文、助手结果及展示顺序由现有表保留。超出窗口的明确历史查找按归属回读已完成消息，返回匹配卡及其来源。明确点名但无法唯一匹配时，请用户指明或点原卡。序号属于对应展示批次。
- **结构化当餐**保存日期、餐次、预算、餐厅范围、普通偏好、目标数、展示集合与版本。模型提交意图和少量差量。后端加载 base，普通新增条件可带来源，省略表示沿用；新餐显式开启，空参重查继承本轮已绑定条件。同一轮重复提交 new_meal 也不能清除当前消息已经确认的预算；另开一餐须绑定独立有效的操作来源并检查原状态版本。换批按 food_id 去重。普通询价从只读工具进入，无权更新当餐。目标日期使用上海本地日历和菜单营业安排，未来实际库存未知。
- **长期个人偏好**从已授权的用户资料读取。普通“这餐少油”只影响当前餐，保存长期偏好须有独立、明确的本人授权。对放宽约束、跨会话导入、长期写入等有影响的更改，先向用户展示规范化后的变更，再校验绑定原轮次、版本及所有者的确认；重复确认幂等。引用原文可证明来源，不能单独证明模型解释正确。菜单缺少逐菜过敏原依据，系统仅说明能力边界。既有资料保留，过敏推理与保障在范围外。
- **短期观察**只在该轮有效。模型拿到的候选/事实凭据绑定请求、实体、查询范围及条件版本。再次查询替换当前候选时，旧凭据过期。普通历史文字或历史观察里的数值均不能充当现价依据。初期沿用 SQLite 的 `message/conversation_turn`、`meal_search/pending_meal`、`turn_card_reference` 与 `user_profile`；新增可持久字段若有需要，另交兼容性评审。

## 发布协议

受理、进度、正文和终态沿用 React 可读的事件。公开动态事实仅由 Finalizer 根据核验快照渲染。模型可选择有证据的内容、组织顺序和措辞；原始 token、私有推理、工具回执及模型手写的价格不直接发布。

| 持久状态／触发 | HTTP/SSE 可见行为 | 重连、定位、历史 |
| --- | --- | --- |
| 受理前／校验失败 | 沿用现有 HTTP 错误，未受理不发 accepted。 | 无新增轮次。 |
| 已受理、仍 pending | 发 accepted 和已实际发生的 progress。即使已知位置或金额也不发 text_delta、卡片、result 或成功 done。 | 同号返回当前状态；断开连接不启动第二次执行。 |
| 确认 completed | 从存储读取完整成功 DTO，以一个或多个 text_delta 发送**全部**正文，随后 result、done(completed)。增量拼接等于 result.text。 | 历史和请求定位返回同一结果。SSE 写失败只影响这次订阅。 |
| 确认 failed | 只发终态 error、done(failed)，无成功正文、卡片或 result。 | 返回已保存的失败。同编号重放不再运行模型或工具。 |
| COMMIT 回执不确定或终态暂不可读 | 按原 request_id 在独立限时上下文读回。已提交则按对应行发布；确认仍 pending 才可条件写失败。读回失败时结束订阅，禁止伪造终态或重新执行业务写入。 | 保留原编号供定位。显式“再试一次”才以新 client_message_id 携带原文及原 card_ref 创建新轮次。 |

发布诊断串联 request_id、SDK invocation、call_id、observation_id、源卡、持久化结果和 SSE 写出状态，区分“已提交”和“客户端已连上并读取”。日志不含凭据、私有推理或完整个人资料。可对照 [HTTP Handler 的现行预览行为](https://github.com/Luk4sy/hkustgz-mealmate/blob/371e979/hkustgz-mealmate-server/internal/platform/httpserver/messages.go#L92)、[后台受理与终态读回](https://github.com/Luk4sy/hkustgz-mealmate/blob/371e979/hkustgz-mealmate-server/internal/platform/httpserver/turn_executor.go#L98)和[SQLite 终态事务](https://github.com/Luk4sy/hkustgz-mealmate/blob/371e979/hkustgz-mealmate-server/internal/conversation/finish.go#L57)。实施门槛见[迁移与验收](migration-plan.md)。
