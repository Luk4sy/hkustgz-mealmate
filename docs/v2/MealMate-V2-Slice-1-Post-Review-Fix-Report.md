# MealMate V2 · Slice 1 独立复审整改报告

**第二轮独立复审已完成，发现 E8、E9。本补丁待独立复审与负责人最终签收。** 第一批整改提交为 `b8599898cd1393c958c171dacc53de089e3b16be`，原 Slice 1 开发提交为 `a30e4a222969c4fd49f98d33d1a4155dd24c6059`。本轮使用本地分支 `fix/mealmate-v2-slice1-e8-e9-commit-ack`，HEAD 为 `b859989`。阶段状态见[实施计划](MealMate-V2-Implementation-Plan.md)。

## 第二轮发现及修复

| 场景 | `b859989` 正式 Handler 的实测结果 | 补丁的实测结果 |
| --- | --- | --- |
| E8 · Start 已提交，驱动返回错误 | SQLite 可读到 Run、首条输入和 accepted。首次请求返回 503，同编号重放返回 202/running，关闭 Manager 后模型调用仍为 0。 | 首次请求返回 202。并发重放和完成后重放都指向原 Run。最终只有一个 Run、一个初始输入、一个 accepted 事件和一个 SDK invocation。模型调用 1 次，持久化结果为 12。 |
| E9 · Append 已提交，驱动返回错误 | SQLite 中 `accepted_rev=2`。首次请求返回 503，重放返回 202/seq 2，下一次模型请求中该输入出现 0 次，`applied_rev` 仍为 1。 | 并发重放得到同一序号 2。后续每个模型请求只含一份该输入信封，凭据和正文与落盘值一致。版本只从 1 增到 2。一条追加记录按 accepted → dispatched → response_received 投影至 SSE、快照、历史和重放。 |

基线负对照用临时 Go overlay 载入原提交中的 Manager 和 Handler。测试驱动在目标 SQLite 事务执行原生 COMMIT 后暂停，单独的只读连接先核对文件内容，再允许驱动返回错误。修复测试还核对应用实际用于确认的物理连接与原写连接不同。E8 的单次模型调用场景预置一笔可信计算观察，真实的 `finish` 工具负责核验和提交。E7、E9 使用完整的计算及终结工具链。

### 受理、执行与恢复

1. 正常 Start 和 Append 各在一个事务内写受理记录、输入及对应事件。语句在 COMMIT 前失败即回滚。COMMIT 返回错误时，Manager 退役原物理连接，取得另一条连接，用一条 SQL 在同一快照内核对归属、Run、客户端编号、序号、服务端签发的凭据、原文、版本和受理事件。
2. 确认落盘才执行首次启动或入队。确认回滚返回 `503 commit_failed`。暂时无法读取或记录不一致，返回 `503 admission_pending` 和 `Retry-After: 1`。同编号重试可立即复核。服务也会自行退避重试，单次读回最多 250 毫秒，重试间隔由 25 毫秒增至最多 1 秒。
3. 初始受理的待执行操作按账号和会话保存在 Manager 内，追加受理的待执行操作保存在对应的 live Run 内。每个作用域至多保留一笔。首个确认者持原受理锁移除该操作、唤醒恢复协程，再启动 Worker 或执行一次 `Steer`。其他调用方只能读取已有结果。不同内容复用同一编号返回 `id_conflict`。待确认期间后来的追加不能越过前一笔。
4. SDK 成功入队之后无需写入额外的“已入队”标记。`accepted` 表示持久化受理，`dispatched` 和 `applied_rev` 来自实际送往模型适配器的请求，`response_received` 还需要完整模型回复。若模型请求账本写入失败，重放读回终态的输入状态，已入队的信封不会再次入队。
5. 待启动的 Run 可按归属和原编号取消。取消成功后模型调用为零。Manager 关闭等待恢复协程退出，已结束的 Session 不接收追加。进程重启沿用原规则将残余 running 行收尾为 `failed/server_interrupted`，旧队列不会重建。单实例、同一 Manager 生命周期内提供启动和入队去重。进程崩溃时跨 SQLite 和内存队列的 exactly-once 投递无法保证。

