# 校园用餐 Agent 第一阶段实施计划

按 Superpowers executing-plans 或 subagent-driven-development 逐项执行。设计依据为[第一阶段 spec](../specs/2026-11-24-campus-dining-agent-design.md)。目标是让同一位学生从“突然想吃面”一路问到“就吃第一个”。沿用 React、TypeScript、SSE、Go、tRPC-Agent-Go、DeepSeek 和 SQLite。

## 执行条件与复核重点

已有[多轮对话计划](2026-11-24-multiturn-meal-agent.md)记录了会追问餐次的旧基线。执行前核对实际分支和未提交改动，保证 dialog.go、dialog_facts.go、009 迁移及其测试在所用工作树可用。下列 Go 路径以 hkustgz-mealmate-server 为根，Web 路径以 feat/react-web 的 hkustgz-mealmate-web 为根。各批先补正式入口测试，确认失败原因后实现，再用同一命令复测。已通过的旧行为直接复用。

每轮按登录身份核对归属。价格使用真实规格，按整数分算金额；未知过敏原须说明无法核实。人工复核尤其看五种情况：无资料且未知价、跨店同名加料、混合追问带入新限制、流中途失败、重放写入选择。每项均在下列任务有对应验证。提交按仓库授权。长期画像写入、餐食照片和周总结另期实施。

### 1. 无资料账号也能从一句话开始选餐

- [ ] 在 internal/platform/httpserver/dialogue_test.go 增加 TestCasualMealStart。通过正式登录和聊天入口，固定上海午间时间，夹具含营业中有价面、未知价面、白米饭和打烊面馆。发送“突然想吃面”，断言直接出营业中面食卡、未知价保持 null；打烊项只能带明确状态单列。再问“最多 0 元”，只有确实零元的合格规格可入选。无烧烤时说明暂未收录。
- [ ] 运行 go test ./internal/platform/httpserver -run TestCasualMealStart -count=1，记录失败断言。修改 internal/agent/dialog_context.go、menu_turn.go 和 internal/menu/search.go，复用校园时间及已有硬约束检查，区分无上限与零元。资料空缺允许推荐，已有或待核实忌口仍生效。保留公开 foods 搜索的必填预算。同步共享 spec §1、§4 与后端需求。
- [ ] 用同一路由测试“帮我准备面试”与“明天面试，中午想吃面”。前者简短带回用餐并保持数据库状态，后者查菜单。复跑上述命令及 go test ./internal/menu ./internal/agent。

### 2. 餐厅、菜品与完整菜单可按实体读取

- [ ] 新增 TestRestaurantMenuFacts 到 internal/platform/httpserver/dialogue_test.go。两店各含同名菜；查兰州拉面只列本店，判定营业覆盖明确休息日、闭店、时段未知。检查分类概览和完整菜单集合、无图、未知价、大菜单与合法空菜单。执行 go test ./internal/platform/httpserver -run TestRestaurantMenuFacts。
- [ ] 在 internal/menu/catalog.go、hours.go 和 internal/agent/dialog_facts.go 扩展查询。根据门店稳定 ID 返回当日营业依据和分类；店名有歧义时提供可区分的店供选择。复用详情的规格 ID 与来源。共享 spec §5 先定义向后兼容的餐厅卡列表、闭店备选的状态标识及完整菜单读取契约，写入输入、空值、分页或完整返回边界、错误和响应样例。保留旧菜品 cards 的解析方式。
- [ ] 在共享契约约定可选卡片引用，至少标识来源消息、餐厅及可选菜品和规格。服务端验证来源归属及实体对应关系；旧客户端纯文本可继续提问。用另一账号或会话的引用复跑路由测试，验证隔离。对销量、便携、口味问题只声明有依据的事实，缺销量时给个性化建议。

### 3. 多问题查证、改单、换店和推荐排序

