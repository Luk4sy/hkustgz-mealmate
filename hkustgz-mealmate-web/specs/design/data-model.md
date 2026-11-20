# Web 前端数据与状态模型

状态：草案。[共享契约](../../../docs/specs/开发-spec.md)定义网络 DTO；本文定义其页面映射，不建立前端业务数据库。

## DTO 与 ViewModel

| 网络对象 | 页面模型 | 规则 |
| --- | --- | --- |
| Profile | savedProfile、profileDraft、saveStatus | 编辑草稿与已保存值分离，失败不清空 |
| Conversation / Message | conversationID、orderedMessages、historyStatus | 以服务端消息 ID 去重，保留时间与顺序 |
| progress | processSteps（有序字符串） | 每帧 data.text 作为一条动作摘要按序追加；不对应固定步骤百分比，不去重合并 |
| text_delta | draftText | data.text 原样追加；保留空格与换行，不从事件边界推断段落 |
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

processSteps 按 request_id 保存在当前页面内存中。结果到达、live 轮次转为历史消息后，历史助手仍按 request_id 显示已收到的过程步骤；刷新或重新进入页面时历史接口不返回 progress，过程区显示“历史记录未保留本轮处理过程。”。这是当前接口限制，不把步骤写入本地缓存，避免和服务器轮次混淆。

text_delta 是前端新增需求，共享 Spec §5.2 目前只定义 accepted/progress/result/error/done，真实 Go 服务当前也只发送 accepted/result/done。建议共享契约补充：事件名为 text_delta，data 为含 string text 的对象；可在 accepted 后、result 前出现零次或多次；客户端忽略 result 后的迟到帧；不提供断点续传。契约确认前，真实联调只能验证固定回复；分批事件使用 `npm run fixture` 的契约 fixture 验收，两者分开记录。


## 本地状态与缓存

首次发送前按账号保存 conversation_id、client_message_id 和原始正文，以便页面刷新后定位请求；同一提交重试保留原编号；正文更改后必须成为新提交。资料草稿可本地保留，服务器资料为权威值。身份失效清除认证凭据和页面敏感视图，待确认选择按用户隔离保留并等待同用户重新认证；不将旧用户请求以新身份发送。密钥、完整模型上下文和原始工具响应不下发前端。

具体状态管理库未选定，实施时优先采用 React 自带状态能力。认证凭据存储、缓存期限和草稿是否跨启动保留需结合身份方案确定。

## 恢复与接口映射

使用 client_message_id 定位接口恢复；pending 保持 recovering，不重新订阅事件流；404、查询失败或到限进入 unconfirmed，保留原 ID 和正文，允许手动查询。404 可显式用原 ID 原文重试 POST。401 先恢复身份。离开会话停止轮询，迟到响应不更新其他页面。

POST 根据 Content-Type 区分 SSE 新请求和 JSON 原轮次响应。重复请求不执行模型；failed 仅在用户主动重执行且 retryable=true 时使用新 ID。历史用户消息 completed 仅表示受理，执行结果以助手消息或定位响应为准。错误从历史恢复 code/message/retryable。

反馈为 liked/disliked/null 单一值，同菜品写入串行；选择使用 client_choice_id 独立幂等创建。接口引用共享 spec §6.1。

## 反馈写入不确定与选择请求恢复

反馈状态为 confirmed → saving → confirmed 或 unconfirmed。PUT 网络失败进入 unconfirmed，停止加载并 GET 当前值；GET 失败保留待确认提示，提供手动重查与显式重新设置。GET 是当前快照，旧 PUT 仍可能提交，不把一次读回当成原写入已终止。回调按请求代次过滤，服务端最终状态按实际提交顺序生效。

PendingChoice 按用户持久化，字段为 client_choice_id、food_id、variant_id、created_at、local_status（pending/unconfirmed/conflict）及错误说明。写入成功后才发送 POST。ConfirmedChoice 保存服务端 choice_id、client_choice_id、food_id、variant_id、created_at，保存成功后才清理 PendingChoice。未确认记录在刷新、关闭并重开浏览器后保留，同菜品重复点击引导恢复。

恢复由用户主动触发，使用原 ID 原正文 POST；200/201 确认成功，choice_deleted 清理待确认项，idempotency_conflict 标记 conflict 并停止，网络失败继续保留。登录过期、账号切换和本地清除按共享 spec §6.1 处理。删除超时复用原 choice_id 重试，不创建替代记录。
