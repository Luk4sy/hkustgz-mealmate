# MealMate Agent V2 · 代码处置

本表是未来实施的取舍清单。**保留**表示原实现继续服务或作为可运行对照，**复用**表示在原边界上调用已经成立的能力，**重写**表示按相同用户需求设计新的小模块，**删除**表示在 V2 迁移验收后移除指定适配逻辑的候选项。A、B 和 Stage 1 的可追溯版本均保留。源码列里的短路径相对 `hkustgz-mealmate-server`，默认提交 `371e979`。每项在[迁移计划](migration-plan.md)有相应验证。

| 处置 | 对象及源码依据 | 原因与迁移边界 |
| --- | --- | --- |
| 保留 | `cmd/server/main.go::run`、`internal/agent/model.go::NewDeepSeekDialogue`、`dialog.go::NewDialogue` | A 是行为基准和回滚入口。沿用显式模式启动，基线默认值实际为 demo。V2 上线决策独立于文档批准。 |
| 保留 | `internal/agent/phase1b*.go` 的受控 B，`phase_menu.go` 的中间协议；S-T12、S-T14 的正式路由测试 | 冻结 B 开发。可借用已有用例中的输入、故障和期待值。B 行为和中间实验均不构成 V2 的必经调用链。 |
| 保留 | `000fb5f` 的 `internal/agent/card_price_executor.go::execute`、`card_price_read.go::readCardPrice` 与审计工作树的审查报告 | Stage 1 已展示受信查询对象、SDK Call ID 去重、价格未知/不可用和观察追踪的价值。错卡/错规格发生在进入执行器前，原实现及未独立通过的补丁作为参考。独立与开发验收的范围见[证据记录](stage-1-evidence-review.md)。V2 在首个工具上重新实现受理绑定，独立复验。 |
| 保留 | `pipeline/import_menu.py`、`migrations/001_menu.sql` 与后续 `002–010`，`internal/platform/store/sqlite.go::Open` | 稳定菜品编号、规格 JSON、来源和历史表已经被前后端使用。离线导入与在线 Agent 生命周期分离。无新增数据库服务或迁移需求。 |
| 保留 | `56461c8` 的 Web `src/services/{api,chat,sse,contracts}.ts`、`features/{history,recovery}.ts` 和 `pages/ChatPage.tsx` | 已处理双 Content-Type、断流与明确重试。V2 继续产出相同事件、终态和公共卡片。验收用该 Web 分支。 |
| 复用 | `internal/user/account.go::Authenticate/ReadProfile`、`session.go::Sessions.Lookup`、`httpserver/account.go`、`feedback/{store,choice}.go` | owner 从认证上下文贯穿读取。选择、反馈及长期资料分开。已授权选择可用 `CreateChoiceTx` 加入终态事务。`SaveProfile` 自有写边界，未来聊天写入应先明确原子接口及授权，普通查询只读。 |
| 复用 | `httpserver/messages.go::sendMessage/lookupTurn/messageHistory`、`conversation/messages.go::AcceptWithCard/LookupTurn/History`、`card_reference.go::CardRef.Source` | 受理、卡片形状与归属、原号重放已有统一入口。点击结果必须继续核对原实体和规格。worker 注入业务执行器即可。 |
| 复用 | `httpserver/turn_executor.go::submitCard/execute/close`、`agent/turn_budget.go::TurnBudget` | 复用取消、受理屏障、工作者跟踪及额度。将这些通用能力提供给 V2；禁止 Runtime 通过新建 Runner 重置预算。 |
| 复用 | `conversation/finish.go::VerifyAndComplete/completeTurn/StatusByRequestID/Fail` | 可在同一短事务中保留写权、读取验证事实、写入终态并处理提交读回。V2 选择已提交结果这一条完成路径。A 常规的 `CompleteWithMealSearch` 仍服务 A。 |
| 复用 | `menu/search.go::searchOpen/ParseBudgetYuan`、`catalog.go::LookupDish`、`detail.go::ReadDetail`、`restaurants.go::ReadActiveRestaurant/ReadRestaurantMenu`、`hours.go::HoursForDate` | 查库、分价比较、营业安排及未知态已有实现。沿用返回的出处和有效性字段。`searchOpen` 是包内函数，从 menu 内的窄入口复用；`ReadDetail` 可查看下架菜，不能单凭返回了行就签发现价事实。 |
| 复用 | `conversation/dialog.go::RecentDialog`、`meal_search.go::ReadMealSearch`、`recommendation.go::LatestDisplayedMenuSource` | 已有按账户和会话查询的历史、当餐及展示来源。按需增加只读历史卡定位适配。B 的 `Phase1BMeal` 可选结构是持久化兼容数据，不能覆盖 A 或历史数据。 |
| 复用 | `agent/provider.go::deepSeekChat.GenerateContent` 的供应商完整帧核对，`model.go` 的 SDK 装配范例 | 保留完整 finish reason、错误和取消的处理。将 A 特有 JSON 格式开关、硬编码 SDK session 和 schema 适配与通用 provider 边界分开，原生 call ID 保持成对。 |
| 重写 | `dialog.go::modelTurn.run/attempt`、`model.go::runDialogLoop`、`phase1b.go::phaseBTurn.prepare` | 现有模型调度与业务状态彼此引用。V2 让一个通用 Runtime 管理一个 SDK Run，启动时登记工具，执行器返回观察。用无餐饮测试工具验收。 |
| 重写 | `dialog_facts.go` 的历史事实分流、`phase1b_facts.go::readFact/bindRestaurantCard/referencedCards`、Stage 1 的当前价格适配 | Phase 1 只注册无参 get_current_price_by_card_ref，服务端用已受理的点击取得源消息、餐厅、菜和原规格。名称、序号、全部规格和整店查询在后续分别设计；大而多选的旧 lookup_fact 留作行为对照。 |
| 重写 | `dialog_context.go::loadDialogContext/prompt/bindSearch`、`legacy_context.go`、`resume.go`、`next_batch.go` | 越过历史窗口的任务、改口和省略应交给模型与结构化状态。重用按归属的 store，从 V2 依赖图中去掉依据中文重构意图、替换工具或清空当餐的分支。 |
| 重写 | `phase1b_protocol.go::readMenu/validProposal`、`phase1b_finalize.go::verifyFinal`、`phase1b_render.go::renderFinal`、`httpserver/messages.go` 的正文发送 | 保留查询凭据、核验失败回执及快照渲染的业务规则。用按动作的小输入替代全字段终态提议。V2 在提交后从持久结果发送全部正文，各增量拼接须等于 result.text。 |
| 删除（V2 迁移后） | V2 接线中出现的 `chooseCommand` 工具显隐、`legacyIntent` 自动纠正、`attempt(..., requireSearch)` 重开、按工具结果短路到固定动作，以及 `phaseBModel.nativeTool` 对每一轮空正文的强制 | 分别会让 Go 决定用户想做什么，或让社交/澄清承担事实工具的协议成本。删除目标是 V2 的调用依赖。保留 A 存档、B 实验和对应测试，最终物理清理须单独列引用和回滚验证。 |
| 删除（V2 迁移后） | V2 路径中 `dialog.go` 完成前的 `emit(TextDelta, reply.Text)`、`messages.go` 的 `previewSent` 布尔补发逻辑 | 两者组合可能泄漏价格或丢失正文后缀。V2 直接以已提交 text 分段；断线可恢复完整结果。已部署 A 的现行路径单独保留。 |

