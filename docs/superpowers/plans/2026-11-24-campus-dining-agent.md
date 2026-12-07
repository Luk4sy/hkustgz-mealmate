# 校园用餐 Agent 第一阶段实施计划

按 Superpowers executing-plans 或 subagent-driven-development 逐项执行。设计依据为[第一阶段 spec](../specs/2026-11-24-campus-dining-agent-design.md)。目标是让同一位学生从“突然想吃面”一路问到“就吃第一个”。沿用 React、TypeScript、SSE、Go、tRPC-Agent-Go、DeepSeek 和 SQLite。

## 执行条件与复核重点

已有[多轮对话计划](2026-11-24-multiturn-meal-agent.md)记录了会追问餐次的旧基线。执行前核对实际分支和未提交改动，保证 dialog.go、dialog_facts.go、009 迁移及其测试在所用工作树可用。下列 Go 路径以 hkustgz-mealmate-server 为根，Web 路径以 feat/react-web 的 hkustgz-mealmate-web 为根。各批先补正式入口测试，确认失败原因后实现，再用同一命令复测。已通过的旧行为直接复用。

每轮按登录身份核对归属。价格使用真实规格，按整数分算金额；未知过敏原须说明无法核实。人工复核尤其看五种情况：无资料且未知价、跨店同名加料、混合追问带入新限制、流中途失败、重放写入选择。每项均在下列任务有对应验证。提交按仓库授权。长期画像写入、餐食照片和周总结另期实施。

### 1. 无资料账号也能从一句话开始选餐

- [x] 在 internal/platform/httpserver/dialogue_test.go 增加 TestCasualMealStart。通过正式登录和聊天入口，固定上海午间时间，夹具含营业中有价面、未知价面、白米饭和打烊面馆。发送“突然想吃面”，断言直接出营业中面食卡、未知价保持 null；打烊项只能带明确状态单列。再问“最多 0 元”，只有确实零元的合格规格可入选。无烧烤时说明暂未收录。
- [x] 运行 go test ./internal/platform/httpserver -run TestCasualMealStart -count=1，记录失败断言。修改 internal/agent/dialog_context.go、menu_turn.go 和 internal/menu/search.go，复用校园时间及已有硬约束检查，区分无上限与零元。资料空缺允许推荐，已有或待核实忌口仍生效。保留公开 foods 搜索的必填预算。同步共享 spec §1、§4 与后端需求。
- [x] 用同一路由测试“帮我准备面试”与“明天面试，中午想吃面”。前者简短带回用餐并保持数据库状态，后者查菜单。复跑上述命令及 go test ./internal/menu ./internal/agent。

**本轮验证。** TestCasualMealStart 在修改前得到 clarification。修改后，以临时 SQLite、正式登录与聊天路由、固定上海时间 12:10 和可控模型验证：未知价、真实零元、明确打烊的备选、题外插问、同句面试与午餐、烧烤无匹配均通过。同编号重放复用原终态。模型首次误追问时允许一次纠正。完整竞态测试通过，固定时钟接入后另跑目标竞态测试、vet 和构建。真实供应商与浏览器体验留给第 6 项。

### 2. 餐厅、菜品与完整菜单可按实体读取

- [x] 新增 TestRestaurantMenuFacts 到 internal/platform/httpserver/dialogue_test.go。两店各含同名菜；查兰州拉面只列本店，判定营业覆盖明确休息日、闭店、时段未知。检查分类概览和完整菜单集合、无图、未知价、大菜单与合法空菜单。执行 go test ./internal/platform/httpserver -run TestRestaurantMenuFacts。
- [x] 在 internal/menu/catalog.go、hours.go 和 internal/agent/dialog_facts.go 扩展查询。根据门店稳定 ID 返回当日营业依据和分类；店名有歧义时提供可区分的店供选择。复用详情的规格 ID 与来源。共享 spec §5 先定义向后兼容的餐厅卡列表、闭店备选的状态标识及完整菜单读取契约，写入输入、空值、分页或完整返回边界、错误和响应样例。保留旧菜品 cards 的解析方式。
- [x] 在共享契约约定可选卡片引用，至少标识来源消息、餐厅及可选菜品和规格。服务端验证来源归属及实体对应关系；旧客户端纯文本可继续提问。用另一账号或会话的引用复跑路由测试，验证隔离。对销量、便携、口味问题只声明有依据的事实，缺销量时给个性化建议。

