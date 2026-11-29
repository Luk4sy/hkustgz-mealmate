# Stage 1 · A 的卡片现价执行器

源码基线为 `refactor/mealmate-agent-v2-audit@5d05450deb8e451efb81233d3863204f783bc553`。本次抽取一个只读操作 `get_current_price_by_card_ref`。点禾香档的卡后，即使该菜后来迁入北面馆，现价查询也只能核对禾香档原规格。[A 行为基准](a-baseline.md) · [架构审计](architecture-v2-audit.md)

Stage 1 的 H1–H3 与 M1 整改边界见[整改报告](stage-1-remediation-report.md)。下文保留首次拆分的验证记录。

## 1. 从点击到发布

```mermaid
flowchart TD
  H[已认证 HTTP 消息及 card_ref] --> A[按用户和会话受理、绑定来源卡]
  A -->|新轮次| D[A Dialogue 和原模型工具]
  A -->|同编号重放| P[返回原持久化轮次]
  D -->|lookup_fact，或原有 Go 兜底| E[轮次内 cardPriceExecutor]
  E -->|新观察| V[验证受理记录与原助手快照]
  V --> Q[同一 SQLite 读事务核对店、菜、规格和现价]
  E -->|相同调用重投| O[原观察]
  Q --> O
  O --> R[从结构化回执渲染 A 的答案]
  R --> W[原 worker 保存助手结果及相关状态]
  W -->|持久化成功| S[从库读回正文、result、done]
  W -->|确认失败| F[按已存失败发送 error、done]
```

基线中的 `referencedFact` 将卡片转交给 `currentCardReply` 时仅保留菜品和规格；`menu.ReadDetail` 再按菜品 ID 读现目录。迁店后这条链路会把新店的名称、来源和价格发布为原卡答案。在临时库里用原 Handler 复现了北面馆的 45.67 元。另一个实际复现的缺口是读取 20 元后注入终态写入失败，旧 SSE 中已出现 20 元正文。现在这类答案携带 `awaitCommit`，HTTP 处理器在读到已提交结果后发正文。查询到提交之间允许菜单继续变化，回答的时间口径是该次观察。

## 2. 执行契约

- **输入。** 执行器只从受理轮次接收账号、会话、请求 ID、已绑定的卡片和可取消的上下文。SDK 工具参数只描述动作。模型传入的名字不能替换查询实体。精确价格要求源助手消息、原餐厅、菜品、规格四个 ID。历史价格由原助手快照提供，当前价格另读菜单。
- **授权。** 读事务先核对本轮持久化的引用，再读同账号、同会话中已完成的源助手消息，核对推荐卡、备选卡或餐厅预览中的关联。通过餐厅卡进入完整菜单是已有的公开入口；这类请求以已展示的餐厅及受理时绑定的明细为依据，并在读价时重新核对归属。诊断用 `via_restaurant_menu` 区分该来源。[共享引用契约](../specs/开发-spec.md) · [HTTP 受理校验](../../hkustgz-mealmate-server/internal/conversation/card_reference.go)
- **读取。** 在一个短读事务内先查菜的当前归属。遇迁店立即结束，查价 SQL 不会选择新店的规格 JSON。只有原店、原菜、原规格才能产生分价。人民币金额从存储的 JSON 十进制数精确转换为可空 `int64` 分；重复规格 ID 不提供价格。事务退出后才渲染及发布。
- **重复调用。** tRPC-Agent-Go v1.11.2 的原生工具回调通过 `tool.ToolCallIDFromContext` 取得供应商工具 ID。每个新受理轮次持有一个执行器，同 ID、同引用、同规范化参数复用首次观察（并发重投也只有一次读取），同 ID 改参数或实体得到 `call_id_conflict`。不同调用 ID 重新读取。Go 兜底以及未提供 ID 的回调各有独立观察编号。进程内调用复用与 SQLite 层的已完成轮次重放具有不同的生命周期；失败轮次由用户以新客户端编号重试。

