# MealMate V2 · Slice 3 NLU 整改 GREEN 计划

2026-12-01 · RED 评审稿。以下是供负责人批准的内部契约草案。RED 执行证据与既有真实模型验收分别保存。

目标是让 Go 确定性执行已提取的条件，让未核实的条件停在受控澄清。沿用 tRPC-Agent-Go v1.11.2 的单 Runner、单 Run，Catalog 只读，Runtime 负责提交，RecommendationResult 继续作为结果来源。本计划以现有工具契约、已签收的 Task 3.3 和新增正式 HTTP RED 测试为依据。

## 真实轨迹与责任边界

| 问题 | 实际证据 | 责任 |
| --- | --- | --- |
| 猪肉排除未进入 Go | `RIJCRTFFAASMCGICWISPI64TYC` 用鸡肉关键词返回菜品并提交 `recommend`。重复三次。 | NLU 要提取独立的硬排除。Go 要保留已声明的排除，目录证据不足则拒绝发布。 |
| 预算计算由模型代办 | `LCYWEE43HFQWOKHFWXSOQYRQZ2` 以 1800 分覆盖 1500 分，发 18 元卡。`PYTLPQKWINW2EA7R2SBQB2E2F6` 一类样本的冲突也被模型覆盖成 1800 分。 | NLU 提取相对操作与上界。Go 读基数、计算和判冲突，拒绝从本轮暂存或一次性筛选中取基数。 |
| 缺基数和严格小于 | `F542374H2ZWATQAYNA3ATI5275` 缺基数仍保存 1800 分。`OBSRWOTPYKFEPJ4FCUDHWJHRAJ` 把「不到15块」写成 1500 分。 | NLU 提取比较符和金额。Go 处理缺基数、分单位边界及空值。 |
| 软偏好影响硬筛选 | `TBT2SFBKRJXDJLTKXGE7LJFIXB` 先把 `q=清淡` 写入，再作出正确澄清。`BZAWEWRA2NN7JHDHJA5BRVJE3D` 无换批授权仍排除唯一合格菜。 | NLU 声明条件强度和动作。Go 校验允许产生的状态变化，把未知作为偏好证据缺口。 |
| 空集的作用域错误 | `NJH7Z6OWBEMCBF5PEFXNGN5TFL` 使用菜名关键词「沙县小吃」。`4NYQ4KVOYJMTI2L3A2EL3J2Y75` 使用未知餐厅 ID 并取得空集。 | NLU 选择正确工具和实体。Go 校验模型已提供的范围，未知实体不能形成 `empty`。 |
| 原卡事实与发布 | 使用正确的历史源卡时，E02 对比顺序正确，NLU15 查价后预算不变。E04 实际询的是牛肉刀削面 13 元，先前文档误写为热干面 12 元。 | 保留原三层实体及 source_message_id 校验。所有发布仍经过 Finalizer 和 Runtime。 |

Go 能挡住缺少声明、已声明条件丢失、错误金额运算、非法状态更改和错误查询范围。**单个模型漏掉了用户的一项条件，却给出一份格式完整的声明时，Go 无法从声明和引文证明条件齐全。** 引文只证明所声明的内容来源。受控测试只验收服务器这些可以判定的行为。真实 NLU 回归继续用同一批自然表达和零红线门槛。若要承诺自由文本里的硬条件都受到确定性核验，需要另行批准独立的权威输入，例如用户确认的结构化硬条件。

## 最小内部工具契约

### 1. 当前输入声明与执行边界

在现有搜索调用上增加可绑定的 `intent`，由同一 Agent 在本轮第一次需要决策的查询时提交。一次性只读的餐厅名称解析可以先用 `search_restaurants` 的 `discover`。对推荐及其搜索空结论，新生产配置要求先有当前输入版本的声明，惯用用户原话或历史卡本身不充当声明。正路线仍可以用现有 `finish clarify` 直接提交一个合约允许的安全问题。

```json
{
  "purpose": "recommend",
  "intent": {
    "kind": "recommend",
    "source_input_seq": 1,
    "clauses": [
      {"kind":"include_ingredient","value":"肉","strength":"soft","quote":"想吃肉"},
      {"kind":"exclude_ingredient","value":"猪肉","strength":"hard","quote":"不要猪肉"}
    ]
  }
}
```