**本轮验证。** 正式 HTTP 路由在空实现时返回 404。迁移 010 后，临时 SQLite 和可控模型覆盖 44 道菜单、三张概览卡、同名餐厅、空菜单、营业结束时间及未知时段。点击菜品的问价按源助手消息和实体校验，同编号重放、错误规格及跨账号/会话访问均有回归。销量未知时以本人已点赞的菜说明理由，打包建议注明餐盒信息缺失。React 实现与真实供应商验收归入第 6 项。

### 3. 多问题查证、改单、换店和推荐排序

- [x] 在 dialogue_test.go 增加 TestMealFollowupScope，在 next_batch_test.go 增加 TestChangeRestaurant。测试模型顺序与库顺序相反、两家有同名加蛋但仅一处明确适用、14 元加 2 元超过 15 元、两店同规格比价与不可比时列范围。单纯问价保留原预算；同句另设 10 元或说“别放花生”，必须影响下次换批。运行 go test ./internal/platform/httpserver -run 'TestMealFollowupScope|TestChangeRestaurant'。
- [x] 在 internal/agent/dialog.go、dialog_facts.go、dialog_context.go、next_batch.go 和 internal/conversation/meal_search.go 复用历史排序、已展示集合和已核实条件。让同轮工具能分别查位置和加项；每个金额绑定适用的菜品与规格。显式焦点排除一家，未指定时排除刚展示的所有店；同款用尽再说明相近替代。重新登录后复测引用与换店。
- [x] 同餐换面为饭保留限制；开始新餐重置旧预算，新会话确认所指后才能继承本人的旧餐。加测试覆盖喜欢的菜优先、随便推荐兼顾多样、单餐和组合总价、多人总额、超预算备选标差价、单点主食过滤。复跑目标用例及既有过敏保证与最终复核测试。

**2026-11-25 后端验收记录。** 正式 HTTP 回归集中在 meal_followup_test.go。覆盖两张卡按序问位置和加价、缺依据的加蛋、两店同款比价和起价、带预算或忌口的换店、数据库重开与重新登录后的焦点。模型为可控替身，加蛋价格是夹具中的规格级来源，未据此补写校园菜单。后续补验使用 meal_planning_test.go 的正式路由、临时 SQLite 与可控模型。覆盖喜欢优先、不同店推荐、同店两人总预算、组合总价不足、超预算备选差额，以及新会话确认前后、数据库重开、旧条件变化、确认过期与跨账号隔离。真实供应商与页面体验留给第 6 项。

### 4. 已核实的正文按段发布

- [x] 在 internal/platform/httpserver/lifecycle_test.go 添加 TestVerifiedFactStream。开临时 HTTP 服务，用通道暂停第二项查询。客户端必须在释放通道之前收到第一项位置正文；第二项未知价有明确说明。运行 go test ./internal/platform/httpserver -run TestVerifiedFactStream -count=1，核对事件顺序而非耗时阈值。
- [x] 在 internal/agent/dialog.go 和 dialog_facts.go 复用 Request.Emit 和有序 Update，按核实的子答案累积 result.text；移除这些路径出口重复发送整段的行为。对可能因最终复核改变的推荐留到核实后发布。React 沿用 progress、text_delta、result 和 done。共享 spec §5 加入一轮两项事实和中断示例。
- [x] 正常流断言拼接正文等于终态，错误时丢弃临时正文；客户端断线和同编号重放读同一终态，慢客户端不影响保存。复跑目标命令及既有消息生命周期测试。

**本轮验证。** TestVerifiedFactStream 在临时 HTTP 端口和可控模型上收到位置增量后修改规格加项或让第二次读取失败，再释放执行。成功时两段拼接与终态、历史、同编号重放一致，失败时只保留失败终态。TestDisconnectDuringExecution 验证断线后执行继续，TestSlowSubscriberStillCommits 验证预览无人消费时仍能保存完整结果。浏览器中的处理过程与错误预览清理留给第 6 项验收。

### 5. 口头选定卡片，保存一次