| 内部状态 | 对外语义与金额 |
| --- | --- |
| `priced` | 以原店和规格回答，20.00 元为 2000 分，0.00 元为 0 分 |
| `price_unknown` | 原规格仍有效，说明价格未记录；金额为空 |
| `unavailable` | 餐厅或菜品停用、原规格已停用或删除、菜品删除、暂缓核对分别由 `restaurant_inactive`、`food_inactive`、`variant_unavailable`、`food_missing`、`review_hold` 表示；不另选替代规格 |
| `reference_mismatch` | 原卡与当前店菜关系不符，只说明无法确认原餐厅所选规格的现价 |
| `invalid_reference` | 引用无法核实，提示重新选择；受理时已发现的越权或实体错误仍返回原 HTTP 错误 |
| `execution_error` | 取消、超时、数据库故障或无效金额走 worker 原失败路径，金额为空 |

## 3. 诊断与修改位置

每次执行有 `request_id` 和 `observation_id`。`model_decision` 记序号、工具、动作、来源、参数形状；`tool_validation` 记引用、归属、实体关系与拒绝原因；`tool_execution` 记授权查询与菜单 SQL 尝试、缓存复用、时间、状态和可披露的来源与分价。`result_publication` 记实际采用的观察、助手消息、提交结果及持久化状态，分别记 result/error 和 done 的尝试与写入。成功写入并刷新 SSE 只能证明服务端操作成功。提前断流时，后台结束后仍有一条发布记录。技术错误日志使用内部原因码。四个新事件不包含用户原话、原始模型参数、密钥或推理文本。

| 文件 | 本轮职责 |
| --- | --- |
| [card_price_executor.go](../../hkustgz-mealmate-server/internal/agent/card_price_executor.go) · [card_price_read.go](../../hkustgz-mealmate-server/internal/agent/card_price_read.go) | 请求内调度、调用 ID 复用、结构化回执、价格渲染；受理引用与菜单关系核验、精确金额 |
| [dialog.go](../../hkustgz-mealmate-server/internal/agent/dialog.go) · [dialog_facts.go](../../hkustgz-mealmate-server/internal/agent/dialog_facts.go) · [dialog_reply.go](../../hkustgz-mealmate-server/internal/agent/dialog_reply.go) | 在 A 原查价分支接入执行器，传递 SDK 工具调用 ID；组合回答保留观察及提交后发布标记 |
| [runner.go](../../hkustgz-mealmate-server/internal/agent/runner.go) · [recommend.go](../../hkustgz-mealmate-server/internal/agent/recommend.go) | 轮次内传递观察回调，在答案上携带内部观察 ID |
| [detail.go](../../hkustgz-mealmate-server/internal/menu/detail.go) | 为餐厅卡进入完整菜单后查询各规格价格提供按原店和菜品读取的 SQL |
| [turn_executor.go](../../hkustgz-mealmate-server/internal/platform/httpserver/turn_executor.go) · [messages.go](../../hkustgz-mealmate-server/internal/platform/httpserver/messages.go) | 将一次观察和实际数据库提交、HTTP 写入及断流结果关联 |
| [card_price_read_test.go](../../hkustgz-mealmate-server/internal/agent/card_price_read_test.go) · [card_price_executor_test.go](../../hkustgz-mealmate-server/internal/agent/card_price_executor_test.go) | 精确分价、有效性、所有权、来源、故障、取消、超时、重复投递及回执映射 |
| [stage1_card_price_test.go](../../hkustgz-mealmate-server/internal/platform/httpserver/stage1_card_price_test.go) · [turn_executor_test.go](../../hkustgz-mealmate-server/internal/platform/httpserver/turn_executor_test.go) | 正式 Handler、可控 SDK 模型、临时 SQLite；断流与发布先后顺序 |


## 4. 验证记录