- `intent.kind` 区分 `recommend` 和 `fact`。Go 按 Run 和已接收的当前输入版本绑定一次，使用 `source_input_seq` 与该输入中的唯一精确引文。拒绝非规范、重复或未知字段、错版本、空引文、无出处和歧义引文。历史的有效条件从服务器上下文继承。追加输入时重新绑定当前输入版本。
- `clauses` 是闭合的结构化条件。首批包含食材包含与排除、口味、烹饪方式、餐食类型、偏好健康、指定餐厅。允许的原有操作继续由既有 `changes[]` 执行。持久 `q` 需要明确的菜名检索授权。换批与排除餐厅各使用自己明确的动作授权，沿用服务端派生对象。普通软偏好不会授权这些操作。
- 当前版本缺少声明时，直接查餐和发布正式推荐、替代或空集受 `input_assessment_required` 约束。成功校验的声明绑定声明摘要、当前输入版本与后续 Observation。在相同版本的分页和再次搜索中可省略声明并沿用。重复传同一声明不会重复执行预算操作。已绑定约束不会因 `q` 清空、换工具、换查询目的或更换最终结果类型而消失。
- 保留已核实的独立事实查询和旧历史回放。明确的历史卡片读路径仍核对同 owner、会话、source_message_id、餐厅、商品和规格。事实观察没有授权生成推荐。运行中的餐食请求含有未解硬条件时，禁止以 `search`、`detail`、`compare` 或 `no_results` 换种形式发布本餐结果。
- 合法声明含未核实的硬条件时，可在当前 live Run 记下结构化待澄清条件。工具返回 `not_executed` 和现有允许的澄清 code，例如 `ingredients_unverified`，没有 Observation、卡片、条件版本或预算写入。后续 `finish` 只接受与该待澄清状态匹配的既有 `dialogue`，正文仍由 Go 生成。一个问题可只询问一类缺口，其他已识别硬条件仍保留。
- 为使已成功提交澄清后的续接可靠，拟在同一次 Runtime 提交里在现有条件 JSON 加一个私有 `pending_intent` 字段。它单独记录待确认硬条件及来源，不作为对话确认预算或查询筛选的一部分，也不新建迁移。失败、取消、拒绝本身不会写入这项状态。历史 JSON 缺字段时按空处理。已提交澄清之后，下一轮省略条件的继续请求保留该限制。只有收到有出处的明确变更或确认才可解除。需保留一次性事实查询的可用性。
- 本轮不改已签收的 `finish` wire、严格顶层解析、旧 `issue` 或结果摘要格式。Finalizer 读取服务端绑定的待解决条件。提交成功和已有读回保持原有接口。既有受控用例沿用原断言，GREEN 在测试夹具内适配新增内部工具参数。新生产入口由服务器统一开启声明门槛，模型无权选旧模式。

### 2. 预算运算

`intent.budget` 只携带操作符和操作数。相对预算示例为 `{"op":"raise","delta_fen":200,"ceiling_fen":1800,"quote":"预算可以提高两块，但不要超过18块。"}`。金额单位为整数分。单一输入版本最多派生一次预算授权，同一 SDK Call ID 的回执和重复提议沿用确定结果。

| 意图操作 | Go 规则 |
| --- | --- |
| `lte` 与 `amount_fen` | 包含边界，例如 1500 分。 |
| `lt` 与 `amount_fen` | 最高匹配金额是 amount−1，例如 1499 分。严格上界无非负解时澄清，不合成负数。 |
| `raise` 与 `delta_fen`，可选 `ceiling_fen` | 使用进入该操作前的已确认状态。对正增量校验溢出。缺基数返回 `budget_base_missing`，上界不高于原上限时返回 `budget_conflict`。其余使用基数加增量，并在上界处封顶。 |
| `keep` 或省略预算操作 | 延用现值。`keep` 有可追溯的明确来源时，可确认保留旧预算。有先前未解决的硬条件时仍保留该条件。询价不得产生预算状态改变。 |

