# MealMate V2 Web · 适配器契约与后端对接要求

`web-v2/` 已接入 Backend V2 本地 Catalog 会话和 Run API。端点及请求字段以 Backend V2 技术设计和共享 Spec 为准。本文也保留演示适配器的领域契约和后续接入项。

## 已接入的 HTTP 协议

- `GET/POST /api/v2/conversations` 列出或创建会话。`GET /api/v2/conversations/{id}` 读取摘要，`/messages` 读取有序历史。服务未提供时间字段，UI 省略相应时间。
- `POST /api/v2/conversations/{id}/runs` 使用 `{client_message_id,text}` 受理一轮。`GET /api/v2/runs/{id}/events` 订阅 SSE。结果事件包含结构化卡片与持久化助手消息编号。适配器校验帧编号、Run 和会话归属，并以编号去重。
- 重连时携带 `Last-Event-ID`，可用 Run 快照和历史恢复服务端已提交的结果。提交响应丢失时通过 `/conversations/{id}/requests/{client_message_id}` 查询原编号。未确认编号与正文保存在当前浏览器标签页，以便刷新后恢复查询或手动按原编号重试。
- `POST /api/v2/runs/{id}/cancel` 发出停止请求。停止订阅不会中止服务端 Run。
- 结果适配器共用同一转换函数处理 SSE 顶层结果，以及快照和历史中的 `recommendation_result`。列表成交价从整数分换算为元，缺失或未确定成交价显示为未知。备选与符合条件的菜品分别展示。

## 1. 边界

界面只依赖一个接口 `MealMateAdapter`，定义在 [src/adapters/types.ts](../src/adapters/types.ts)：

| 部分 | 用途 | 当前实现 |
| --- | --- | --- |
| `agent` | 会话列表、读取会话、新建、删除、发送消息（流式事件）、取消运行 | 演示实现 [demo/agent.ts](../src/adapters/demo/agent.ts)，HTTP 会话和 Run 实现 [http/v2Agent.ts](../src/adapters/http/v2Agent.ts) |
| `catalog` | 餐厅/菜品检索（游标分页）、餐厅详情、分页菜单、菜品详情。**不得调用 LLM** | 演示实现 [demo/catalog.ts](../src/adapters/demo/catalog.ts)，HTTP 实现 [http/catalog.ts](../src/adapters/http/catalog.ts)（Phase 3 Catalog） |
| `profile` | 账号、口味偏好、忌口、界面语言 | 演示实现 [src/adapters/demo/index.ts](../src/adapters/demo/index.ts) |

适配器由 [src/app/App.tsx](../src/app/App.tsx) 的 `createAdapter` 选择：

- 默认使用 `demo`。全部数据为虚构示例，界面显示「演示」标记。
- 设置 `VITE_MEALMATE_ADAPTER=http` 后使用 [HTTP 适配器](../src/adapters/http/index.ts)。启动和代理配置见 [README](../README.md)。

## 2. 领域类型

完整定义见 [src/contracts/domain.ts](../src/contracts/domain.ts) 和 [src/contracts/agent.ts](../src/contracts/agent.ts)。要点：

- 未知值一律为 `null`：价格、区域、地址、营业时间、规格名都可能为 `null`。界面显示为「未知 / 未收录」。
- `priceYuan: null` 不能显示为 0，也不能满足任何预算条件。
- `MatchInfo.status` 取值为 `met`、`unknown` 或 `unmet`。数据无法证明的条件（例如“未标注辣度”）必须用 `unknown`，不能写成 `met`。
- 每条记录都有 `demo` 字段。真实适配器必须填 `false`。
- `ResultBlock` 是消息流中的结果块，共四种：
  - `dishes`：一批菜品推荐卡，带批次号；
  - `restaurants`：餐厅推荐列表；
  - `comparison`：结构化对比；
  - `notice`：提示或警告。

  所有结果都在消息流里展示，没有独立的结果面板。

一条菜品推荐示例：

