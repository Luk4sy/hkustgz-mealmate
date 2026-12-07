# MealMate V2 实施计划

> 总体方案与切片一获批。每个切片按 RED → GREEN → 回归 → 独立验收推进。实施时可用 Superpowers 的 `executing-plans` 逐项核对，复审使用可复跑的证据。本轮仅实施 Calculator Runtime。

**目标**　12 月 7 日展示学生从 Home 自然表达需求，到模型自主查真实校园菜单、按预算推荐、根据追问修改条件、核验后出卡的完整过程。推荐质量、事实准确性和任务完成率分别给出可复查的数据。

**架构与技术栈**　一个 Go `net/http` 服务提供 Explore 直查与 Agent 两种入口，共用目录和最终事实核验。SQLite、`database/sql`、tRPC-Agent-Go v1.11.2、DeepSeek、React/TypeScript/Vite、Python 离线管道。实施契约见[技术设计](MealMate-V2-Technical-Design.md)，功能优先级沿用 PRD V1.0。本计划中路径若标为“拟建”，表示将在获批的切片里创建。

## 1. 分支、复用与交付边界

| 来源 | 处理办法 |
| --- | --- |
| `dev/jingxu@371e9790245649feb1ea1a54ded6e7ef3aaeff83` | V2 本地分支 `feat/mealmate-v2-backend-rebuild` 从这个完整提交建立。新工作树 `hkustgz-mealmate-v2-backend-rebuild` 与原工作目录并列。Go 模块、SDK 锁、菜单阅读、离线管道及事务回归在此提交中齐全。 |
| `feat/react-web@56461c859f44ab54c44df389849d83aaa41e0c19` | 到切片四，从此 Git 对象选择性导出已跟踪的 `hkustgz-mealmate-web/` 浏览器源码、测试、锁文件与构建配置至新 `web-v2/`，记录源 SHA 与路径清单。独立调整 Web CI 路径。基线中的同名目录为 Taro，继续保留；React 工作树未跟踪的设计文件不属于输入。 |
| `5f7b499b1efa`、`07e290b20f3e` | 前者借用价格观察的幂等与迁店/规格失效反例，后者参考 Run 与价格验收思路。通过明确文件与测试逐项引入；历史分支和本地未提交补丁不整批合并。 |
| 数据与环境 | 用经审计的只读菜单快照初始化单独 V2 文件。真实模型凭据仅来自服务端环境；数据文件、私有对话、原始 trace 和凭据留在仓库外。 |

| 可复用的实物 | 要保留或适配的部分 | V2 重建范围 |
| --- | --- | --- |
| `internal/menu/{detail,catalog,restaurants,hours,search}.go`、`pipeline/import_menu.py`、`migrations/001_menu.sql` | 读取店菜规格、营业区间、金额/单餐资格及离线来源校验，抽成接受 DB 或事务的读取接口。 | `internal/v2/catalog` 增加全目录查询、无必填预算、精确规格、别名/区域、分页与状态；`pipeline/init_v2.py` 独立建库。 |
| `internal/user/account.go`、`internal/conversation/{messages,finish}.go`、`internal/platform/httpserver/turn_executor.go` | 验密原语、所有权、请求幂等、短事务和不确定提交读回；移植 DELETE journal/WAL 故障用例。 | `internal/v2/{identity,runs,httpapi,finalize}`、独立 `cmd/mealmate-v2`。游客、会话生命周期、追加输入、取消、事件游标与新终态语义。 |
| `internal/agent/{model,phase1b,turn_budget}.go` | SDK/DeepSeek 的装配方式与既有受控模型测试可作对照。 | `internal/v2/{runtime,tools,preferences}`。不依赖 V1 意图分流、固定 Phrase ID、旧工具协议或“必须三张”上限；模型调用由一个 SDK Run 管理。 |
| React `src/services/{http,sse,chat,contracts}.ts`、`src/features/{history,historyLoader,recovery}.ts`、`src/components/{ResultView,FoodDetail,RestaurantMenu}.tsx` | 复用 Fetch、SSE 分帧、恢复和展示组件及对应测试。 | 调整 `App.tsx`、`ChatPage.tsx`、`MenuSearch.tsx` 和 Vite 代理；补真实 URL、游客、事件游标、取消终态、独立 Explore、双语及比较表。 |

