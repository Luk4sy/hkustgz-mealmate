# MealMate V2 P3.2A GREEN 实施计划

2026-11-30（Asia/Shanghai）。适用基线为 `feat/mealmate-v2-slice2-catalog@65c156634958` 和本轮 RED 工作区。负责人确认开工后先实施 P3.2A。P3.2B、P3.3 和 P3.4 保留原有接线、终态与公开读回的阶段归属。[P3.2A Contract](../../v2/P3.2A-Catalog-Agent-Tools-Contract.md) · [Technical Design](../../v2/MealMate-V2-Technical-Design.md)

## 1. P3.2A 的交付边界

交付四个 Catalog 查询及其可信回执、单 Run 条件存储、追加式 Runtime Migration。保留 `finish` 契约与后续阶段需要的 RED，按阶段关闭测试。目录审核、导入、SQLite 发布文件和 V1 维持现有交付边界。

| 执行次序 | 依赖 | 完成标准 |
| --- | --- | --- |
| 1. Runtime Migration | P3.1B 的库身份与独占启动 | 新库、旧 Calculator 库同一 schema 版本，迁移可重开，冲突原子回滚。 |
| 2. 工具入口及首条规格查询 | 1 和 P3.1A 的只读 handle | `search_dishes` 从真实目录读取精确规格，对预算边界、真实空集、缺证、拒绝及故障分别给出正确回执。 |
| 3. 观察、条件和其余三个查询 | 2 | 稳定分页、可追溯的条件版本、Call ID 重放和当前 Run 引用通过。 |
| 4. 单 SDK Run 装配 | 1–3、P3.2B | 可控模型实际收到工具消息并用同一 Run 纠正，Calculator 回归通过。 |
| 5. 核验和持久提交 | 4、P3.3A/B | `finish` 严格验引用与 `clarify.issue`，事务完成前保留进度，提交确认后才结束 SDK。 |
| 6. 统一公开读回 | 5、P3.4A/B | 同一权威结果从事件、快照、定位、历史和重启重放读回。 |

## 2. 拟修改文件

下表路径相对于 `hkustgz-mealmate-server/`。标记「新增」的是拟实施文件。

| 阶段 | 文件 | 职责 |
| --- | --- | --- |
| P3.2A | `internal/v2/runs/store.go`、`internal/v2/runs/migrations.go`（新增） | 从 `Open` 执行 Runtime 版本迁移。保留 Calculator 旧表 DDL、读取和写入。 |
| P3.2A | `internal/v2/catalog/query.go`、`internal/v2/catalog/restaurant_queries.go`（新增） | 复用 `Reader`、`ReadVariant`、`Filter.Check` 和 `Search`。补受约束的规格查询、餐厅查询和 food 分页，旧读函数继续供现有调用者使用。 |
| P3.2A | `internal/v2/runs/catalog_tool_contract.go`、`internal/v2/runs/catalog_observations.go`（新增）、`internal/v2/runs/catalog_constraints.go`（新增） | 实现现有 `live.executeCatalogTool`；规范化参数、回执/游标、Call 绑定、观察及条件变更记账。复用 `ledger.go` 的 `RecordCalls`。 |
| P3.2A | `internal/v2/runs/catalog_*_contract_test.go`、`internal/v2/runs/catalog_contract_fixture_test.go` | 前三步用本轮 RED，补能单独触发读故障、重放和真实目录安装的验证。 |
| P3.2B | `internal/v2/runtime/runtime.go`、`internal/v2/runs/catalog_tool_contract.go`、`cmd/mealmate-v2/main.go`、`internal/v2/httpapi/catalog_tools_test.go`（新增） | 受控注册四个原生 Catalog 工具与 `finish` 的接线，沿用现有 Provider、Runner 和启动验证。在终态实现可用后再启用完整餐饮闭环。 |
| P3.3A/B | `internal/v2/finalize/verify.go`、`internal/v2/runs/catalog_finish.go`（新增）、`internal/v2/runs/settlement.go` | 只读核验、`issue` 模板、结果持久化与有界 COMMIT 读回。依据需要复用 `admission.go` 的连接隔离方式。 |
| P3.4A/B | `internal/v2/runs/store.go`、`internal/v2/httpapi/runs.go`，及 V2 读回测试 | 从同一权威行投影各读取入口。只有现有 HTTP 信封无法表达结果投影时才改 V2 Handler。 |