```json
{
  "dish": {
    "id": "d-beef-noodle",
    "name": "红烧牛肉面",
    "restaurantId": "r-noodle",
    "restaurantName": "面面俱到 · 手工面",
    "area": "北区食堂 1F",
    "category": "汤面",
    "imageUrl": null,
    "tags": ["牛肉", "汤面", "微辣"],
    "demo": true
  },
  "variant": { "id": "d-beef-noodle-v1", "name": "小份", "priceYuan": 16 },
  "reason": "大块牛腱，清汤红油可选。",
  "matches": [
    { "label": "¥20 以内", "status": "met" },
    { "label": "营业状态未知", "status": "unknown" }
  ]
}
```

一张对比表示例：`rows[].values` 与 `subjects` 一一对应；`best` 是该行占优的列，`pick` 是建议的列。

```json
{
  "title": "红烧牛肉面 vs 番茄鸡蛋面",
  "subjects": [
    { "ref": { "kind": "dish", "id": "d-beef-noodle", "name": "红烧牛肉面", "restaurantId": "r-noodle" }, "label": "红烧牛肉面", "sublabel": "面面俱到 · 手工面" },
    { "ref": { "kind": "dish", "id": "d-tomato-noodle", "name": "番茄鸡蛋面", "restaurantId": "r-noodle" }, "label": "番茄鸡蛋面", "sublabel": "面面俱到 · 手工面" }
  ],
  "rows": [
    { "label": "最低价", "values": ["¥16.00", "¥13.00"], "best": 1, "differs": true },
    { "label": "营业状态", "values": ["营业中", "营业中"], "best": null, "differs": false }
  ],
  "summary": "按你的条件（¥15 以内），更建议「番茄鸡蛋面」：最低 ¥13。",
  "pick": 1
}
```

## 3. 运行事件流（mock 契约）

`agent.sendMessage(input, onEvent, signal)` 依次推送 `RunEvent`，在终态事件之后 resolve：

| 事件 | 含义 | 界面表现 |
| --- | --- | --- |
| `run.accepted` | 服务端已受理，给出 `runId`、用户消息与助手消息编号 | 进度块出现 |
| `run.stage` | 面向用户的阶段：`understanding`、`searching`、`checking`、`composing` | 四步进度条 |
| `tool.started` / `tool.finished` | 安全的工具摘要，例如「检索校园菜单 · 23 道候选」 | 进度块中的步骤列表 |
| `text.delta` | 正文增量 | 逐段显示正文 |
| `block` | 一个结果块 | 卡片、列表、对比表或提示 |
| `conditions` | 本轮完成后生效的条件 | 页头条件栏 |
| `suggestions` | 建议的追问 | 「接着问」按钮 |
| `title` | 会话标题 | 侧栏与页头 |
| `run.completed` / `run.failed` / `run.cancelled` | 终态 | 进度折叠；失败显示原因与重试；取消显示「已停止」 |

约束：

- 不展示模型的推理过程，也不展示原始工具回执。`tool.*` 只能携带可公开的摘要文字。
- 终态之后到达的事件会被忽略。见 [src/state/runEvents.ts](../src/state/runEvents.ts)。
- 订阅中断不等于运行失败。`signal` 中止只停止订阅；流没有收到终态就结束时，界面标记为 `interrupted`（结果未知），并提供「重新发送」，不会把它当作失败。
- 只有 `run.completed` 前的 `conditions` 会更新页头条件。被取消或失败的运行不改变条件。
- 「重新发送」使用新的 `clientMessageId`，并带上原文和原附带实体。

## 4. 后续对接项

V1 兼容映射见 [legacy.ts](../src/adapters/http/legacy.ts)。下面列出完整工作区还需要的能力。