## 可核验的证据入口

- A/B 的真实差异可用 `git diff 5d05450 371e979 -- hkustgz-mealmate-server/internal` 重查。事务 reader、营业对象 ID 和按请求读回属于两端共享增量。[完整差异](https://github.com/Luk4sy/hkustgz-mealmate/compare/5d05450...371e979)
- 有关历史卡的 Stage 1 源码应读取独立分支。`000fb5f` 只基于 A 源码基线；直接合并它会把不同祖先上的架构决策混在一起。[Stage 1 执行器](https://github.com/Luk4sy/hkustgz-mealmate/blob/000fb5f/hkustgz-mealmate-server/internal/agent/card_price_executor.go) · [执行器设计](https://github.com/Luk4sy/hkustgz-mealmate/blob/000fb5f/docs/architecture/stage-1-tool-executor.md)
- 数据读取及原子发布可分别核对领域查询、受理事务和最终事务。[菜单代码](https://github.com/Luk4sy/hkustgz-mealmate/tree/371e979/hkustgz-mealmate-server/internal/menu) · [会话代码](https://github.com/Luk4sy/hkustgz-mealmate/tree/371e979/hkustgz-mealmate-server/internal/conversation) · [Web 服务适配](https://github.com/Luk4sy/hkustgz-mealmate/tree/56461c8/hkustgz-mealmate-web/src/services)