使用 A 的正式 HTTP Handler、tRPC-Agent-Go 原生工具回调、可控模型和临时 SQLite。源卡由实际聊天请求产生。HTTP 测试比较终态 SSE、请求定位、助手历史及同编号重放；模型回调次数与工具诊断用于识别重复执行。

| 层级 | 用例及证据 |
| --- | --- |
| 菜单读事务 | 34 个场景覆盖整数分、0、NULL、缺价、不可表示金额、禁用或删除、重复规格、迁店、资料来源、账号/会话/快照校验、餐厅菜单入口、取消、等连接时超时。迁店后将目的店价格置为无法解析的值，仍只得到 `reference_mismatch`。 |
| 执行器 | 8 个并发调用复用一个 SDK ID，底层读取计数为 1；改引用或参数被拒绝，新调用读取下一笔金额并产生新的读取时间。另测未知价、五种不可用原因及引用错误的渲染。 |
| 正式 HTTP | 模型调用 `lookup_fact` 时取得脚本实际传入的 SDK ID；Go 兜底单独标记。14 元旧卡改价后读到 20 元；已完成轮次重放仍为 20 元；失败后用新编号读到 30 元。跨会话拒绝、重复编号、读取失败和写入失败均核对持久化结果，注入终态写入失败时 SSE 无价格正文。 |
| 可选规格和迁店 | 推荐卡单规格精确询价缺少规格时给出澄清；整店菜单中的菜品允许只用菜品 ID 查看该店规格价格。旧菜单导航回归最初发现错误澄清，已据原断言修复。受理北面馆菜单引用后把菜转到禾香档并改价 47.89 元，用户没有收到目的店、来源或价格。完整推荐卡和明确询问“这个规格现在多少钱”也覆盖了迁店。 |
| 发布和断流 | 注入接受帧刷新失败，worker 随后完成，仍记录持久化终态、未尝试发送结果、实际采用的观察。完整回归还包含 A 的自由点餐、预算、换批、改口、三轮继承、整店菜单、历史价、断线和不确定提交读回。 |

### 工作树实跑

| 命令 | 结果 |
| --- | --- |
| 定向运行 `TestReadCardPrice*`、`TestPriceExecutorObservations`、`TestPriceReceiptRendering`、`TestStage1CardPriceHTTP`、断流发布与原餐厅菜单回归 | 两包通过。正式 Handler 覆盖九组，整店菜单组另有原店正常与受理后迁店两个对照 |
| `go test -mod=readonly -count=1 ./...` | 全部通过，含最终历史与失效结果断言 |
| `go test -mod=readonly -race -count=1 ./...` | 全部通过，HTTP 包 203.869 秒 |
| `go vet ./...`、`gofmt -l .` | 通过，格式检查无输出 |
| `go build -mod=readonly -o <临时目录>/mealmate-server ./cmd/server` | 成功生成服务端二进制 |
| `python3 -B scripts/ci/check_docs.py` 及单独检查本地三份架构文档 | 38 份已跟踪文档和 3 份未跟踪文档；文件链接及 JSON 代码块已检查 |
| `git diff --check`、`git diff --cached --check`、新增文件空白检查 | 通过；暂存区为空 |

## 5. 验收边界

本阶段抽取的是卡片现价执行入口。在 A 里，模型和原有 Go 兜底仍然都可能发起查价，其他菜单事实及意图分流延续 [Phase 0 基准](a-baseline.md)。已知的指定餐厅推荐、宽泛表达及“旧卡上标的是多少钱”分流问题仍可独立复现或复核。此次证据使用本地测试模型；真实 DeepSeek 的表达覆盖率、React 页面及实际设备未在本轮重测。

建议由独立审查者先复跑迁店、缺规格、失败提交和重复调用四条路径。通过后可批准进入 Stage 2，按审计计划设计只读工具注册表，以历史快照价和当前价作为第一组对照，沿用相同的引用归属和诊断边界。
