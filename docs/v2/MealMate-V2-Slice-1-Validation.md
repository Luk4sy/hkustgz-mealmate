# MealMate V2 · Slice 1 Calculator Runtime 验证记录

2026-11-29 · 分支 `feat/mealmate-v2-backend-rebuild` · 基线 `371e97902456` · 开发验收包，供独立复核。对应[实施计划](MealMate-V2-Implementation-Plan.md)和[技术设计](MealMate-V2-Technical-Design.md)。

## 如何复跑

在 `hkustgz-mealmate-server` 目录执行。每组均可独立启动。测试创建临时 SQLite 和本地回环服务，使用真实 v1.11.2 Runner、受控模型或本地 HTTP 模型端点，无需线上密钥。

```sh
go test -race -count=1 -v ./internal/v2/httpapi -run '^TestRuntimeE1'
go test -race -count=1 -v ./internal/v2/httpapi -run '^TestRuntimeE2'
go test -race -count=1 -v ./internal/v2/httpapi -run '^TestRuntimeE3'
go test -race -count=1 -v ./internal/v2/httpapi -run '^TestRuntimeE4'
go test -race -count=1 -v ./internal/v2/httpapi -run '^TestRuntimeE5'
go test -race -count=1 -v ./internal/v2/httpapi -run '^TestRuntimeE6'
go test -race -count=1 ./cmd/mealmate-v2
```

手动调试可在同一目录执行下列命令。前提是本机 9000 端口已有支持原生工具调用的兼容端点，并已在环境设置至少 16 字符的 `MEALMATE_DEV_TOKEN`。将数据库参数指向专用新路径。上面的自动化实验自行启动模型端点。

```sh
go run ./cmd/mealmate-v2 -dev-calculator -listen 127.0.0.1:8092 -provider http://127.0.0.1:9000/v1 -db ./slice1-local.db
```

通过带开发 Bearer 的 `POST /api/v2/conversations` 创建会话，向 `POST /api/v2/conversations/{id}/runs` 发送 `client_message_id` 和 `text`，随后用同一凭据订阅响应内的 `events_url`。独立开发进程退出后，结果可用同一数据库恢复。

## SDK 接入和可观察结果

| 实验 | 取证位置 | 实际结果 |
| --- | --- | --- |
| E1 · 工具回执与终止 | 观察第二、三次模型请求的 `role=tool`、`ToolID`、版本、随机 `obs_id`，再查调用账本和历史 | `5+7=12` 的实算结果作为乘法输入，得到 36。三次模型请求、三个调用、一个 invocation。最后一次是 `finish`。另一次对照中，SSE、定位与历史返回同一消息 ID 和 Go 渲染的正文 `12`。 |
| E2 · 运行中追加 | 阻塞正在执行的 Calculator，发送相同正文的两个客户编号，再重放第一个 | 追加序号依次为 2、3、2。工具放行前数据库为 `accepted_rev=3, applied_rev=1`。下一次实际模型请求的顺序为工具回执 `c1`、用户输入 2、用户输入 3。 |
| E3 · 追加与 finish 竞争 | 阻塞已经看到版本 1 的模型请求，先通过 HTTP 受理版本 2，再释放旧响应 | 旧提议收到 `input_changed`。版本 2 复用旧观察收到 `invalid_observation`。同一 invocation 重新计算后仅发布 42。提交之后追加收到 `409 run_closed`。关闭并重开数据库后，原追加编号仍返回 `seq=2, state=applied`。 |
| E4 · 工具与模型预算 | 在收到真正的 SDK Tool Call 之前计整份响应，观察业务执行次数和终态 | 两个 calculator 或混入 finish 均整批拒绝，计 2、执行 0。未知工具计 1、执行 0。格式合法但类型错误的已知工具返回配对纠正回执。上限 2 时，第 3 个提议（finish）被记录为超限尝试，未执行。相同 ID 与等价参数复用观察，变更绑定则失败。普通模型文本以 `missing_finish` 结束。 |
| E5 · 生命周期与提交 | 断开真实 SSE、取消运行中的模型或工具、截止时间、关服、在 SQLite 事务内阻塞并取消、施加写入和延迟外键故障 | 单独断线后 Run 仍在运行。取消传播至执行上下文。终态事务回滚时无正式结果或助手正文，未送达输入有持久状态与对应 SSE 事件。成功提交后的取消读回原成功。 |
| E6 · Provider 与日志 | 本地 OpenAI 兼容端点通过原生 Chat Completions 序列化，独立子进程检查日志探针，检查实际 HTTP 请求数和持久计数 | 429 默认 1 次逻辑调用、1 次 HTTP。开放 1 次重试为 1 次逻辑调用、2 次 HTTP。成功路径有 2 次逻辑调用、2 次 HTTP，第二次 HTTP 从工具回执读取实际观察 ID 并提交 42。500ms deadline 传播至对端 HTTP 请求。测试密钥、提示及注入的原始错误均未出现在隔离日志探针输出中。 |

