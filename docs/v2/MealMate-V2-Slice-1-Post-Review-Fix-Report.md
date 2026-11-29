# MealMate V2 · Slice 1 独立复审整改报告

**待第二轮独立复审。** 原开发提交为 `a30e4a222969c4fd49f98d33d1a4155dd24c6059`。修复分支 `fix/mealmate-v2-slice1-post-review` 的 HEAD 仍是这个 SHA。本次修复以未暂存的工作区变更交付，尚无新的提交 SHA。复跑请使用包含本报告的 V2 独立工作树。负责人签收状态见[实施计划](MealMate-V2-Implementation-Plan.md)。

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

## 工作区和检查记录

修复分支没有独立的新提交。工作区包含 11 个已跟踪文件修改与 8 个未跟踪文件，暂存区为空。为方便本地审查者比对，15 个改动 Go 文件的内容摘要为 `1d73f6688f5614f6cf8365e32a04721fe82b5408d5337b6fd3a89f8684c4ec64`。计算时按仓库相对路径字节排序，将每个路径、NUL、该文件 SHA-256 的 32 个原始字节依次拼接，再计算 SHA-256。修复未提交、未推送，原 V1 工作树和菜单库没有写入。

| 检查 | 结果 |
| --- | --- |
| 负责人指定的定向 race | 通过，含终态恢复、默认与显式装配、E7 |
| V2 和 CLI 三轮 race | 28 个顶层测试 × 3，全部通过 |
| `go test -race -count=1 ./...` | 全模块通过，无 data race 报告。旧版 HTTP 包 302.165 秒，V2 HTTP 包 9.788 秒 |
| 全量 Go、vet、build、gofmt | 通过，格式检查无输出 |
| 文件与文档 | 41 份已跟踪文档和本份新增报告分别检查，链接及 JSON 检查无错误。工作区与暂存区 diff 检查、8 个新增文件逐个空白检查通过 |

## 证据边界

故障注入针对 SQLite 持续拒绝终态写入及驱动丢失提交确认。若存储永久不可用，服务无法保证落盘。若提供方请求被发送但没有完整答复，前端应显示“送达状态不确定”。两类不确定性必须分别处理。线上模型、React 和菜单业务属于后续切片。第二轮独立复审和负责人验收均待进行。