## 3. P3.2A 的实施与验证

从 `hkustgz-mealmate-server` 运行命令。每一步保存 RED、GREEN 证据。

### 1. 追加式 Runtime Migration

- [ ] 运行 `go test -count=1 ./internal/v2/runs -run 'TestRuntimeCatalogMigration|TestLegacyCalculatorSurvivesCatalogMigration'`。当前新旧库均读到版本 0，已有冲突对象的库仍能打开。
- [ ] 在 `Open` 验证 `application_id=1296904753` 后，用现有 SQLite 事务入口分发 `user_version`。新文件先在同一事务初始化原 schema，再调用同一迁移。旧文件版本 0 保留旧 DDL 和行，按观察、条件状态、变更审计、结果的顺序安装四张表，最后设置版本 1。版本 1 直接开启。版本前置条件或对象冲突不符时返回错误并关闭新 handle。
- [ ] 复用 `v2_run`、`v2_input`、`v2_model`、`v2_call`、`v2_event`，维持数值型 `v2_observation`。新增四张表的字段见 Contract §12.2，均以 `run_id` 外键归属。餐饮观察在 `(run_id,call_id)` 上唯一，现有 `v2_call` 继续保留全部提议。约束审计以 `(run_id,version)` 为键。结果以 `run_id` 为主键，使用 UPDATE 拒绝触发器及重复 INSERT 防护，包含 `INSERT OR REPLACE`。结果写入在 P3.3B 接通。
- [ ] 重跑定向测试，检查 DDL 和版本失败回滚，保留旧记录的表根页、旧观察值 42.5、已保存结果/消息/事件及计数。再运行原 Calculator 新请求和恢复回归。

### 2. 第一条 Catalog 工具和状态区分

- [ ] 先跑 `go test -count=1 ./internal/v2/runs -run 'TestSearchDishes(Price|UnknownPrice|EmptyVsInsufficient|RecommendEligibility)|TestCatalogReceiptGenericData'`。建立 `search_dishes` 的最短真实调用并保持其他测试为 RED。
- [ ] 给 `Search` 所用读取逻辑补可核对的排除证据。按硬条件与用途筛选规格，从 `food_variants` 读取价格与状态。15.00 元和已记录零价可通过 1500 分预算。15.01 元排除。空价与起价/参考价分别给 `price_unknown` 和 `price_not_listed`。营业判断复用上海时区安排。已确认无匹配、价格或营业证据不足、参数或引用阻止执行、技术故障各走其回执或错误路径。
- [ ] 由 `executeCatalogTool` 严格验证当前 Run、owner、已记账的 model/Call/工具/输入版与参数。使用已校验字段规范化参数，整数分价不经过浮点转换，保存摘要。Catalog 查询完成后将数据、状态、warnings、版本、范围和游标持久化为观察并返回共享回执。证据不足只授予 §5.5 的澄清权限，拒绝和技术故障无观察 ID。检查同 Call ID 同参数重放以及更换参数或工具冲突。
- [ ] 本步通过上述选择器、`TestObservationReplaySameArguments`、`TestObservationReplayChangedArguments` 和 `go test -count=1 ./internal/v2/catalog`。旧的目录价格、可见性、单餐资格、只读句柄测试继续通过。

### 3. 条件状态、菜单和其余查询

- [ ] 使用 `TestConstraint*`、`TestObservationBinds*` 及三个其余工具的 RED。在 `search_dishes` 与 `search_restaurants` 共用约束解析。单次过滤可收窄并保留原状态。验证 `changes[]` 全批输入归属、字段、类型和版本后，一次 Runtime 事务更新当前条件并写一条审计。拒绝批次不写状态或审计；重放不重复应用。观察记录实际使用的条件版本。
- [ ] 校验游标先绑定来源，再核对输入版、条件版和目录摘要，最后比较同版范围和整套排序键。失败在查询和条件更新前返回。使用已保存的游标状态或等价服务端认证，后续页不重新解释原查询。
- [ ] 餐厅查询保留可见空菜单店，预算内推荐须有同店合格代表规格。菜品详情按店、菜、规格精确读；缺省读原规格，只有 `variants=all` 才扩大。历史已展示值沿用后续阶段范围。
- [ ] 菜单查询先核对精确 ID 或同 Run 的 `{restaurant_id,obs_id}`，拒绝外部或冲突引用。先按已核定键排序分页 food，再载入每项全部有效规格。省略 `limit` 为 20，显式最多 50，超限拒绝。分页只数 food，`total` 与页大小或规格数无关。
- [ ] 运行 `go test -count=1 ./internal/v2/runs -run 'Test(Search|Get|Observation|Constraint|RejectedCall|CatalogToolSchemas)'`。验证 56 个 food 夹具得到 20/50 页及稳定的下一页，指定 food 的停用规格不出现。同版无结果与证据不足继续保留不同观察权限。