### 追加竞争的原始调用链

下表来自 `TestRuntimeE3` 中对同一 Run 的 `v2_call` 查询。测试同时断言这五笔使用同一非空 SDK invocation ID。

| 模型请求 | 实际消费 input_rev | SDK Call ID | 结果 |
| --- | --- | --- | --- |
| 1 | 1 | `calc1` | 产生版本 1 的计算观察 |
| 2 | 1 | `old-finish` | 新输入已受理，拒绝提交 |
| 3 | 2 | `stale-observation` | 新请求引用旧观察，拒绝提交 |
| 4 | 2 | `calc2` | 产生版本 2 的新观察 |
| 5 | 2 | `new-finish` | 从该观察提交 42，进入 completed |

每个服务端输入信封含序号、随机凭据和正文。`SteerableRunner.EnqueueUserMessage` 只负责入队。包装 `model.Model.GenerateContent` 后，在实际请求中核对用户角色、顺序和 SQLite 凭据，把消费版本和 invocation 记入 `v2_model`。这里的“消费”指输入已进入提供给模型适配器的实际请求。传输是否到达、供应端有没有成功生成回答分别由 HTTP 计数和模型结果反映。工具提议继承产生它的请求版本，重放同一 Call ID 只可复用同版本同参数的观察。

一次开发 Run 创建一个 `runner.NewRunner`，调用一次 `Run` 并设置 `agent.WithRequestID`。关闭模型流式响应与并行工具，把完整响应放在 SDK 派发之前计数和预检。绑定由 `tool.ToolCallIDFromContext` 复核。每轮默认最多 8 次逻辑模型调用、8 个可执行额度内的工具提议，总时限 45 秒。应用层账本记录所有实际提议，包括导致超限的最后一个。SDK 的 MaxLLMCalls/MaxToolIterations 同设为 8，作为第二道上限。技术错误终止，证据或版本错误通过工具回执交给原循环纠正。Calculator 的 `finish` 在一个 SQLite 事务写入计算值、消息 ID、正文、result 和 done。仅在事务提交成功后，AfterTool 回调返回 `SkipSummarization`。HTTP 从已提交事件表读取结果。

## RED 到 GREEN

先建立六组正式 Handler 测试。初次 RED 为 V2 包和入口尚不存在。以下行为另有可重复的断言，避免把编译失败当成竞态证据。

| 后续 RED 现象 | GREEN 依据 |
| --- | --- |
| 终态事务占用唯一连接时，取消请求先等数据库，运行中的工具收不到取消信号 | `TestRuntimeE5CancelInsideTransaction` 在放开事务屏障前观察到 worker 上下文结束，并核对失败侧没有结果 |
| 已受理但未消费的输入缺少公开结局，重启后历史排序受随机 ID 影响 | `TestRuntimeE5UndeliveredInput`、`TestRuntimeE3Reopen`、`TestRuntimeE5HistoryOrder` 核对事件、重放和顺序 |
| 参数键换序的等价调用被拒绝，异常 delta 中的提议没有计数 | `TestRuntimeE4CanonicalReplay` 与 `TestRuntimeE4InvalidDelta` 分别约束重复执行和错误提议计数 |
| 模型回执缺少 input_rev，成功事件缺少与历史一致的消息标识及正文 | E1、E3 读取真实 SDK 回执。单独的发布测试逐字段比较 SSE、定位和历史 |
| HTTP 物理重试未进持久计数，同一开发库可被另一个服务接管恢复 | E6 对照本地 HTTP 命中数，`TestDevelopmentExclusiveRecovery` 在首实例运行时启动第二个服务并核对首实例仍可用 |

四项涉及取消、未送达通知、历史顺序、等价参数的修复已由只读检查再次核对源码和断言。上述测试命令由开发侧实际运行，负责人验收待定。

## 文件清单

下列实现与测试路径相对 `hkustgz-mealmate-server`。可以从[Runner 装配](../../hkustgz-mealmate-server/internal/v2/runtime/runtime.go)、[模型响应预检](../../hkustgz-mealmate-server/internal/v2/runtime/provider.go)、[终态事务](../../hkustgz-mealmate-server/internal/v2/runs/ledger.go)和[追加竞争复现](../../hkustgz-mealmate-server/internal/v2/httpapi/runtime_test.go)开始复核。

