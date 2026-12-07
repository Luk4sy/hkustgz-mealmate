# Web 前端数据与状态模型

版本依据见[规格入口](../README.md)。以下按 dev/jingxu 的 Go 路由整理。除健康检查外，路径的公共前缀为 /api/v1。

## 接口对照

| 页面动作 | 方法和路径 | 请求与成功结果 |
| --- | --- | --- |
| 登录／资料 | POST /auth/login；GET、PUT /me/profile | 用 username、password 登录。PUT 整体保存 preferences_text 和 restrictions_text。后续私有接口带 Bearer，用户身份由凭据确定。 |
| 会话 | GET、POST /conversations | GET 列表；POST 创建空会话。列表和消息使用 limit、cursor 和 next_cursor，保留服务端顺序。 |
| 聊天与恢复 | GET、POST /conversations/{id}/messages；GET /conversations/{id}/requests/{client_message_id} | POST 携带 client_message_id、text。新轮次为 SSE，相同 ID、正文和卡片引用重放为 200 JSON。定位返回 pending/completed/failed 和原消息 ID。路径参数逐段编码。 |
| 公开菜单 | GET /foods；GET /foods/{food_id} | 搜索必填 budget_yuan（十进制元，非负，最多两位小数），可选 q、带时区的 RFC3339 at。缺省时间由服务端决定，q 按字面匹配，用 URLSearchParams 编码。items 只含预算内有效规格；详情返回各有效规格，active=false 的菜仍可读取，未知菜返回 404。 |
| 菜品反馈 | GET /me/food-feedback?food_id={id}；PUT /me/food-feedback/{food_id} | PUT 传 value（liked、disliked 或 null）；返回 food_id、value、updated_at。未设置时后两项为 null。 |
| 用餐选择 | POST /me/meal-choices；GET、DELETE /me/meal-choices/{choice_id} | 创建前保存 client_choice_id、food_id、variant_id；首次 201、同内容重放 200，返回 choice_id。按 choice_id 查询或撤销，重复删除 204 空正文。 |
| 我的选择 | GET /me/meal-choices，支持 limit 和 cursor | items 按创建时间倒序，next_cursor 为空表示结束。每项附当前菜名、餐厅名和可空规格名；撤销使用 choice_id。 |
| 服务检测 | GET /healthz | 用于诊断进程是否响应。模型模式由后端运行配置确定。 |

详情使用 food_id、restaurant_id、active、restaurant_active、review_hold、variants、tags、sources。规格显示其自身来源；消息卡片用 source_ids 查同一 result.sources。真实有 URL 才提供外链；仅有证据标识时呈现可读名称或标识。价格 null 显示“价格未知”，0 显示“¥0.00”。查看最新菜单时保留历史卡片的原价和位置。公开搜索包含符合公开筛选的单点主食或加点，个人推荐另行排除这类候选。

## DTO 与 ViewModel

| 网络对象 | 页面模型 | 规则 |
| --- | --- | --- |
| Profile | savedProfile、profileDraft、saveStatus | 编辑草稿与已保存值分离，失败不清空 |
| Conversation / Message | conversationID、orderedMessages、historyStatus | 以服务端消息 ID 去重，保留时间与顺序 |
| progress | processSteps（有序字符串） | 每轮独立保存动作摘要，支持折叠；每帧 data.text 按序追加，不按百分比映射或去重合并 |
| text_delta | draftText | data.text 原样追加，保留空格与换行；收到终态后使用已存结果 |
| result | resultKind、text、cards、alternatives、partial、warnings、sources | 四类业务结果保持区别，备选单独展示；result.text 覆盖 draftText，卡片只渲染一次 |
| CardSnapshot | cardID、messageID、foodID、variantID、displayPrice | 元价按两位小数格式化，null 保持未知 |
| FoodDetail | currentDetail、detailStatus | 当前详情与历史卡片分别保存 |
| Feedback / Choice | confirmedState、pendingAction、error | 以 foodID 关联反馈，不使用卡片序号作为菜品 ID |

传输类型与业务视图分开转换；不把 price_yuan 改成带人民币符号的字符串传回后端。来源通过 source_id 对应消息 sources，找不到来源时显示缺失而不编造链接。

## 对话请求状态

```text
idle → submitting → streaming → completed
                   ↘ failed
submitting / streaming → recovering → completed / failed / unconfirmed
```

recovering 表示客户端无法确认最终状态，不等于服务端失败。先按原编号定位轮次，再读取历史，不重发新消息；若服务端仍 pending，按共享 spec §5.1 立即查询、每2秒一次，最多15次或30秒处理。禁止无限轮询。切换会话或账号后，旧请求以会话 ID 和请求代次校验，不得更新新页面。