## 4. 依赖阶段的 GREEN 步骤

### 4.1 P3.2B 单 Run 装配

- [ ] 先补正式 V2 路由上的可控模型 RED。模型发一个查询，再次收到原 Call ID、结构化回执及输入版本，能纠正请求。验证不存在的目录不会装配业务执行器。
- [ ] 用 `runtime.Config.Tools` 和 `nativeTool.Call` 的现有绑定调用同一个执行函数。结构化回执沿 SDK 工具返回，缺预算或用户追加等情况继续走现有预算、预检及 Input Revision 规则。保留 Calculator 数值 wire 格式与开发注册方式。
- [ ] 让 Go 端已确认提交通过内部信号设置 `Session.committed`，再经 v1.11.2 `RegisterAfterTool` 的 `SkipSummarization` 终止。Catalog wire 成功为 `ok`，普通查询的 `ok` 不触发终止。纠正回执由原 Run 消费。完整终止验收依赖下一步真实提交。
- [ ] 运行 `go test -race -count=1 ./internal/v2/runtime ./internal/v2/runs ./internal/v2/httpapi`，按本节阶段选择已接通的测试。Calculator E1–E9 全部运行。

### 4.2 P3.3A/B 核验、澄清与一次 Runtime 提交

- [ ] 先跑 `go test -count=1 ./internal/v2/runs -run 'TestFinish|TestEmptyQueryHasObservation|TestRecommendationResultRejectsDuplicateOrOverwrite'`。用已落盘的真实观察调 `finish`，覆盖正确澄清、warning 或 status 不匹配、自报价格或文本、失效候选、真实空集及提交故障。
- [ ] 严格解码提议。对 `clarify`，检查 `issue` 只含 `obs_id/code`，按 Contract 三个 code 做 allowlist，要求持久观察的状态和 warning 同时匹配。Go 生成对应 locale 文案和空数组。对 `no_results`，至少引用一条同版、同条件、同目录的 `empty` 观察。技术错误走 Runtime 失败或可纠正路径。
- [ ] 复用 `verify.go` 的 `bindSelections/verify/ReadFacts`，新增只读核验入口，再释放 Catalog 连接。事实渲染、范围及硬条件基于同一核验结果。部分通过保留有效项；全体失效在现有预算内交回原 SDK Run。
- [ ] 在 `live.gate` 内复核 owner、`running`、`accepted_rev = applied_rev = step.Rev`、条件版本和目录摘要。Runtime 短事务插入唯一权威结果，更新 `v2_run` 助手消息及终态，写原序 `result/done`。已完成的等价提议通过摘要读回；冲突不改原行。核验及锁等待服从 Run deadline。
- [ ] COMMIT 前观察到取消则回滚。在提交回执不确定时，先释放或隔离连接，再用有界独立 Context 按原 `run_id` 和提议摘要读回结果、助手消息和两个事件。已提交只读回，已有终态保留，确认未提交才允许失败收尾，暂不可读沿现有结算机制恢复。用真事务故障注入区分这些分支。
- [ ] 重跑上面定向测试以及 P3-AT11–17 的并发、取消和读回用例。核对持久成功前无正式正文、卡片或 SDK 提交信号，成功后无额外模型总结。

### 4.3 P3.4A/B 统一公开读回

- [ ] 运行 `go test -count=1 ./internal/v2/runs -run '^TestRecommendationResultRecovery$'`。已完成流程后关闭 Catalog 并重开 Runtime。对比同 Run 的 Snapshot、Locate、同客户端编号 Start、History 与 Events。
- [ ] 在 `Manager.Snapshot/Locate/History/Events` 共用结果解码与投影。事件保留原有顺序和恢复游标，读取原处已提交的 `schema_version/catalog_sha256/kind/text/items/alternatives`。历史和快照使用 `recommendation_result`。相同编号恢复不启动模型。处理旧标量、缺失结果行与不支持版本时，沿现有契约分别读回或显式报错。
- [ ] 在正常 HTTP 和断线重连两个入口对比同一权威内容，运行 P3-AT18–21 和原 E1–E9。仅在提交可恢复后通过正式 HTTP/SSE 验收。