| 文件 | 作用 |
| --- | --- |
| `cmd/mealmate-v2/main.go` | 仅限本机、显式启用的开发入口，检查开发凭据、专用数据库和单实例锁 |
| `internal/v2/runtime/runtime.go`、`provider.go`（同目录） | LLMAgent/Runner 装配、原生工具、终止回调、模型版本绑定、整批预检、HTTP 计数与日志屏蔽 |
| `internal/v2/runs/manager.go`、`ledger.go`、`store.go`（同目录） | 开始、追加、取消、重启恢复，调用与观察账本，终态事务，定位、历史与事件 |
| `internal/v2/httpapi/runs.go` | 受开发凭据保护的 HTTP/SSE 接口 |
| `internal/v2/httpapi/runtime_test.go`、`boundaries_test.go`、`protocol_test.go`、`races_test.go`、`publication_test.go`、`transport_test.go` | 正式 Handler、控制模型、真实 HTTP、SQLite 故障和并发屏障 |
| `cmd/mealmate-v2/main_test.go`、`development_test.go` | 开发模式隔离及数据库独占运行 |
| `go.mod` | 把原锁定的 openai-go、zap 声明为直接依赖。SDK 仍为 v1.11.2 |

文档为本报告、[技术设计](MealMate-V2-Technical-Design.md)和[实施计划](MealMate-V2-Implementation-Plan.md)。

## 整体验证

验证机为 macOS arm64，Go 1.27.1。Go 命令在后端模块执行，文档与 Git 检查在 V2 工作树根目录执行。

| 命令或检查 | 结果 |
| --- | --- |
| `go test -count=1 ./...` | 全模块通过，含原有后端 |
| `go test -race -count=1 ./...` | 最终工作树全模块通过。旧 HTTP 包 299.653 秒，V2 HTTP 包 5.729 秒，无 data race 报告 |
| `go test -race -count=3 -v ./cmd/mealmate-v2 ./internal/v2/...` | 19 个顶层测试连续三轮通过，共 57 次，未报告 data race |
| `go vet ./...`、`go build ./...`、`gofmt -l .` | vet、构建通过，格式清单为空 |
| `python3 -B scripts/ci/check_docs.py`、单独运行同一检查器的 `check_document` | 38 份已跟踪 Markdown 与 3 份 V2 文档分别检查，本次文档没有链接或代码围栏错误 |
| `git diff --check`、`git diff --cached --check`、逐个新增文件检查空白 | 通过，暂存区为空 |

一次额外的全仓竞态复跑显式设置 `-timeout 5m`，旧 `internal/platform/httpserver` 包触发测试总时限。上表全量结果使用仓库正常超时在同一最终代码上重新运行。V2 工作树有 1 个已跟踪文件改动和 18 个未跟踪文件（包含原有的两份 V2 设计文档），暂存区为空。本轮没有创建 Git 提交或推送。

## 验证边界和下一切片

本轮覆盖开发入口、临时数据库与本地模型端点。开发进程使用单个本地身份与独占 SQLite 文件，依赖 macOS/Linux 文件锁。Windows 和线上 DeepSeek 均未经本轮验证。延迟外键用例已触发真实 COMMIT 失败。SQLite 持久提交成功但驱动丢失确认的故障窗口，本轮检查了原 run_id 读回及防覆盖实现，尚未独立注入该类驱动故障。

切片二仍需负责人授权。其 RED 阶段由团队按 `food_id` 人工确定正餐、主食、饮品、小吃、配菜、调料、非餐品、未知八类映射。待核实和未知项保持未知，不能由模型提升为正餐。真实菜单、推荐事实核验和线上模型效果均由对应切片验收。

## 原开发交付后的复审整改

上文记录原开发阶段的工作树和实验证据。该批随后以 `a30e4a222969c4fd49f98d33d1a4155dd24c6059` 提交。第一批复审修复位于 `fix/mealmate-v2-slice1-post-review` 的 `b8599898cd1393c958c171dacc53de089e3b16be`。