| 编号 | 需要的能力 | 前端用途 | 现状 |
| --- | --- | --- | --- |
| B1 | 结构化阶段：`progress` 带 `stage`（四个枚举值之一）和可选的工具摘要 `{id, label, status, detail}` | 四步进度和步骤列表 | V1 的 `progress` 只有一段自由文本，暂时映射为一条步骤 |
| B2 | 取消运行的接口，按 `request_id` 幂等 | 「停止」按钮 | 本地 V2 Run 接口已提供并接入 |
| B3 | `result` 内的结构化块：餐厅推荐（地址、营业时间、代表菜）、对比表（`rows`、`best`、`pick`、`summary`）、`MatchInfo` | 餐厅列表、对比表、匹配标签 | V1 只有 `cards`、`alternatives`、`restaurant_cards` 和 `warnings` |
| B4 | 生效条件快照（餐次、预算、口味、忌口、区域），以及本轮是否修改了条件 | 页头条件栏 | 未提供 |
| B5 | 消息可附带多个实体引用（餐厅或菜品） | 上下文 chip、从详情页「加入对话」 | V1 只有单个 `card_ref`，且必须指向历史助手消息中的卡片 |
| B6 | 会话标题和最后一条摘要 | 侧栏「最近对话」 | 本地 V2 提供标题，最后一条摘要尚待接入 |
| B7 | 删除会话 | 资料页对话记录 | 本地 HTTP 模式未接入 |
| B8 | Explore 检索：按关键词、分类、区域、营业状态查餐厅；按关键词、分类、价格上限查菜品。全部不经过 LLM | Explore 页面 | **Phase 3 已提供并接入**，见第 6 节。没有分类/区域列表接口，界面按第 6 节处理 |
| B9 | 餐厅详情：地址、营业时间、简介、价格区间 | 餐厅详情页 | **Phase 3 已提供并接入**：地址、校内外范围、菜品数、收录的每周时段、分页菜单。没有简介和价格区间，界面不显示这两项 |
| B10 | 账号显示名和界面语言的存储 | 资料页 | V1 资料只有偏好和忌口 |

新增字段应先同步共享 Spec 和 `src/contracts/`。本地开发代理只服务回环地址。生产账号、登录与身份隔离仍待接入。

## 5. 演示适配器的边界

- 演示助手 [src/adapters/demo/script.ts](../src/adapters/demo/script.ts) 按关键词生成脚本，不是 AI，也不代表 Backend V2 的行为。
- 关键词与对应场景：
  - 「比较」「对比」：对比表；
  - 「换一批」：新一批，排除已展示过的菜；
  - 「哪家」「店」：餐厅列表；
  - 「模拟失败」：失败状态；
  - 只附带一道菜：对这道菜的说明；
  - 其他：推荐菜品。
- 设置预算后，价格未知的菜不会进入预算内结果；已打烊的餐厅不推荐；数据无法证明的口味条件标为「未确认」。
- 演示会话保存在浏览器 `localStorage`（`mealmate.v2.demo.*`），只在本机可见，清除站点数据即重置。

## 6. Backend V2 Catalog（Phase 3）对接

依据后端交付的 Phase 3 API Contract 和响应 JSON Schema（不在本仓库，由后端维护）。实现见 [src/adapters/http/catalog.ts](../src/adapters/http/catalog.ts)，测试见 [catalog.test.ts](../src/adapters/http/catalog.test.ts)。只用公开只读 `GET /api/v2/catalog/...`，不需要会话，也不调用模型。

### 6.1 发现（已接入）

| 界面 | 请求 | 说明 |
| --- | --- | --- |
| 餐厅搜索框 | `q` | 只匹配餐厅名称 |
| 位置下拉 | `area=on_campus\|off_campus\|unknown` | 校内含明确标注的校内宿舍区；未标注为 `unknown` |
| 「只看按收录时段营业的」 | `at` + `open_status=open` | `at` 在每次查询开始时固定，翻页沿用同一个值；状态来自收录的每周时段，不是实时营业 |
| 餐厅页 URL 的 `category` | `menu_category` | 精确匹配菜单里的原始分类；Catalog 没有餐厅分类 |
| 菜品搜索框 | `q` | 匹配菜名或别名 |
| 菜品分类 | `category` | 精确匹配原始分类 |
| 价格上限 | `max_price_fen` | 元 × 100 取整；价格未知、起价和参考价不满足上限 |