**总体约束。** 每切片一个验收包，保留模型类型、菜单摘要、版本、测试命令及结果。任何改动仅在 V2 工作树和 V2 数据文件中实施。每个涉及 Go 的切片先运行定向测试，交付前在 Go 模块执行 `go test ./...`、`go test -race -count=1 ./...`、`go vet ./...`、`go build ./...`；在仓库根跑 `python3 scripts/ci/check_docs.py` 和 `git diff --check`。每项通过前保留前一切片的独立可演示版本；发布动作单独授权。实施中可用旧分支观察差异，V2 的健康检查和演示命令直接指向 V2。

## 2. 五个纵向切片

日期为上海时间，按 11 月 29 日设计送审、11 月 30 日可开工估算。延迟获批时优先保住 P0，完整 PRD 的其余功能继续列在切片五。

| 切片 | 日期与依赖 | 演示可见的产物 | 通过门 |
| --- | --- | --- | --- |
| 1 · Calculator Runtime | 11/30，依赖设计批准 | 模型可通过观察完成两步计算；执行中可追加、取消、定位或恢复终态 | E1–E6 正式 Handler + 真实 SDK + 可控模型 |
| 2 · 真实菜单推荐 | 12/01–02，依赖 1 | 初次推荐与餐厅优先推荐，卡片有真实店、菜、规格、价格 | 数据校验、部分核验、错误提交与重放均通过 |
| 3 · 多轮与真实模型 | 12/03，依赖 2 | DeepSeek 自主选工具、继承预算、换批、点名查价或比较 | 独立记录真实请求和域测试，定位失败层次 |
| 4 · Web 联调 | 12/04–05，依赖 3；独立 Explore 使用 2 的目录 | 桌面 Home → Agent → 详情 → 返回、Explore、游客体验 | 浏览器真后端、恢复和双语冒烟 |
| 5 · 辅助能力与评测 | 12/06 验证与冻结，12/07 展示；完整辅助能力可延续到展示后 | 偏好授权、知识检索、比较扩展，配对评测与演示证据 | 按能力报告完成度，展示范围与完整 MVP 分开签收 |

### 切片 1 · 验证 SDK 与可控运行（P0）

开发入口位于 `cmd/mealmate-v2`。`internal/v2/runtime` 负责 SDK、provider、提议预检与 Calculator，`internal/v2/runs` 负责运行状态、版本账本和事务，`internal/v2/httpapi` 提供回环 HTTP/SSE。文件清单、实际断言和复跑命令见[切片一验证记录](MealMate-V2-Slice-1-Validation.md)。

- [x] **RED**　通过正式开发 Handler、真实回环连接、临时 SQLite、受控 Model 建立 E1–E6，用通道屏障控制模型、工具和 COMMIT 的相对次序。
- [x] **GREEN**　一个 Runner/Run 执行计算、追加及纠正。每个模型请求和 Tool Call 绑定已送入模型的输入版本，成功提交的观察产生可重放结果。
- [x] **开发验证**　执行 E1–E6、V2 定向竞态和全仓回归，记录结果与证据边界。