```mermaid
flowchart TD
    C[SQLite 已提交，驱动返回错误] --> Old[修复前首次返回错误]
    Old --> OldStart[重放已有 Run，缺少 Worker]
    Old --> OldAppend[重放已有输入，缺少队列消息]
    C --> Read[修复后用独立连接核对本次受理]
    Read -->|已提交| Once[在原受理锁下消费一次待执行操作]
    Once --> Start[启动 Worker]
    Once --> Steer[将原输入送入 SDK 队列]
    Read -->|已回滚| Failed[commit_failed]
    Read -->|不可读或不一致| Pending[admission_pending]
    Pending -->|同编号重试或后台复核| Read
```

### 本轮测试及工作区

| 测试 | 故障和观察点 |
| --- | --- |
| E8，6 个子场景 | 成功提交后丢确认、延迟外键使原生 COMMIT 失败、独立读回暂不可用、accepted 内容不一致、启动前取消、读故障持续至关闭再重开数据库。回滚和启动前取消均为零模型调用。 |
| E9，6 个子场景 | 成功提交后丢确认、延迟外键回滚、独立读回暂不可用、输入凭据不一致、读故障持续至关闭、入队后模型请求账本写入失败。对比真实 SDK 请求、事件转换、历史、定位、同编号及冲突内容重放。 |