- 适配器接口改为游标分页：`searchRestaurants(query, cursor)`、`searchDishes(query, cursor)` 返回 `{items, nextCursor, total, snapshot}`。演示适配器用同样的形状（偏移量游标、每页 20 条）。
- 下一页使用同一组参数，加上上一页返回的 `next_cursor`。`next_cursor: null` 表示到底。
- 返回 `invalid_cursor`，或两页的 `catalog_sha256` 不一致时，从第一页重新加载一次；如果仍然失败，显示错误。按 `restaurant_id` 或 `food_id` 去重。
- 修改筛选条件后，从第一页开始重新加载。旧查询晚到的响应会被丢弃。
- 后端没有分类/区域的列表接口，所以 `CatalogAdapter.listCategories` 是可选方法。HTTP 模式下不显示分类快捷入口；URL 里带的分类仍会作为一个可移除的筛选显示。
- 价格：分转为元，0 保持为 0，`null` 显示为未知。`price_basis` 为 `starting_at` 时显示「¥x 起」，为 `reference` 时显示「参考价 ¥x」。有价格但没有 basis 的规格按参考价处理。列表上的摘要价格使用 `price_fen`、`price_basis`、`price_variant_id` 这一组值。
- 库存：Catalog 不核实库存，规格的 `available` 为 `null`（未核实），界面不显示为「供应中」。
- 图片：只加载绝对 HTTP(S) 地址，或者形如 `/api/v2/catalog/dishes/{id}/image` 的同源路径；加载失败时显示占位图。
- 错误：`404` 对应 `NotFoundError`；`invalid_cursor` 对应 `InvalidCursorError`；`catalog_unavailable`（503）显示可重试的提示；`invalid_input` 提示调整筛选条件。

本地联调：`VITE_MEALMATE_ADAPTER=http`、`MEALMATE_V2_PROXY_TARGET=http://127.0.0.1:8093`、`MEALMATE_V2_DEV_TOKEN=<与后端 MEALMATE_DEV_TOKEN 相同>`，然后执行 `npm run dev -- --port <空闲端口>`。Catalog 接口本身不需要令牌，令牌只供会话接口使用，并且只保存在 Vite 代理进程里。

### 6.2 餐厅详情与菜单（已接入）

- `getRestaurant(id, at)` 调用 `GET /api/v2/catalog/restaurants/{id}?at=…`；`getMenu(id, cursor)` 调用 `GET /api/v2/catalog/restaurants/{id}/menu`。两者在页面打开时并行请求。`at` 在打开页面时固定。ID 按一个路径段做百分号编码。
- 营业时间只展示 `parse_status: "parsed"`、星期为 1–7、开始与结束分钟都有值且不相等的行，例如「每天 08:00–21:00」；`closed_weekdays` 显示为「周三休息」。状态文字是「按收录时段营业/休息」，不表示实时营业。见 [src/features/schedule.ts](../src/features/schedule.ts)。
- 菜单分页按菜品计数，界面显示「已显示 n / total」和「加载更多」。按原始分类分组，`null` 分类显示为「未分类」。没有有效规格的菜显示「价格未知」。
- 餐厅返回 404 时显示「找不到这条记录」。菜单加载失败只影响菜单区域，可以单独重试。

### 6.3 菜品详情（已接入）

- `getDish(id)` 用精确的 `food_id` 调用 `GET /api/v2/catalog/dishes/{food_id}`，再用返回的 `restaurant_id` 读取所属餐厅（带 `at`），用来显示地址和营业时间。餐厅读取失败不影响菜品显示；菜品返回 404（不存在、已下架、待审核或所属餐厅已停用）时显示「找不到这条记录」。
- 规格表逐行显示每个规格自己的 `variant_label`、`price_fen`、`price_basis`。Catalog 不核实库存，所以 HTTP 模式不显示「供应」列，改为显示说明。
- 顶部价格：路由带 `?variant={variant_id}` 且这个规格仍在当前详情中时，显示该规格的价格并高亮该行；否则使用摘要价格（`price_fen`、`price_basis`、`price_variant_id`）。规格已经不存在时不预选，也不报错。「加入对话」会带上已选规格的 `variantId`。
- `menu_labels`：`recorded` 显示原值，`unknown` 显示「未收录」，`not_applicable` 显示「不适用」。主要食材附带说明：没有记录不代表不含某种食材或过敏原。
- 聊天历史中的卡片保持发布时的内容，不会用目录详情覆盖。HTTP 模式下聊天卡片暂时没有链接到详情页；要链接时使用 `#/dishes/{food_id}?variant={variant_id}`。

### 6.4 未接入或未验证

- 没有分类、区域、菜系的列表接口：HTTP 模式不显示分类快捷入口，也没有菜系筛选和 `location` 地址文本筛选的界面。
- 没有餐厅简介和价格区间；`meal_role`、`item_type`、`serving_scope` 不展示。
- 以上行为只在单元测试和按契约编写的本地桩服务中验证过；还需要在本机连接真实的 Phase 3 服务（8093）验收。
