# MealMate Agent V2 · Stage 1 整改报告

目标分支为 `refactor/mealmate-agent-v2-audit`，验证基线为 `000fb5f8c469`。本次整改对应 Stage 1 独立审查的 H1–H3、M1。独立审查中的 A 列表和 B 序号是两条入口的简称。正式 Handler 使用临时 SQLite、可控 SDK 模型和真实受理、存储、SSE 与重放路径。

## 独立复审状态

上轮独立复审结论为 **FAIL**。复审确认 H2 与 M1 可关闭，并发现 H1 与 H3 各有一个新的错价路径。

- **H1** · 最近一批只有一张卡时，用户明确指定另一道菜及餐厅，仍可能取唯一历史卡报价。
- **H3** · 「只查原规格，不用列出全部规格」可能被判成列全部规格，导致返回替代规格的价格。

### H1 与 H3 补充整改

- **H1** · 进入执行器前，点名的历史菜品先按最近一批展示快照匹配。已明确说出的餐厅必须一致；同时给出序号时，序号也必须指向匹配卡片。查无匹配或无法唯一定位时，请用户点开原卡，并保持无价格、无价格观察。对「它」这类无名称指代仍可使用唯一卡片。
- **H3** · 明确只查原规格时沿用原规格。判断全规格范围时逐句排除否定的列表要求，「不用解释，列出全部规格」这样的肯定请求仍会正常列出有效规格。
- **RED / GREEN** · [正式路由回归](../../hkustgz-mealmate-server/internal/platform/httpserver/stage1_remediation_test.go)在修复前复现 4 条错菜或错店，以及原规格停用和删除后列出替代规格。修复后，匹配的单卡和无名称单卡照常报价；不匹配时在价格执行前澄清。原规格只查与否定列表均返回原规格不可用，明确列全仍返回 31.25 元的大份。SSE、助手历史、定位及同编号重放逐项核对。

## 整改与证据

| 项目 | 修复 | 正式路由证据 |
| --- | --- | --- |
| H1 · 历史实体 | 点击引用使用受理绑定。序号和明确历史菜名从本账号、本会话的已完成助手消息取原卡。读事务核对源消息、原店、菜品及适用规格；菜已迁店时在读取目的店规格和价格前停止。明确查原卡标价时仍读已授权快照。 | 完整点卡、口语询价、无点击序号、按原店与名字追问、规格列表均覆盖迁店。目的店价格 `45.67` 不进入 SSE、历史或定位，终态说明原餐厅不匹配。两张原卡比较仍使用各自的原标价。 |
| H2 · 终态后发价 | 价格载荷保留在待提交答案。组合回答可先发不带价格的位置；提交成功后，HTTP 按已发送前缀从持久化结果补发剩余正文。原有进度事件、提交不确定读回和同编号重放沿用。 | SQLite 触发器拒绝 `completed`。完整卡、口语、规格列表、序号、原标价及组合位置与价格或加蛋总价均未提前发送金额，历史和重放保存失败。提交实际成功但确认丢失时读回已完成终态，SSE、历史和重放金额一致。 |
| H3 · 原规格和全部规格 | 精确规格默认使用原卡 ID。全部规格必须由明确的列表请求触发，按原店、原菜查询有效规格，分价由 Go 从已核实结构化回执渲染。餐厅菜单导航未绑定规格时，单个有效规格可直接报价，多规格要求用户选择或明确列全。 | 分别停用与删除原规格，同时保留 31.25 元的大份。询问原规格只得到不可用说明；明确要求全部规格才列出在售大份。 |
| M1 · 观察与发布 | `request_id` 和 `observation_id` 关联来源卡实体、读取结果和实际提交及 SSE 写入。组合与比较逐笔记录。日志包含原始 SDK Call ID（有值时）、已采用的观察，以及正文补发、终态和 done 的尝试与写出状态。 | 正式路由断言原店、原菜、原规格和源消息 ID。拒绝提交后观测不会被标成已采用。对两卡比较核查两个不同观察 ID，且同编号重放无新增模型或观察。 |

核心改动在 [卡片执行器](../../hkustgz-mealmate-server/internal/agent/card_price_executor.go)、[作用域读取](../../hkustgz-mealmate-server/internal/agent/card_price_read.go)、[历史事实路由](../../hkustgz-mealmate-server/internal/agent/dialog_facts.go)、[组合事实](../../hkustgz-mealmate-server/internal/agent/meal_followup.go)、[提交读回与 SSE](../../hkustgz-mealmate-server/internal/platform/httpserver/messages.go) 及 [发布诊断](../../hkustgz-mealmate-server/internal/platform/httpserver/turn_executor.go)。新增 [Stage 1 正式路由回归](../../hkustgz-mealmate-server/internal/platform/httpserver/stage1_remediation_test.go)。

## 验证记录

RED 使用审查用例，确认 4 个迁店用例缺少正确的原店不匹配结果、4 个提交失败用例提前向 SSE 发价，以及原规格停用后返回其他规格价格。后续扩充旧卡标价、组合文本、删除原规格、同名历史菜指代及逐笔关联。

| 命令及证据 | 结果 |
| --- | --- |
| `go test -count=1 -mod=readonly -run 'TestStage1\|TestReadCardPrice\|TestPriceExecutor\|TestVerifiedFactStream\|TestEggPriceUsesImmediatelyReferencedCard' ./internal/agent ./internal/platform/httpserver` | 通过。新增矩阵覆盖 17 个路由子场景，另覆盖原规格停用和删除、两张历史卡比较及提交确认丢失。 |
| 用原审查 overlay 重跑 `TestIndependentStage1`（含竞态检测） | Agent 和 HTTP 两包通过。 |
| `go test -tags sqlite_trace` 复跑原 SQL 计数探针 | 8 次同 SDK ID 投递累计 4 条 SELECT。变参重投冲突后仍为 4 条。新 ID 及两次无 ID 执行后累计 16 条。 |
| `go test -count=1 -mod=readonly ./...` | 全量通过，HTTP 包 18.345 秒。 |
| `go test -race -count=1 -mod=readonly ./...` | 全量通过，HTTP 包 208.413 秒。 |
| `go vet -mod=readonly ./...`、`gofmt -l .`、`go build -mod=readonly -o <临时目录>/mealmate-server ./cmd/server` | vet 和构建通过，格式检查无输出。 |
| 文档和 Git 差异检查 | 检查已跟踪 Markdown，并单独检查新增报告和原未跟踪审查报告。工作区、暂存区和新增文件的空白检查通过。 |

历史事实单元测试的夹具也补齐了正式受理的 pending 轮次。所有旧的价格、来源、隔离和响应断言保留。

H1/H3 补充整改后重新运行了定向回归、独立复审探针和全量 Go 测试。`go test -race -count=1 -mod=readonly ./...` 全量通过，HTTP 包耗时 198.137 秒。Vet、格式检查、临时目录构建、文档和 Git 差异检查均通过。

## 边界与 Git 状态

- 价格口径是受信快照或查询时读到的菜单记录。菜单读事务与后续对话终态提交之间可能发生新的菜单修改，阶段内沿用既有事务和提交恢复边界。
- 已覆盖可控模型及本地 HTTP；真实 DeepSeek 对口语的工具选择概率、React 和网络断线的实际显示本轮未重测。SSE 写入日志只能证明服务端写入并刷新成功。
- 点名历史菜品的自动匹配范围为最近一批。查询更早的卡片可以通过点击原卡指定来源。
- 本报告记录基于 `000fb5f8c469` 的整改版本。补充整改完成后仍需独立复审，验收前停在 Stage 1。