本补丁开发验证已完成。12 个子场景连续三轮竞态通过，E7、全量 Go、全量 race、vet 和构建通过。文档与 Git 差异检查通过。本地独立分支 HEAD 为 `b859989`，本补丁含 6 个已跟踪文件修改、2 个新增文件，均未暂存。[本轮验证记录和完整复跑命令](MealMate-V2-Slice-1-Validation.md#e8e9-受理提交确认)。

| 本轮文件 | 职责 |
| --- | --- |
| `internal/v2/runs/admission.go`（新增）、`internal/v2/runs/manager.go` | 独立读回、待确认操作、单次启动/分发、取消及关闭 |
| `internal/v2/httpapi/runs.go` | 受理待确认的 HTTP 状态及重试提示 |
| `internal/v2/httpapi/commit_ack_test.go`、`internal/v2/httpapi/admission_ack_test.go`（新增） | 共享真实 SQLite COMMIT 故障驱动、独立观察连接及 E8/E9 正式路由回归 |
| `docs/v2/MealMate-V2-Slice-1-Post-Review-Fix-Report.md`、`docs/v2/MealMate-V2-Slice-1-Validation.md`、`docs/v2/MealMate-V2-Implementation-Plan.md` | 本补丁证据、复跑步骤、独立审查和负责人验收状态 |

代码路径相对 `hkustgz-mealmate-server/`。以下保留第一批整改的开发记录。

## 修复结论与证据

| 审查项 | 开发结论 | 复现、修复和反证 |
| --- | --- | --- |
| P1 · Run 终态恢复 | **FIXED** | 基线在首次真实 SQLite 终态写入失败后持续故障 2.15 秒，追加请求返回 `409 run_closed`，库中仍为 running。修复后释放执行 Session，以原 Run ID 和原失败/取消原因进行有界尝试，服务运行期间按退避重试。实测 `running/recovering` 的追加返回 `503 settlement_pending` 和 `Retry-After`。移除触发器后恢复为 `failed/missing_finish`。只有一个 done、零个 result、一个原始用户输入和一次模型调用。 |
| P2 · 输入状态 | **FIXED** | 旧快照和历史缺少输入送达证据，旧 `applied` 仅能证明本地分发。现在同一 `delivery_state` 投影用于快照、定位、历史、追加回执、SSE。真实回环提供方返回 HTTP 502 时记录一次 HTTP 尝试，输入进入 `uncertain`。未进入模型请求的输入在收尾时成为 `undelivered`。半截或无助手信息的响应不作有效回复证据。 |
| P2 · 开发工具隔离 | **FIXED** | 原实现向默认模型请求声明了 calculator 和 finish。现在默认声明零个工具，伪造任一名称均记作未知提议，观察数为零。开发装配显式启用两者后，两次模型调用即可提交 12。独立工具注册的测试还核对了其实际回执及账本。 |
| P2 · COMMIT 成功但确认丢失 | **FIXED** | 此项补齐实验证据。测试驱动先调用真正的 SQLite `driver.Tx.Commit()`。独立只读连接此时已看见 `completed`、消息 ID 和正文 `12`，随后才让驱动返回一次错误。应用用原 Run ID 读回 `completed`。两次模型调用、一次成功写、一个 result、一个 done 和一条助手消息。重放和迟到取消仍定位同一结果。 |

**恢复的持久边界。** active 表只管理可执行的 Session。Runner 退出后，待收尾记录只保留归属、Run ID 和终态信息。每次收尾在短事务内先查已有终态，仅对仍在运行的行写失败或取消。读回已完成的结果时保留原消息及事件。关服结束恢复线程；如果此时数据库仍不能写，数据库里的 running 行由下次成功打开该库的启动扫描收尾为 `server_interrupted`。此时只能报告进程中断，先前仅存在于内存中的详细原因不能恢复。

### 新增的独立测试

| 测试 | 判定依据 |
| --- | --- |
| `TestSettlementRecoveryAfterDatabaseOutage` | SQLite 触发器发信号表明真正的终态写已经开始，再持续拒绝终态更新，明确跨过原两秒窗口。核对恢复阶段、503、冷却提示、没有新输入、解除故障后的 SSE、历史、定位和终态计数。 |
| `TestSettlementRecoveryShutdownAndRestart` | 保持写故障，关闭 Manager，验证 worker 退出。关闭并重开 SQLite 文件，随后由新 Manager 扫描残留的 running 行，检查中断原因和单一终态事件。 |
| `TestSettlementRecoveryRequiresDurableFinish` | 注册故意只回报 committed 的测试工具。缺少持久读回时，反例在等待终态时超时。修复后实际以 failed/missing_finish 收尾，SSE 没有成功结果。 |
| `TestInputDeliveryState` | 同时观察已分发、已受理、收到回复、未送达与状态不确定的不同输入。检查 SSE 转移顺序、快照和历史、按编号重放、畸形响应和未完成帧。 |
| `TestInputDeliveryHTTPFailure`、`TestInputDeliveryLegacyProjection` | 本地兼容 HTTP 端点返回 502。另构造符合 `a30e4a2` 旧数据库格式的行和事件，核对保守投影与历史回放。 |
| `TestCalculatorDisabledByDefault`、`TestCalculatorEnabledInDevelopment` | 查看实际 SDK 模型请求收到的工具声明，提交受控工具调用并核对执行、观察及发布结果。 |
| `TestRuntimeE7CommitAcknowledgementLost` | 在 COMMIT 后、向应用返回错误前设置屏障。测试通过独立连接核对实际落盘，并在发出任何 HTTP 读取前拦截应用自身读取的行。基线负对照通过临时 Go overlay 跳过 `commit_failed` 的原 ID 读回，用例在读回断言处失败。 |

原有 E1（配对回执、提交后终止）、E2（运行中追加）、E3（旧版 finish 竞争）、E4（错误工具与预算）、E5（取消、回滚、断线）和 E6（本地 Provider、重试、日志）均通过。E7 为本次新增。逐个核对 `a30e4a2` 中全部 19 个原有顶层测试名称，再比对本次的测试日志，原 19 个和新增 9 个均连续通过三轮 race，共 84 次顶层测试通过。

### 文件清单

下表代码路径相对 `hkustgz-mealmate-server`。

| 文件 | 本次修改 |
| --- | --- |
| `internal/v2/runs/manager.go`、新增 `settlement.go`（同目录） | 执行和恢复的交接、输入受理保护、关闭与退避重试 |
| `internal/v2/runs/store.go`、新增 `input.go`（同目录） | 快照与历史、输入状态转移、完整响应凭据、旧库事件投影 |
| `internal/v2/runtime/provider.go`、`runtime.go`、新增 `development_tools.go`（同目录） | 有效响应检测、按实际注册表预检、开发工具与算术终结器装配 |
| `internal/v2/runs/ledger.go`、`cmd/mealmate-v2/main.go` | 持久化预检后的工具标识，开发入口显式选用算术工具 |
| `internal/v2/httpapi/runs.go`、`runtime_test.go`（同目录） | 可重试的恢复状态，测试装配与默认装配分离 |
| 新增 `internal/v2/httpapi/settlement_test.go`、`input_delivery_test.go`、`calculator_registration_test.go`、`commit_ack_test.go`（同目录） | 上述 9 个顶层测试及子场景 |
| `docs/v2/` 下的本报告、[技术设计](MealMate-V2-Technical-Design.md)、[实施计划](MealMate-V2-Implementation-Plan.md)、[原验证记录及追加交付](MealMate-V2-Slice-1-Validation.md) | 更新状态语义、前端文案、验收状态与来源追溯 |

## 数据与需求来源索引

| 内容 | 来源和统计口径 |
| --- | --- |
| 产品需求 | 负责人在“MealMate V2 — Project Handover & Initial Audit”对话中，答复“如果 PRD V1.0 还有单独的功能正文…”时提供的《MealMate V2 — Product Requirements Document (PRD)》，V1.0，状态 Product Requirements Baseline，§1–20。尚未确认该版本独立仓库文件的位置。 |
| 原始工程与菜单审计 | 项目父目录下 `output/MealMate-V2-Audit-20261129.DcYh4J/MealMate-V2-Project-Audit.md`，2026-11-29，§4–5。文件 SHA-256 为 `4778c85970de109249caaeb4baf22e01e93aae7abd2e16a981e575cb3c3f3ef1`。 |
| 审计菜单快照 | 项目父目录下 `output/MealMate-V1-Integration-20261126.qHo74L/baseline.db`。整个文件 798720 字节，SHA-256 为 `4ab1b7f068ba6130ab1573964fbb6d532444b30ef78a547797da5d0510bbed7f`。11 家为 `restaurant` 全表行数，831 道为 `food` 全表行数，831 个规格为逐菜展开 `variants_json` 的元素总数。18 条为 `food.review_hold=1`，包含在 831 内。该数量仅描述收录情况。 |

## 独立复跑

从本报告所属修复工作树根目录开始。测试自行创建临时 SQLite 和回环客户端，无需提供生产菜单库或在线模型密钥。

```sh
cd hkustgz-mealmate-server
go test -race -count=1 ./internal/v2/... -run 'TestSettlementRecovery|TestCalculator|TestRuntimeE7'
go test -race -count=1 -v ./internal/v2/httpapi -run '^TestInputDelivery'
go test -race -count=3 ./cmd/mealmate-v2 ./internal/v2/...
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

## 第一批交付时的工作区和检查记录

第一批交付时，工作区包含 11 个已跟踪文件修改与 8 个未跟踪文件，暂存区为空。这批修复随后提交为 `b859989`。交付时 15 个改动 Go 文件的内容摘要为 `1d73f6688f5614f6cf8365e32a04721fe82b5408d5337b6fd3a89f8684c4ec64`。计算时按仓库相对路径字节排序，将每个路径、NUL、该文件 SHA-256 的 32 个原始字节依次拼接，再计算 SHA-256。

| 检查 | 结果 |
| --- | --- |
| 负责人指定的定向 race | 通过，含终态恢复、默认与显式装配、E7 |
| V2 和 CLI 三轮 race | 28 个顶层测试 × 3，全部通过 |
| `go test -race -count=1 ./...` | 全模块通过，无 data race 报告。旧版 HTTP 包 302.165 秒，V2 HTTP 包 9.788 秒 |
| 全量 Go、vet、build、gofmt | 通过，格式检查无输出 |
| 文件与文档 | 41 份已跟踪文档和本份新增报告分别检查，链接及 JSON 检查无错误。工作区与暂存区 diff 检查、8 个新增文件逐个空白检查通过 |

## 证据边界

第一批故障注入针对 SQLite 持续拒绝终态写入及驱动丢失终态提交确认。若存储永久不可用，服务无法保证落盘。若提供方请求被发送但没有完整答复，前端应显示“送达状态不确定”。线上模型、React 和菜单业务属于后续切片。