- [ ] 在 dialogue_test.go 增加 TestMealFollowupScope，在 next_batch_test.go 增加 TestChangeRestaurant。测试模型顺序与库顺序相反、两家有同名加蛋但仅一处明确适用、14 元加 2 元超过 15 元、两店同规格比价与不可比时列范围。单纯问价保留原预算；同句另设 10 元或说“别放花生”，必须影响下次换批。运行 go test ./internal/platform/httpserver -run 'TestMealFollowupScope|TestChangeRestaurant'。
- [ ] 在 internal/agent/dialog.go、dialog_facts.go、dialog_context.go、next_batch.go 和 internal/conversation/meal_search.go 复用历史排序、已展示集合和已核实条件。让同轮工具能分别查位置和加项；每个金额绑定适用的菜品与规格。显式焦点排除一家，未指定时排除刚展示的所有店；同款用尽再说明相近替代。重新登录后复测引用与换店。
- [ ] 同餐换面为饭保留限制；开始新餐重置旧预算，新会话确认所指后才能继承本人的旧餐。加测试覆盖喜欢的菜优先、随便推荐兼顾多样、单餐和组合总价、多人总额、超预算备选标差价、单点主食过滤。复跑目标用例及既有过敏保证与最终复核测试。

### 4. 已核实的正文按段发布

- [ ] 在 internal/platform/httpserver/lifecycle_test.go 添加 TestVerifiedFactStream。开临时 HTTP 服务，用通道暂停第二项查询。客户端必须在释放通道之前收到第一项位置正文；第二项未知价有明确说明。运行 go test ./internal/platform/httpserver -run TestVerifiedFactStream -count=1，核对事件顺序而非耗时阈值。
- [ ] 在 internal/agent/dialog.go 和 dialog_facts.go 复用 Request.Emit 和有序 Update，按核实的子答案累积 result.text；移除这些路径出口重复发送整段的行为。对可能因最终复核改变的推荐留到核实后发布。React 沿用 progress、text_delta、result 和 done。共享 spec §5 加入一轮两项事实和中断示例。
- [ ] 正常流断言拼接正文等于终态，错误时丢弃临时正文；客户端断线和同编号重放读同一终态，慢客户端不影响保存。复跑目标命令及既有消息生命周期测试。

### 5. 口头选定卡片，保存一次

- [ ] 在 dialogue_test.go 增加 TestChooseDisplayedCard。提交“就吃第二个”后核对账号、会话、food_id 与规格；同编号并发、断线后重启重放只生成一条选择。注入终态保存故障，确认没有单边成功。运行 go test ./internal/platform/httpserver -run TestChooseDisplayedCard -count=1。
- [ ] 将已解析的选择交给 internal/conversation/finish.go 的终态事务，复用既有选择业务、同编号幂等和撤销语义。更新共享契约，返回已保存选择的标识供客户端撤销；确认已吃及饮食历史属于后续功能，第一阶段不能把选择计入食用统计。
- [ ] 复跑目标测试及 choices_test.go 对应测试，验证其他账号无法访问，历史卡片排序变化或菜品下架后仍按所指实体判断。

### 6. React 接入与整段验收

- [ ] 在 src/services/contracts.test.ts、chat.test.ts 先放入旧结果、新餐厅卡和分段流样例。更新 contracts.ts、chat.ts 与 src/pages/ChatPage.tsx，实现分类预览、完整菜单、显式引用、闭店标识、核实后逐段显示及选择回执。对接已有“我的选择”撤销。更新前端 spec；对“吃过了”按后续真实记录能力安排接入，避免展示无效操作。
- [ ] 执行 npm test、npm run typecheck、npm run build。可控延迟下在浏览器观察第一段先于第二次查价完成。错误后预览清除；刷新后的正文、卡片、选择与持久化结果一致。
- [ ] 使用真实 DeepSeek、临时 SQLite、独立账号和端口跑设计中的连续对话，另用第二账号核对隔离。记录首个进度、首段正文、最终卡片的实测时间；桌面和手机视口验证卡片顺序与点击指代。区分可控模型、真实供应商、模拟视口和真机证据。
- [ ] 最终运行 Go 的 go vet ./...、go test -race -count=1 ./...、go build -o 到临时目录；仓库根运行 python3 scripts/ci/check_docs.py 与 git diff --check。交付记录注明分支、证据、尚未验证项。