- 终态写入失败后转入服务生命周期内的恢复任务。新增 `TestSettlementRecoveryAfterDatabaseOutage`、`TestSettlementRecoveryShutdownAndRestart` 和 `TestSettlementRecoveryRequiresDurableFinish`，验证超出两秒的终态写故障、追加拒绝、关闭并重开 SQLite，以及工具自报成功但数据库仍活动的情况。
- `delivery_state` 统一表达受理、本地分发、完整响应、未送达和不确定。新增 `TestInputDeliveryState`、`TestInputDeliveryHTTPFailure`、`TestInputDeliveryLegacyProjection`，覆盖 SSE、快照、历史、回放和旧数据。
- 默认工具集合为空，显式开发装配启用计算与算术终结工具。新增 `TestCalculatorDisabledByDefault` 和 `TestCalculatorEnabledInDevelopment`。
- E7 `TestRuntimeE7CommitAcknowledgementLost` 在真实 SQLite COMMIT 成功后模拟驱动丢失确认。独立连接先看到结果持久化，再观察应用按原编号读回。原报告中的该项证据缺口现已有独立可复跑用例。

本次 19 个原有顶层测试和 9 个新增顶层测试通过三轮竞态回归（84 次）。全量 Go、全量 race、vet、构建、gofmt、文档与差异检查均通过。逐文件清单、RED/GREEN、故障注入和完整检查结果见[整改证据包](MealMate-V2-Slice-1-Post-Review-Fix-Report.md)。运行时与前端展示语义见[技术设计](MealMate-V2-Technical-Design.md)。

## E8/E9 受理提交确认

第二轮独立复审发现 Start 和 Append 都可能在受理事务成功后丢失执行动作。补丁基于 `b8599898cd1393c958c171dacc53de089e3b16be`，位于本地分支 `fix/mealmate-v2-slice1-e8-e9-commit-ack`。当前为开发侧验证，下一轮独立复审及负责人签收均待进行。

| 验证 | 结果 |
| --- | --- |
| RED，基线 `b859989` | Start 和 Append 的本机 HTTP 请求均返回 `503 execution_failed`，而独立连接已分别看到受理事件和追加记录。基线重放 Start 后仍为 running 且无模型请求。基线重放 Append 后，下次模型请求仍缺少第 2 条输入。 |
| E8 · `TestRuntimeE8StartCommitAcknowledgementLost` | 6 个子场景。真实提交后只启动一次，已确认回滚时启动零次。读回暂不可用及受理事件损坏时返回可重试错误。核对了取消、持续读故障下的关闭和重启、历史、SSE 及重放。 |
| E9 · `TestRuntimeE9AppendCommitAcknowledgementLost` | 6 个子场景。并发重放共享 seq 2，后续模型实际收到一个相同凭据的信封。核对相同 ID 的内容冲突、外键回滚、错误票据、关闭，以及入队后账本写失败。 |
| 连续三轮 race | 2 个顶层测试 × 3，12 个子场景 × 3，36 次子场景全部通过。另行运行指定的 E7/E8/E9、结算恢复、输入送达和 Calculator 定向竞态回归，通过。 |
| 全量 Go 与竞态 | `go test -count=1 ./...` 及 `go test -race -count=1 ./...` 全部通过。V2 HTTP 包分别为 5.827 秒和 9.461 秒。原后端 HTTP 包全量 race 为 290.220 秒。计入指定的单轮定向和这两项全量，每个 E8/E9 子场景在最终 Go 文件上执行了 6 次。 |
| 关闭后的 goroutine | 另以临时 Go overlay 在两项持续读故障的关闭测试后采集 goroutine 栈，连续 3 轮均未检出待确认恢复、Worker、结算、SDK Session.Run 或受控模型请求协程残留。 |
| 静态与文档检查 | `go vet ./...`、`go build ./...` 通过。5 个修改或新增的 Go 文件已 gofmt，全模块 `gofmt -l .` 输出为空。仓库检查器通过 42 份 Markdown。工作区及暂存区差异检查通过。 |

E8 的关闭测试在独立读回持续失败时等待 Manager 退出，新 Manager 重开同一临时文件后按原编号读到一个 `server_interrupted` 终态。E9 在相同读故障下关闭，受控模型收到取消；已受理的第 2 条输入在快照、历史和重放中均为 `undelivered`。这些测试检查本次恢复协程随 Manager 退出。适用范围为同一独占 SQLite 文件、单 Manager 和开发态可控模型。

从本补丁的 V2 工作树根目录复跑。测试所需的 SQLite 文件及端口由测试创建。

```sh
cd hkustgz-mealmate-server
go test -race -count=3 -v ./internal/v2/httpapi -run '^TestRuntimeE[89]'
go test -race -count=1 ./internal/v2/... -run 'TestRuntimeE7|TestRuntimeE8|TestRuntimeE9|TestSettlementRecovery|TestInputDelivery|TestCalculator'
go test -count=1 ./...
go test -race -count=1 ./...
go vet ./...
go build ./...
gofmt -l .
cd ..
python3 scripts/ci/check_docs.py
git diff --check
git diff --cached --check
```