- [x] 在 dialogue_choice_test.go 增加 TestChooseDisplayedCard。提交“就吃第二个”后核对账号、会话、food_id 与规格；同编号并发、断线后重启重放只生成一条选择。注入终态保存故障，确认没有单边成功。运行 go test ./internal/platform/httpserver -run TestChooseDisplayedCard -count=1。
- [x] 将已解析的选择交给 internal/conversation/finish.go 的终态事务，复用既有选择业务、同编号幂等和撤销语义。更新共享契约，返回已保存选择的标识供客户端撤销；确认已吃及饮食历史属于后续功能，第一阶段不能把选择计入食用统计。
- [x] 复跑目标测试及 choices_test.go 对应测试，验证其他账号无法访问，历史卡片排序变化或菜品下架后仍按所指实体判断。

**本轮验收。** 临时 SQLite 和可控模型通过正式聊天路由选择了历史卡片中的第二个规格。另一账号读取该选择返回 404；撤销后按原消息编号重放仍返回原回执，当前选择保持撤销。测试在真实 HTTP 连接收到 accepted 后断开，在原请求仍处于 pending 时重试，随后重建服务处理器、重开同一临时库并重新登录，读回同一回执，库中只有一条选择。助手正文写入故障时整笔回滚；原规格被移除时返回澄清。React 回执展示及真实模型调用归入第 6 项。

### 6. React 接入与整段验收

- [x] 在 src/services/contracts.test.ts、chat.test.ts 先放入旧结果、新餐厅卡和分段流样例。更新 contracts.ts、chat.ts 与 src/pages/ChatPage.tsx，实现分类预览、完整菜单、显式引用、闭店标识、核实后逐段显示及选择回执。对接已有“我的选择”撤销。更新前端 spec；对“吃过了”按后续真实记录能力安排接入，避免展示无效操作。
- [x] 执行 npm test、npm run typecheck、npm run build。可控延迟下在浏览器观察第一段先于第二次查价完成。错误后预览清除；刷新后的正文、卡片、选择与持久化结果一致。
- [x] 使用真实 DeepSeek、临时 SQLite、独立账号和端口跑设计中的连续对话，另用第二账号核对隔离。记录首个进度、首段正文、最终卡片的实测时间；桌面和手机视口验证卡片顺序与点击指代。区分可控模型、真实供应商、模拟视口和真机证据。
- [x] 最终运行 Go 的 go vet ./...、go test -race -count=1 ./...、go build -o 到临时目录；仓库根运行 python3 scripts/ci/check_docs.py 与 git diff --check。交付记录注明分支、证据、尚未验证项。

**2026-11-25 联调记录。** 后端在 dev/jingxu，前端在 feat/react-web 工作树。Chrome 通过 React 生产构建和本地代理访问独立 Go 服务，使用真实 DeepSeek、合成账号及临时 SQLite。无资料账号登录后可直接发消息。下表是一次完整成功会话的浏览器测量值，单位毫秒，从开始发送计时。

| 用户消息 | 首个 progress | 首个 text_delta | result | 用户看到的结果 |
| --- | ---: | ---: | ---: | --- |
| 突然想吃面 | 15 | 1561 | 1563 | 三张面食卡 |
| 这两家哪家便宜？ | 16 | 1046 | 1048 | 同款标准份牛肉面 10 元和 11 元，相差 1 元 |
| 第二个加蛋多少钱？ | 13 | 1125 | 1127 | 第二张葱油拌面 11 元，加蛋后 13 元 |
| 这餐最多15元，换一家 | 15 | 1564 | 1568 | 更换餐厅，返回两张符合预算的卡 |
| 算了，吃饭吧 | 17 | 1621 | 1621 | 三张饭类卡，第一张是禾香档番茄盖饭 |
| 就吃第一个 | 15 | 1086 | 1086 | 收到选择回执，随后通过页面撤销 |

库中该会话只有一条选择，规格为首张饭类卡 r11-v，已记录撤销。本人可从餐厅卡打开完整菜单，点击具体规格提问；另一账号读该会话历史返回 404。桌面视口 1440×900；390×844 模拟手机视口核对了历史卡序、点击携带的源消息与规格、撤销后刷新及横向溢出。另以浏览器受控 SSE 暂停第二段，实测首段可见、错误时清除预览。未做手机实机测试。

联调时发现三家店的“这两家哪家便宜”澄清会污染选餐状态，已补后端回归并修复。一次多条同名菜的真实调用返回 agent_unavailable，首轮没有生成卡片；这次失败未计算在上表，线上成功率仍待更多样本。旧卡历史价格 P2 按约定延后。两处工作树的改动均待审查提交。