仅为本次事实询价的筛选不影响基数。新生产工具链里的旧数值 `changes.max_price_fen=set` 不能绕过声明或覆盖已绑定操作。合格的绝对降预算使用明确的 `lte` 或 `lt`，已提交状态由 Go 生成既有 `max_price_fen` 字段和审计。冲突或缺基数时整组变更不得部分应用，用户确认前不能把冲突一侧当成默认预算。

### 3. 偏好和餐厅范围

- 清淡、希望有汤、喜欢米饭等软偏好只影响可证明的排序。证据不足而有独立的可执行条件时，保留所有合格候选，向模型返回 `preference_evidence_unknown`，Go 在已提交的正文提示暂无法核实。健康是唯一且含义未定的目标时用 `preference_needs_detail`。独立表达「不要面食」是硬条件，只有可核实的类别证据能支持，现目录对混合类别无法判断时澄清。
- 通过临时关键词检索真实菜名或已收录别名。持久化 `q` 或排除列表需要对应明确动作。若只有软偏好却提议改变持久状态，返回 `condition_not_authorized`，无候选和无状态写入。下一次守约查询可在同一 Run 正常执行。
- 按 Catalog 核对 `filter.restaurant_id`、持久变更、显式 ID 列表和菜单直传 ID。无效 ID 返回 `not_executed/invalid_restaurant_id`。借用下一轮的空回执没有作用。菜品关键词等于规范化的已知餐厅名称且缺少已验证菜名实体时，返回 `restaurant_scope_required`，让模型走查店再查菜。这个校验比对 Catalog 值，不重释用户原文。
- 指定餐厅的 `restaurant` 硬子句用同一输入的名称引文和 Go 验证的 ID。已绑定店与合法但不同的临时或持久 ID 冲突时用已有 `entity_conflict`。最终 `no_results` 只能引用同样输入、约束、Catalog 和规范餐厅范围的真实 `empty`。同名菜与历史店继续按实体绑定。

## 实施顺序与预计影响文件

| 顺序 | GREEN 工作 | 预计位置 | 验收入口 |
| --- | --- | --- | --- |
| 1 | 接收严格声明，绑定当前输入、证据与作用域。先明确兼容 Fixture 的适配方式并保留既有断言。 | `internal/v2/runs/catalog_queries.go`、`catalog_tool_contract.go`、新增小型 `catalog_intent.go`、`catalog_registration.go`、`live` 所属文件及必要夹具胶水 | 缺声明、已声明硬条件、跨调用保留。保留旧 `issue`、旧回放和 P2 Closure。 |
| 2 | 检查预算授权与计算，封装重放，原子保存，匹配现有澄清。 | `catalog_constraints.go`、`catalog_context.go`、`catalog_finish.go`、`catalog_results.go` | 1499/1500、1700/1701、1800/1801 实际候选、缺基数和冲突不写预算、后续继承。 |
| 3 | 核对 Catalog 餐厅身份和空集作用域。保留软偏好与实际查菜筛选的边界。 | `catalog_queries.go`、`catalog_search.go`、`catalog_finish.go`、`catalog_results.go`，需要时优先复用 `internal/v2/catalog/query.go` 的查询 | 沙县 5 分真空集、错误作用域的同 Run 纠正、唯一候选未被软偏好移除、历史绑定。 |
| 4 | 更新内部工具描述、预算比较示例及规范。迁移旧受控模型脚本到同一服务端合约，维持签收记录。 | `catalog_registration.go`、`docs/v2/P3.2A-Catalog-Agent-Tools-Contract.md`、V2 测试和验收记录 | 新 RED 全绿，原 24 项和五组保护、P2 Closure、正式路由、V2 全量竞态与独立复审。 |

GREEN 后按已有授权顺序回归。执行新增定向 RED 套件、原有 V2 全量竞态、Go 全量、vet、两个入口构建及文档/摘要检查。独立复审确认一个 Run、版本和回执幂等、相同范围、失败前无业务产物和保护资产未变。新增合约激活后，待另行授权以真实 DeepSeek 重跑首轮及重点样本，应独立报告初始漏提取和 Go 拒绝。验收需要可核实硬条件、授权和结果发布零违规。