result 表示拿到最终业务数据；done 为协议结束信号。result 后断线可用已收结果显示，但需核对历史终态，恢复结果以 messageID 去重。done 缺少 result 的成功状态视为协议异常并查历史。

## 处理过程与流式正文

每条助手消息包含「处理过程」和正文两个区域，过程区可折叠。收到 accepted 后建立本轮；每次 progress 把 data.text 作为一条摘要按序加入过程区；每次 text_delta 把 data.text 原样追加到临时正文，保留空格和换行。收到 result 时用 result.text 一次性替换临时正文，同时展示 cards 等结果字段；result 之后迟到的 text_delta 不再追加。收到 error 时撤下尚未完成的临时正文并展示错误。正常结束以 done 为准；done 缺 result 或流中断时按原 client_message_id 恢复，不生成新消息。

processSteps 按 request_id 保存在当前页面内存中。结果到达、live 轮次转为历史消息后，历史助手仍按 request_id 显示已收到的过程步骤；刷新或重新进入页面时历史接口不返回 progress，可省略过程区或在展开时说明历史只保存最终回复。这是当前接口限制，不把步骤写入本地缓存，避免和服务器轮次混淆。

后端 demo 用于固定回复，menu 与 deepseek 共用 §5.2 的实时协议。过程文字是服务端面向用户的动作说明，正文是后端核对后的回复。历史以服务器保存的 result、error 为准；先前出现的过程摘要只在本次页面内可用。

## 本地状态与缓存

首次发送前按账号保存 conversation_id、client_message_id、原始正文及可选的 card_ref，以便页面刷新后定位请求；同一提交重试保留原编号；正文更改后必须成为新提交。资料草稿可本地保留，服务器资料为权威值。身份失效清除认证凭据和页面敏感视图，待确认选择按用户隔离保留并等待同用户重新认证；不将旧用户请求以新身份发送。密钥、完整模型上下文和原始工具响应不下发前端。

兼容现有 localState 的账号命名空间、认证记录与 pendingSend 数据。复用 React 状态和现有存储适配。

## 恢复与接口映射

使用 client_message_id 定位接口恢复；pending 保持 recovering，不重新订阅事件流；404、查询失败或到限进入 unconfirmed，保留原 ID 和正文，允许手动查询。404 可显式用原 ID 原文重试 POST。401 先恢复身份。离开会话停止轮询，迟到响应不更新其他页面。

POST 根据 Content-Type 区分 SSE 新请求和 JSON 原轮次响应。重复请求不执行模型；failed 仅在用户主动重执行且 retryable=true 时使用新 ID。历史用户消息 completed 仅表示受理，执行结果以助手消息或定位响应为准。错误从历史恢复 code/message/retryable。

反馈为 liked/disliked/null 单一值，同菜品写入串行；选择使用 client_choice_id 独立幂等创建。接口引用共享 spec §6.1。

## 反馈写入不确定与选择请求恢复

反馈状态为 confirmed → saving → confirmed 或 unconfirmed。PUT 网络失败进入 unconfirmed，停止加载并 GET 当前值；GET 失败保留待确认提示，提供手动重查与显式重新设置。GET 是当前快照，旧 PUT 仍可能提交，不把一次读回当成原写入已终止。回调按请求代次过滤，服务端最终状态按实际提交顺序生效。

PendingChoice 按用户持久化，字段为 client_choice_id、food_id、variant_id、created_at、local_status（pending/unconfirmed/conflict）及错误说明。写入成功后才发送 POST。ConfirmedChoice 保存服务端 choice_id、client_choice_id、food_id、variant_id、created_at，保存成功后才清理 PendingChoice。未确认记录在刷新、关闭并重开浏览器后保留，同菜品重复点击引导恢复。

恢复由用户主动触发，使用原 ID 原正文 POST；200/201 确认成功，choice_deleted 清理待确认项，idempotency_conflict 标记 conflict 并停止，网络失败继续保留。登录过期、账号切换和本地清除按共享 spec §6.1 处理。删除超时复用原 choice_id 重试，不创建替代记录。

进入聊天、完成选择或撤销、点击“刷新选择”时，按当前账号逐页读取。全部分页成功后，用服务端当前的菜名、餐厅名和可空规格名更新已确认列表。本机保留选中时的价格和撤销待确认状态。分页中途失败时保留原列表并提示重试。列表已读全但本机缓存写入失败时，页面显示最新列表并提示缓存未保存。同步保留本机待确认请求及其编号。同账号另一端撤销后，刷新移除对应记录。