| Slice 1 阶段 | 当前状态 | 依据或下一动作 |
| --- | --- | --- |
| Development | Completed | 原开发交付提交 `a30e4a2`，保留 E1–E6 记录 |
| Post-Review Fixes | 第一批整改已提交为 `b859989`。E8/E9 的开发验证见[验证记录](MealMate-V2-Slice-1-Validation.md#e8e9-受理提交确认) | 受理提交确认补丁位于 `fix/mealmate-v2-slice1-e8-e9-commit-ack` 的未提交工作区 |
| Independent Review | 第二轮复审已完成，发现 E8、E9。本补丁待下一轮独立复审 | 按[整改证据包](MealMate-V2-Slice-1-Post-Review-Fix-Report.md)核对启动、分发、回滚和重试 |
| Owner Acceptance | 待负责人最终签收 | 签收及下一切片授权另行记录 |

| 实验 | 操作 | 通过标准 |
| --- | --- | --- |
| E1 · 回执与终止 | 第一次工具返回只在本次测试生成的观察 ID；第二次调用使用该值做下一步，再 `finish`。 | 下一模型请求含正确 `role=tool` 和匹配 Call ID；观察实际参与第二步。同一业务 Run/SDK invocation；提交后没有多余模型总结。 |
| E2 · 追加顺序 | 阻塞第一个工具，在同一 Run 连续加入两条正文相同、ID 不同的输入，再放行。 | 当前工具执行不被打断；下一模型请求先含工具回执，再含两条按序可区分的用户消息；确认输入版推进，重放同编号输入不重复。 |
| E3 · 晚到追加 | 分别在 `finish` 版本检查前、事务已提交后追加。应用重启再读追加状态。 | 前者获得同 Run 纠正并消费新条件后才成功；后者 `409 run_closed`；收到 202 的输入有显式已应用或未送达结局，永不悄悄遗漏。 |
| E4 · 限额、修正、无终态 | 错参数/未知工具、同一步多个调用整批拒绝、重复 Call ID/不同参数、超限、模型只输出普通文本。 | 观察或错误与原调用配对；无证据不能发布。每步计真实工具提议数，`finish` 计入，任一额度耗尽终止。无 `finish` 的 SDK 退出不产生成功。 |
| E5 · 取消与断线 | 分别阻塞模型/工具；断开 SSE、显式停止、deadline、服务关闭；提交前后竞态。 | 单纯断线后后台继续，用户停止可传到 `ctx.Done()`；关闭无泄漏、终态只有一份；已提交的成功不被迟到取消覆盖。 |
| E6 · 提供方与可观测性 | 本地 OpenAI 兼容 HTTP stub 返回工具、限流、超时和一次受控传输重试；给参数、错误和凭据放入脱敏探针。 | 同一模型逻辑调用与底层 HTTP 次数可分辨；无多余 Runner；业务日志及 SDK 错误日志均不含探针、授权头、原始提示或推理内容。 |

### 切片 2 · 菜单到推荐的闭环（P0）

拟建 `pipeline/init_v2.py`、`pipeline/test_init_v2.py`、`internal/v2/catalog/{query,seed_test}.go`、`tools/catalog.go`、`finalize/{verify,commit,commit_test}.go`、`httpapi/recommend_test.go`。首批注册四个目录工具与 `finish`，Explorer Handler 直接调同一 Catalog。

Phase 2 的目录数据范围是 `restaurant`、`food`、`food_variants` 和 `seed_manifest`。使用原始分类与已收录别名。规范分类、餐厅区域与中英别名的 `catalog_map` 属于 Slice 5 的目录扩展。[Phase 2 Schema](MealMate-V2-Database-Schema.md)

- [ ] **RED**　先确定按 food_id 人工维护的八类 meal_role 映射及夹具，再写 `TestCatalogSeedIdentity`、`TestDishAndRestaurantFirst`、`TestVerifyAndPublish`。正式 HTTP 测例抓捕模型所见候选、最终数据库和 SSE；并发更新用隔离 fixture 控制在查后、核验前。推荐一侧 15.00、15.01、未知价分开，检查同名错店和已停用原规格。
- [ ] **GREEN**　对独立文件执行显式菜单导入，产出计数/摘要。目录与最终核验共用 `QueryContext`/`QueryRowContext` 读取接口。`Finalizer.Finish(ctx,runID,inputRev,proposal)` 在事务内构建最终结果，按当时评审口径返回 3–5 或更少并记录本次展示顺序。A2 负责人已将产品要求更新为每次推荐 1–3 道。搜索候选分页保持原上限。确定性发布校验另行审批。客观筛选先于模型排序。`F_BF_060:base`「火山岩石板米饭」可以浏览，不能独立充作正餐；`F_BF_001` 真实零价且 `review_hold`，不能充作免费正餐。
- [ ] **验收**　执行 `python3 -m unittest discover -s pipeline -p 'test_*py'`（仓库根），`go test -race -count=1 ./internal/v2/...`（Go 模块）。证据包含 11/831/831/18、旧用户表零导入、全体价变化/部分有效、证据不足和真实空集、标明未匹配条件的替代、同一 Run 重选、DELETE journal/WAL、COMMIT 不确定且读回、SSE/历史/同编号定位一致。多规格和空价用合成数据验证，单独标明。

### 切片 3 · 自然检索、多轮与真实 DeepSeek（P0 主线、P1 对话）

拟建 `runtime/{deepseek,context}.go`、`runs/context_state.go`、`httpapi/dialogue_test.go`，迭代切片二工具说明；调用受控模型与真实 provider 共用同一套注册表和 finalizer。每次模型请求前装载当前输入版、历史显示顺序及单个附带实体。规格定位沿用源消息＋店＋菜＋规格。

- [ ] **RED**　比较六种等义表达在相同结构化工具调用下的结果；测“十五以内→改吃饭→换一批”、营业与库存证据、询价不改预算、比较第二/第四道、指定店搜索、附错实体、无匹配与语言切换；用模型故意传错 ID 来验证纠正。传统检索模型计数必须为零。
- [ ] **GREEN**　用真实 DeepSeek 兼容 adapter、环境变量 `DEEPSEEK_API_KEY`、`MEALMATE_MODEL` 接 V2；打通读取观察→纠正→提交。初版比较覆盖价格/规格/门店及有依据的偏好理由。无证据字段显示未知；模型自行决策，无独立意图提取调用。
- [ ] **验收**　`go test -race -count=1 ./internal/v2/...`。授权凭据和独立库可用后，真实跑中文无偏好代选、预算推荐→换批→卡片现价、指定店、无结果及中英切换。每轮记录模型名称、逻辑/HTTP 次数、工具参数摘要、执行状态、观察 ID、核验状态、首进度/完整结果延迟。报告区分意图/动作、参数、Go 执行、发布四层。模型离线或无凭据则列为真实模型未通过验收。

### 切片 4 · 桌面前后端联调（P0 演示、P1 完整体验）

拟建或适配 `web-v2/src/{App.tsx,services/sse.ts,services/chat.ts,services/contracts.ts,features/recovery.ts}`、页面 `Home/Explore/Agent/RestaurantDetail/DishDetail/Profile`、`web-v2/vite.config.ts`、`internal/v2/httpapi/{auth,discovery,history}.go` 和 `internal/v2/identity`。使用版本锁中的 React/Vite，路径路由可先用标准 History API/真实链接。

- [ ] **RED**　测试游客进入 Home、创建会话后仅自动发一次、无预算 Explore、登录注册/改密/退出、无效权限、断线后按游标恢复、Cancelled 不显示为 Failed。浏览器覆盖真实 URL 刷新、Ctrl/Cmd+点击、回到原会话位置、详情主动加/删一个 chip。
- [ ] **GREEN**　Vite 增 `/api/v2` 代理；扩 `SseParser` 的 `id:`、终态解析及恢复分支，保留原客户端校验。将 Run 状态提升到路由之上；实现持久侧栏、消息内菜卡/餐厅列表/比较表、图片占位、语言切换与储存、游客/账号隔离和会话删除。不要求填写初始偏好。
- [ ] **验收**　`npm ci`、`npm run typecheck`、`npm test`、`npm run build` 在 `web-v2` 执行；新页面测试须进入测试入口。回环 Go 服务＋浏览器执行桌面推荐、切详情时后台完成、返回重连、运行中追加/停止、登录用户跨刷新恢复。再查平板/窄屏与英文界面，区分模拟视口和实机证据。

### 切片 5 · 辅助能力与课程评估（P1/P2）

拟建 `internal/v2/preferences`、`tools/knowledge.go`、`httpapi/preferences.go`、`web-v2/src/pages/Profile.tsx` 偏好管理、`evaluation/v2/` 固定场景及评分程序。

- [ ] **RED**　长期偏好逐条同意、拒绝本会话有效、跨账号不能确认、可修改和删除；通用知识联网开关、外部服务不可用、外部菜谱不可支撑具体餐厅事实。比较覆盖多家餐厅及多道菜，验证比较内容与个性化建议。
- [ ] **GREEN**　接已授权偏好、固定通用食物知识搜索供应商、来源及知识/业务隔离。目录扩展用 `catalog_map` 管理经人工核实的分类、餐厅区域和中英别名映射。补齐完整分页、Profile 与辅助体验。供应商或数据未就绪时保留明确的能力限制。
- [ ] **验收**　运行 Go/Web 全套、独立 HTTP 和浏览器场景、课程配对实验。附未完成项、真实模型和测试夹具的独立结果。完整 MVP 以 PRD §14 逐项签收。

## 3. 课程评测与 12 月 7 日展示

**实验问题。** 让模型根据观察继续规划，是否提高多轮和比较任务的成功率？代价是多少？固定工作流仅用作离线对照，产品保留一个 Agent。

| 项目 | 建议执行方式 |
| --- | --- |
| 样本 | 先冻结 28 个基本脚本，每类 2 个，共 14 类（普通推荐、复合推荐、指定店、指定菜、比店、比菜、改单、换批、无结果、缺数据、工具故障、取消、混合语言、长期偏好）。列出输入、必要步骤、允许实体/价格与不可发布项。12/06 前选至少 8 个覆盖核心路径的配对脚本实跑，完整集单独报告；这些是实验规模建议。 |
| 对照 | 动态组用统一 SDK Run 自选工具。固定组同一模型结构化提取当前需求，按事先写定的任务→只读查询→固定排序/对比→同一 Finalizer 路径执行，不根据观察临时规划。相同目录快照、预算上限、权限、语言、可用数据、模型版本及生成参数；计入双方全部模型/HTTP 请求。故障及取消用同一注入。两组输入与预期在跑前冻结。 |
| 指标 | 事实正确率＝正确且可核实的公开事实数/所有公开事实数；显式约束满足率＝满足全部硬条件的正式候选数/有硬条件的正式候选数。无候选场景另测正确拒答和遗漏。任务完成率＝完成预期行为的脚本/执行脚本。盲评相关性和多样性各 1–5，附不同餐厅和类型数、可行候选池；报告双方分子、分母、各类结果、中位/P95 延迟、调用量与可得费用。 |
| 证据 | 固定 SQLite 及映射摘要、模型代号、时间、匿名 Run/Call/Observation ID、核验和终态原因。区分假模型契约、故障注入、真实 DeepSeek 与浏览器。关键错误至少复跑三次，报告分布；小样本不作显著性结论。演示前在已执行样本中错价、错店、越权、无提交伪成功必须为零；完整评测阈值另审。 |

**排期与降级。** 12/05 收口可运行主线；12/06 冻结依赖、菜单摘要、演示账号/游客状态和场景，准备一次带来源标记的已验证运行回放。12/07 首选现场真实运行；供应商中断时展示已录运行，明确记录时间，并用 Explore 实时查同一菜价。工期不足先推迟联网知识、别名长尾、辅助页面精修及扩大评测样本。保留验证后的菜品与餐厅两种推荐、真实卡片、最短多轮、正确停止和恢复。事实错价、未授权发布、追加条件被忽略等问题阻止受影响能力进入现场演示，不通过放宽预算、切换旧版 Agent 或把回放标成实时来补进度。

**审核点。** 切片一 E8/E9 补丁等待独立复审，随后由负责人最终验收。切片二开始前需要批准下一切片，并在 RED 阶段确定按 `food_id` 维护的人工 `meal_role` 映射。游客会话保留期、Explore 无活动会话时的详情入口、联网供应商及真实评测额度在各自切片前确认。