## 5. RED 与契约追踪

沿用现有 P3-AT 编号。表内的测试文件均在 `hkustgz-mealmate-server/internal/v2/runs/`。

| 验收 | 契约 | 测试锚点 | GREEN 所属 |
| --- | --- | --- | --- |
| P3-AT05–07 | §3.1、§5.1、§6 | `TestSearchDishes*`、`TestSearchRestaurants*`，覆盖预算、用途、候选归属、状态及技术读错。 | P3.2A |
| P3-AT06 | §5.3–5.4、§12.1 | `TestGetDishDetails*`、`TestGetRestaurantMenu*`。新增 `TestGetRestaurantMenuPageSizeDefaultsAndMaximum`，沿用 `TestCatalogToolSchemasRejectInvalidInputs/menu_too_many`。 | P3.2A |
| P3-AT07–09 | §3.1–3.4 | `TestCatalogReceiptGenericData`、`TestObservationBinds*`、`TestObservationReplay*`、`TestRejectedCallHasNoObservation`、`TestCatalogToolSchemasRejectInvalidInputs`。本组先证实 Go/SQLite 边界，SDK 消费另由 P3.2B 验收。 | P3.2A/B |
| P3-AT10 | §4、§12.2 | `TestConstraint*`。原子版本用例增加逐批审计、拒绝无审计和来源指针断言。 | P3.2A |
| P3-AT11–12 | §5.5、§6 | 原 `TestFinishRejects*`、`TestFinishReverifiesCurrentFacts`、`TestEmptyQueryHasObservation`；补 `TestFinishClarifyUsesVerifiedEvidence`、`TestFinishClarifyRejectsMismatchedEvidence` 和 `TestFinishKindMinimumRequirements/clarify_*`。 | P3.3A/B |
| P3-AT13–17 | §5.5、§12.2 | `TestFinishRuntimeAtomicPublish`、`TestFinishCatalogRuntimeSeparation`、`TestFinishRejectsInputAcceptedAfterProposal`；补 `TestRuntimeCatalogMigrationIsAdditive`、`TestRuntimeCatalogMigrationRollsBackOnConflict`、`TestLegacyCalculatorSurvivesCatalogMigration`、`TestRecommendationResultRejectsDuplicateOrOverwrite`。COMMIT 回执和取消探针按 P3.3B 执行。 | 迁移 P3.2A；写入 P3.3B |
| P3-AT18–21 | §5.5、Technical Design §5–6 | 新增 `TestRecommendationResultRecovery`；HTTP/SSE 与重启场景由 P3.4A/B 按正式路由验证。 | P3.4A/B |

[查询 RED](../../../hkustgz-mealmate-server/internal/v2/runs/catalog_tool_query_contract_test.go) · [观察与条件 RED](../../../hkustgz-mealmate-server/internal/v2/runs/catalog_observation_contract_test.go) · [终态 RED](../../../hkustgz-mealmate-server/internal/v2/runs/catalog_finish_contract_test.go) · [Migration RED](../../../hkustgz-mealmate-server/internal/v2/runs/catalog_migration_contract_test.go) · [结果恢复 RED](../../../hkustgz-mealmate-server/internal/v2/runs/catalog_recovery_contract_test.go)

## 6. 阶段验收与交付

每一步独立记录预期失败、转绿和回归。P3.2A 评审包单独列出已转绿的查询、迁移和条件，以及分别归属接线、终态、公开读回阶段的 RED。保留这些测试原断言。完整餐饮链路通过后，运行以下检查。

```sh
go test -count=1 ./...
go test -race -count=1 ./...
go vet ./...
go build ./cmd/mealmate-v2 ./cmd/server
```

从仓库根目录运行 `python3 scripts/ci/check_docs.py`、`git diff --check`，单独校验未跟踪文档。对比 Catalog、Inventory、Approval Overlay、导入器、Schema、原有 V1 和 Git 暂存区摘要。记录测试在哪个阶段实际走过读库、提交、SDK、HTTP 和 SSE。各阶段依负责人授权开工。
