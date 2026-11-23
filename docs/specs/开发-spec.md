# MealMate 首版开发 Spec

更新于 2026-11-20。状态：范围、分工和交互方式已确认；本文具体路径、字段及协议细节为首版建议，待审阅冻结。

本文是新仓库的开发设计入口。当前人员职责见 [开发分工](../开发分工.md)。具体接口字段为待审阅草案；已确认的产品规则如下。

## 1. 目标和方案

跑通用户维护资料、发送请求、Agent 查询真实菜单、程序核对、展示推荐、追问和反馈的完整链路。合格结果最多三个，不足时返回实际数量。

方案选择：普通业务 HTTP JSON；对话通过 SSE 展示可折叠的过程摘要与增量正文，最终结果包含完整正文和卡片。负责人已确认该交互方式。浏览器端按 §5.2 验收流式传输。

过程摘要来自实际执行的动作。推荐相关正文在事实及硬条件核对后开始输出；摘要与正文分区展示。Agent 自主工具循环、单 Go 服务、SQLite 与 React Web 路线沿用已有决定。

## 2. 已确认的产品规则与责任

- 面向港科广学生，仅覆盖校内早餐、午餐和晚餐。
- 用户主动填写自然语言喜好和忌口；对话不自动改写长期资料。当前要求优先于长期软喜好，与长期忌口冲突时先确认。
- 单餐推荐按菜单分类排除“加面”“加料”“另加类”，并按完整菜名排除单点主食“白米饭”“原盅蒸饭”“火山岩石板米饭”“米饭”“白饭”。两项规则均用于选菜和出卡复核。炒饭、盖饭及带配菜的蒸饭仍可推荐。菜单搜索和菜品详情继续提供上述单点主食和加点项。[北方家宴「火山岩石板米饭」商品图](https://wcp.wuuxiang.com/itemimg/238866/245148/338387140251513040.jpg?i=1781777855993&x-oss-process=image/resize,w_800/format,webp)
- 忌口使用离线 LLM 的含/不含/不确定判定；含、不确定及缺失判定均排除。推断不构成过敏安全保证，未识别项不得丢弃。
- 喜欢提高具体菜品的优先考虑，不喜欢排除该菜，均可撤销；就吃这个记录选择，不等同于喜欢。
- 价格、规格、餐厅和营业信息来自知识库；外部资料不能把本店未知忌口改成不含。
- 热量仅在有来源、单位和份量依据时提供估算；未知份量不能直接换算整份。
- 本地查询采用菜名、别名和标签；菜品及规格编号保持稳定，下架保留历史引用。
- DeepSeek Search/Fetch 经 MCP 适配器接入；两个领域 Skill 为个性化推荐、菜品知识与热量参考。具体适配器与模型 ID 待验证。
- 当前范围不包含课表、路线、支付、实时排队、售罄保证。主动推荐、多日规划、身体状态为后续扩展意向。
- 系统评测比较相同菜单、模型和工具下的自主 Agent 与固定流程，记录成功率、约束遵守、理由依据、延迟与成本。

### 人员责任

- Jingxu：页面设计、推荐工具、硬条件核对、Agent、多轮语义状态、MCP 和 Skills。
- DSH 负责 React Web 实现、前端测试与浏览器联调，Jingxu 负责交互设计验收。
- Rihan：用户识别、资料、会话与消息管理、反馈持久化；菜单清洗与导入脚本、稳定编号、离线管道、标签与忌口三态处理及质量报告生成；与推荐核心对接。
- Baiyi：菜单采集补充、Excel 填写、来源与缺失项核对、标签和忌口判定的人工抽查及问题记录；不承担代码开发。
- 业务消息和框架会话状态采用共同标识、单一有效历史；谁写消息、何时提交 Agent 状态应在实施计划明确，禁止两处独立追加导致重复。
- 部署和集成共同负责。M1/M2/M3 是技术模块，不等同于人员。

## 3. 通用接口约定（建议）

### 已确认的工程结构

一个 Git 仓库中包含 `hkustgz-mealmate-web/`（React + TypeScript + Vite 响应式网页）和 `hkustgz-mealmate-server/`（Go 后端）两个独立工程，各自管理依赖、开发与构建，通过 HTTP 接口通信。共用根目录的 `docs/`；离线数据处理放在 `pipeline/`。

Agent 与用户业务在后端内部按模块分离，通过 Go 接口调用，部署为同一个服务，共用一个 SQLite 文件。工程目录名称已确认；具体模块路径随实施计划确定。

### 接口约定

- 路径前缀 `/api/v1`，JSON 字段为 snake_case，时间用含时区的 RFC3339。
- 外部 ID 均为字符串，价格字段为 `price_yuan`，币种 CNY，单位元；以浮点数传输和存储，最多两位小数，未知为 null。预算输入也使用元，限非负、最多两位小数。预算运算前按十进制数值逐项转成整数分，再求和、相减和比较；避免直接截断浮点数乘 100 的结果。例如 16.80 元和 3.20 元合计 2000 分，满足 20 元上限。聊天中未设预算时，符合其余条件的未知价格规格可以推荐，price_yuan 保留 null，卡片显示“价格未知”。显式预算（含 0 元）只允许已知且不超过上限的规格。
- 用户身份由已验证的登录上下文提供，禁止请求自行指定 user_id。本地开发和首版课堂演示使用测试账号。预建 admin1、admin2，通过用户名和密码校验身份；登录凭据自签发起 24 小时有效，服务重启后需重新登录。凭据失效时返回 401；重新登录同一账号可读取原有资料。
- 缺失值用 null；列表用空数组；未知营业、价格或忌口信息不得当作已满足。
- HTTP 错误形状：`{"error":{"code":"...","message":"..."},"request_id":"..."}`。
- 建议使用 400 输入无效、401 未认证、404 不存在或无权访问、409 会话冲突、503 服务不可用。无合格菜品属于业务结果，不是 HTTP 失败。

## 4. 登录与资料

`POST /auth/login` 接收 JSON 字段 username、password。成功返回 200 和 access_token、token_type（Bearer）、expires_at（带时区时间）。账号或密码错误返回 401 invalid_credentials。后续请求通过 `Authorization: Bearer <access_token>` 传递凭据。资料接口对缺少、过期或重启前的凭据返回 401 unauthorized。登录及资料响应均带 Cache-Control: no-store。

`GET /me/profile` 和 `PUT /me/profile`。PUT 整体保存用户输入，不由聊天自动修改。

已登录的新账号尚未填写资料时，GET 返回 HTTP 200，响应如下。首次成功 PUT 创建该账号的资料，再次 PUT 更新同一份资料。

```json
{"preferences_text":null,"restrictions_text":null,"profile_complete":false,"updated_at":null}
```

PUT 请求示例：

```json
{"preferences_text":"喜欢辣和面食","restrictions_text":"不吃花生"}
```

返回：

```json
{"preferences_text":"喜欢辣和面食","restrictions_text":"不吃花生","profile_complete":true,"updated_at":"2026-10-30T16:00:00+08:00"}
```

用户使用前填写两项，明确填写“无忌口”有效。profile_complete 仅表示完成填写，不表示所有忌口均已归一化或所有菜品已安全核验。原文保留，无法识别的忌口不能丢弃，推荐前必要时澄清。两项各限 1–2000 个 Unicode 码点，纯空白或含 U+0000 的输入无效，保存时保留原文。PUT 拒绝未知字段；无效提交返回 400 invalid_input，保留原资料和更新时间。

## 5. 对话

### 5.1 会话与历史

- `POST /conversations`：用当前 Bearer 身份创建空会话，请求体可为空或 {}。成功返回 201 及 conversation_id、created_at、updated_at。
- `GET /conversations`：仅列出当前账号的会话。按 created_at、conversation_id 倒序，limit 默认 20、范围 1–100；响应为 items 和 next_cursor。下一页传 cursor=next_cursor，末页为 null。其他账号或不存在的游标统一返回 400 invalid_cursor。身份失效返回 401。
- `GET /conversations/{id}/messages`：读取该账号会话中的消息与原有卡片。按写入顺序从旧到新分页，limit 默认 20、范围 1–100，返回 items 与 next_cursor（末页 null）。游标使用上一页最后一条消息的 message_id；外部或未知游标返回 400 invalid_cursor。
- `POST /conversations/{id}/messages`：发送消息并返回事件流。

请求示例：

```json
{"client_message_id":"client-generated-unique-id","text":"今天清淡一点，25元以内"}
```

同用户、同会话、同 client_message_id 用于防止重试重复提交；相同 ID 不同正文应拒绝。同一会话首版建议同一时刻只运行一轮，其余返回 409。断线后通过历史查询最终状态，不自动再启动一次 Agent；取消与超时规则在实施计划补齐。

当前演示使用固定回复验证存储与传输。client_message_id 限 1–128 个 Unicode 码点，正文限 1–4000 个，二者均拒绝纯空白。编号完整值为 `.` 或 `..` 时返回 400 invalid_input，不创建轮次或消息。普通含点编号（如 `client.1`）有效，定位时按单个 URL 路径段编码。服务先在一个事务内保存 pending 轮次、用户消息和助手占位，再发 accepted。仅首次受理启动进程内后台任务。任务在事务外执行，独立于 HTTP 请求；SSE 连接消费后台任务的实时事件，并读取已保存的终态。浏览器断线立即结束该连接的等待，后台任务继续执行；同一编号重放只读取状态。结果及助手正文提交成功后才发 result 和 done；执行失败先保存错误，再发 error 和 done。默认 demo 模式返回固定 answer。menu 与 deepseek 模式通过同一协议返回单轮推荐，前者为本地基线，后者由模型选择经过账号及菜单约束过滤的规格。单实例重启后，启动时把遗留 pending 标为 failed，错误为 server_interrupted 且 retryable=true；旧编号读回该错误，用户主动重试时使用新编号。

#### 请求定位与重复提交

客户端发送前生成并保存 client_message_id，收到 accepted 前也可定位请求：`GET /conversations/{id}/requests/{client_message_id}`。只允许会话所有者查询；不存在或无权访问返回 404。查询不触发 Agent。

定位响应固定包含 client_message_id、request_id、user_message_id、assistant_message_id、status、result、error；status 为 pending/completed/failed。pending 时 result 和 error 为 null；completed 时 result 为最终业务结果且 error 为 null；failed 时 result 为 null，error 为下文错误对象。成功和失败都返回 HTTP 200，表示成功读取状态。

POST 消息按以下顺序处理，并在事务或等效原子边界内查重与占位：

1. 验证身份和会话归属。
2. 查找同一 client_message_id；正文按首次受理原文比较，不同则返回 409 `idempotency_conflict`。
3. 相同正文且记录存在时，返回 HTTP 200、`application/json` 的定位响应，无论 pending/completed/failed 均不再次执行 Agent。
4. 新 ID 且会话已有 pending 轮次时返回 409 `conversation_busy`，不创建消息。
5. 新 ID 且可受理时创建占位及消息，返回 HTTP 200、`text/event-stream`。客户端必须按 Content-Type 选择 JSON 或事件解析。

定位 404 不能证明先前网络请求永远不会到达；客户端可对同一 ID、同一正文显式重试 POST，由服务端幂等规则处理。已记录 failed 的消息使用旧 ID 只读取原失败；用户明确选择重新执行且 retryable=true 时，生成新 ID，保留旧记录。不得自动循环重试。

#### 断线恢复

首版不重新订阅旧事件流。断线进入 recovering，使用定位接口查询；pending 保持 recovering，completed/failed 进入相应终态。建议恢复查询立即一次，其后间隔 2 秒，最多共 15 次，或进入 recovering 满 30 秒即停止，以先到者为准。到限、定位请求失败或 404 时进入 `unconfirmed`，显示“暂时无法确认结果”，保留 ID 和正文，并提供手动查询；404 可另提供原 ID 重试提交。

401 转入身份恢复流程，恢复身份后再查原请求。离开会话停止页面轮询；返回时可重新查询。客户端轮询到限不将后端标为 failed，不取消其执行，也不自动提交新消息。

### 5.2 事件草案

浏览器用 fetch 发送带 Bearer 凭据和 JSON 正文的 POST。先处理 HTTP 状态，再按 Content-Type 读取 JSON 重放结果或 text/event-stream。按 UTF-8 增量解码，缓存不完整的字符与事件帧，忽略心跳注释。刷新、断线后按 §5.1 定位原请求。

| 事件 | 内容 |
| --- | --- |
| accepted | request_id、user_message_id、assistant_message_id |
| progress | {"text":"正在查询午餐菜单"}。按出现顺序加入本轮可折叠的“处理过程”摘要。文案描述已发生的动作，不透传模型私有推理或原始工具载荷 |
| text_delta | {"text":"正文片段"}。按到达顺序追加到当前助手消息的临时正文，保留空格和换行 |
| result | 唯一最终业务结果，完整卡片及理由 |
| error | 错误 code、message、retryable；不得伪装成正常结果 |
| done | terminal 状态 completed 或 failed；正常连接恰好一次 |

progress、text_delta 均可出现零次或多次。收到 result 时用 result.text 替换临时正文并一次展示 cards；收到 error 时结束预览并显示失败。慢连接可能只看到正文前缀，断线通过请求定位恢复。摘要和增量仅实时展示，重读历史返回已保存的终态。

流打开前的失败使用 HTTP 错误；打开后的失败使用 error 和 done。成功结果核对并持久化后才发布 result；断线可能导致客户端漏收事件，最终以历史状态为准。首版不承诺事件续传。

最终业务结果：

```json
{
  "kind":"no_results",
  "text":"当前没有符合全部条件的菜品。",
  "cards":[],
  "alternatives":[],
  "partial":false,
  "warnings":[],
  "sources":[]
}
```

kind 为 recommendation、clarification、answer、no_results。对于 recommendation，partial 表示推荐未达到目标数量或依赖失败导致结果不完整；完整判定为 no_results 时 partial 为 false，warnings 解释原因；完整回答可合法没有卡片。最接近备选放 alternatives，明确差距，不能混入正常推荐；忌口、营业、不喜欢和明确排除不放宽。服务失败且无可信结果走 error。

历史消息至少含 message_id、role、created_at、status、text、result；status 区分 pending、completed、failed。重读历史保留卡片当时的快照，后续详情展示最新数据并说明变化。“第二个在哪？”按当前账号和会话最近一次已完成的 recommendation 的 cards 顺序回答，取第二张卡片里的餐厅、菜名和位置。后续普通回答不会覆盖该推荐。没有推荐或最近推荐不足两张时返回 clarification；位置未知时在 answer 中说明。

历史每条消息还返回 request_id 和 client_message_id，同一轮用户与助手消息共享这两个字段。助手消息返回 error，格式为 `{"code":"model_timeout","message":"本次推荐超时，请稍后重试","retryable":true}` 或 null。pending/completed 的 error 为 null；failed 的 error 必填，result 为 null。用户消息 status 表示已受理（completed），result/error 均为 null；轮次状态以助手消息或定位接口为准。

error 的 code、message、retryable 在流、请求定位及历史中保持一致并持久化。message 为适合用户阅读的说明，不暴露供应商原始响应、堆栈或凭据。retryable 表示允许用户重新执行，不授权自动重试；鉴权与输入问题需先纠正。

## 6. 菜品卡片与详情

下面仅为字段示例，不代表真实菜单或已验证菜品：

```json
{
  "card_id":"card-example-1",
  "food_id":"food-example",
  "variant_id":"variant-example",
  "restaurant_id":"restaurant-example",
  "food_name":"示例菜品",
  "variant_name":"小份",
  "price_yuan":18.0,
  "currency":"CNY",
  "restaurant_name":"示例餐厅",
  "location":null,
  "image_url":null,
  "reason":"符合本次预算和口味要求。",
  "annotations":[],
  "source_ids":["source-example"]
}
```

card_id 在所属 assistant_message_id 内唯一；请求结果与历史均携带该消息标识。菜品、规格、餐厅及价格字段由知识库组装，reason 由 Agent 生成并核对。annotations 表达推断/估算，引用 sources 中稳定的 source_id；来源至少保留类型、名称、URL 或证据标识、采集/检索时间、适用范围。外部参考不替换本店事实。

`GET /foods/{id}` 返回菜品、餐厅、全部有效规格、标签及来源，包含未知值。详情返回当前 food_id、food_name、restaurant_id、restaurant_name、location、category、image_url、currency、active、restaurant_active、review_hold、variants、tags、sources。下架菜品仍返回 200 和 active=false，页面显示“已下架”。variants 仅列自身仍有效的规格；整道菜能否推荐还受上下架等条件约束。详情读取不会更新历史消息中保存的价格。未知编号返回 404 food_not_found，存储读取失败返回 503 menu_unavailable。反馈为菜品级，购买价格绑定规格。

### 菜单搜索

`GET /api/v1/foods` 返回符合关键词、营业时间和预算的当前菜品候选。q 为可选字面子串，匹配菜名、别名和标签；省略或空串匹配全部，空格（含首尾空格）作为普通字符参与匹配。budget_yuan 必填，接受非负十进制元价，最多两位小数，须可准确转换为整数分。at 可选，使用带时区的 RFC3339 时间，缺省取服务端当前时间，按上海时间判断营业。

成功返回 200 和 items 数组，元素沿用详情字段，variants 只含符合预算的启用规格。候选按餐厅 ID、菜品 ID 稳定排序，零匹配返回 {"items":[]}。未确认营业、停用、暂缓或所有规格均不合格的菜品均排除。参数无效返回 400 invalid_query，读取失败返回 503 menu_unavailable。此查询尚未应用个人忌口与反馈。

### 6.1 反馈与选择记录契约

以下路径均使用 `/api/v1` 前缀。所有归属从认证上下文获取，菜品状态不从前端信任。反馈采用单一当前值 liked/disliked/null；设置 liked 替换 disliked，反之亦然，null 表示撤销，不恢复更早的反馈。

| 方法与路径 | 请求 | 成功响应 |
| --- | --- | --- |
| GET /me/food-feedback?food_id={id} | 无；food_id 必填 | 200：food_id、value、updated_at；无反馈时 value/updated_at 为 null |
| PUT /me/food-feedback/{food_id} | value 为 liked、disliked 或 null | 200：food_id、value、updated_at |
| POST /me/meal-choices | client_choice_id、food_id、variant_id | 首次 201：choice_id、client_choice_id、food_id、variant_id、created_at |
| GET /me/meal-choices/{choice_id} | 无 | 200：同创建响应 |
| DELETE /me/meal-choices/{choice_id} | 无 | 204，无响应体 |

反馈 GET 和 PUT 遇到未知菜品返回 404 food_not_found，存储不可用时返回 503 feedback_unavailable。PUT 必须显式传入 value，缺失或取值无效返回 400 invalid_input。撤销成功后 value 和 updated_at 均为 null。

PUT 是设置最终状态，重复相同值保持原 updated_at。前端同一道菜的写入串行处理；明确响应后结束本次写入，网络不确定时按下文恢复规则处理；多端并发以最后提交生效为准。

反馈 PUT 超时或连接断开时，前端进入 `unconfirmed`，停止加载动画，保留上次确认值并显示“状态待确认”，不能把网络失败解释为写入失败。允许手动重查及重新设置反馈，不无限锁定按钮；同一时刻只允许一个正在发送的 PUT。

前端立即调用反馈 GET 读取当前值；成功后显示服务端当前值，读取失败则保留待确认提示，允许手动重查。由于原 PUT 可能仍在途，GET 成功仅表示读取时刻的当前值，不证明原请求已终止；后续显式设置和旧请求以服务端实际提交顺序为准。前端用请求代次屏蔽旧回调，后续读取可校准多端或迟到写入。本版不承诺按用户点击顺序进行版本控制；如需该保证，应另增服务端版本条件。

选择记录的 variant_id 必须属于 food_id，关系无效返回 400 `invalid_variant`；未知菜品/规格返回 404。已下架但仍保留的菜品和规格允许记反馈或选择，记录行为不表示当前可售。不存在的当前用户选择返回 404；已删除且归属当前用户的选择再次 DELETE 返回 204，GET 返回 404。

创建选择时缺少必填编号或编号为空白时返回 400 invalid_input。未知菜品、规格、选择记录分别返回 404 food_not_found、variant_not_found、choice_not_found。存储不可用时返回 503 choice_unavailable。

选择创建按 (user_id, client_choice_id) 幂等；同 ID 同 food_id/variant_id 返回原记录（200），不同内容返回 409 `idempotency_conflict`。创建成功后记录被删除，再以原 ID 创建返回 409 `choice_deleted`，不能复活；新一次主动选择使用新 ID。删除记录保留幂等信息，防止迟到重试重建记录。选择不修改喜欢/不喜欢。

#### 选择请求的本地保存与恢复

首次 POST 前，前端将 client_choice_id、food_id、variant_id、创建时间及本地状态 pending 持久化到当前用户命名空间；保存失败则不发送请求，并提示重试。响应丢失时标为 unconfirmed，刷新页面或关闭后重新打开浏览器不能清除此记录。

重新进入后提示“有一条用餐选择待确认”。用户选择恢复时，以相同 ID 和原内容重试 POST：200/201 均视为确认成功，先持久化返回的 choice_id 及其余记录，再清除待确认请求；若本地保存失败，仍保留原请求供下次恢复。choice_deleted 表示原记录已删除，清除待确认项，不新建记录。409 idempotency_conflict 停止重试并提示记录冲突；其他网络错误或可重试服务错误保留原请求。明确的输入错误保留失败说明，用户修正后属于新一次提交，使用新 ID。

恢复操作可能完成原先未受理的创建，因此需要用户主动点击，不在启动时自动 POST。记录确认前再次点击同一道菜的“就吃这个”应引导恢复已有请求，不能悄悄生成新 ID。已确认记录保留 choice_id 供删除操作使用；删除响应丢失时重试相同 choice_id，按既有 DELETE 幂等规则处理。

临时登录失效只清除认证凭据，不删除待确认选择；待重新认证到同一用户后再显示。账号切换时数据按用户隔离，禁止将旧用户请求以新身份发送。明确退出或清空本地数据时，若有待确认请求，先说明清除后将失去本地恢复凭据，再由用户确认；清除本地记录不等于删除服务器记录。

没有图片用占位图；无可核对规格和价格的商品不能作为满足严格预算的正常推荐。菜品和规格 ID 映射需稳定，不能用排序位置生成。

## 7. 数据与依赖

- 原始 CSV 831 条、11 家餐厅，基础字段可用于开发；营业信息、规格歧义和来源仍待补充，不能将样例联调当成已通过真实硬约束验收。
- 食材、做法未知保留未知；离线 LLM 忌口三态按既有规则执行。人工不需要逐菜补齐全部食材。
- KFC 接入暂缓；其历史快照可作明确标注的开发样本，不作为当前价格与可售事实。
- MCP、Skills 属于既有核心范围，后续实施分阶段交付，不因先跑本地查询而取消。

## 8. 验收场景

1. 资料保存后可读取，跨用户不可访问；聊天不修改长期资料。
2. 当前口味优先于长期软喜好，预算、忌口、营业、排除项和反馈按已定规则核对。
3. 目标三个，只有两个合格时返回两个及原因；零结果、澄清、普通问答可区分。
4. “第二个在哪”读取当前账号在本会话最近一次已展示的卡片。“换一批”沿用本次已核实的时段、预算、关键词和忌口，每批最多三道，累计按 food_id 跳过本次已展示的菜品。剩一至两道时返回推荐并说明数量，用尽时返回 no_results。重新独立点餐开启新的找餐，位置追问保留当前找餐。新会话、旧历史缺少条件或已跨校园日期时先澄清。“换一批……”按普通换菜处理。单独说“再便宜一点”时先澄清并保留当前找餐状态；换菜时附带新忌口也先澄清。见[换菜设计](../superpowers/specs/2026-11-23-next-batch-design.md)。
5. 卡片价格与规格来自数据，未知图片可为空，推断及外部来源有明确标注。
6. 模型或工具失败有可解释终态；断线重试不重复执行同一消息，历史可查。
7. 用户可以展开过程摘要，正文按片段更新；最终正文、卡片与历史一致。

## 9. 待冻结与实施入口

本文路径、字段、SSE 细节、错误语义需负责人审阅。还需明确分页、取消和超时、持久化衔接，以及个人数据清空时日志保留范围。

前端实施与交付顺序见 [Web 任务拆解](../../hkustgz-mealmate-web/specs/design/tasks.md)。后端固定回复用于验证真实传输、历史与恢复，推荐效果在 Agent 接入后单独验收。
