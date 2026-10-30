# 小程序数据与状态模型

状态：草案。[共享契约](../../../docs/specs/开发-spec.md)定义网络 DTO；本文定义其页面映射，不建立前端业务数据库。

## DTO 与 ViewModel

| 网络对象 | 页面模型 | 规则 |
| --- | --- | --- |
| Profile | savedProfile、profileDraft、saveStatus | 编辑草稿与已保存值分离，失败不清空 |
| Conversation / Message | conversationID、orderedMessages、historyStatus | 以服务端消息 ID 去重，保留时间与顺序 |
| progress | activeAction | 仅是动作提示，不对应固定步骤百分比 |
| result | resultKind、cards、alternatives、partial、warnings、sources | 四类业务结果保持区别，备选单独展示 |
| CardSnapshot | cardID、messageID、foodID、variantID、displayPrice | 价格分转元只作格式化，null 保持未知 |
| FoodDetail | currentDetail、detailStatus | 当前详情与历史卡片分别保存 |
| Feedback / Choice | confirmedState、pendingAction、error | 以 foodID 关联反馈，不使用卡片序号作为菜品 ID |

传输类型与业务视图分开转换；不把 price_cents 改成带人民币符号的字符串传回后端。来源通过 source_id 对应消息 sources，找不到来源时显示缺失而不编造链接。

## 对话请求状态

```text
idle → submitting → streaming → completed
                   ↘ failed
submitting / streaming → recovering → streaming / completed / failed
```

recovering 表示客户端无法确认最终状态，不等于服务端失败。恢复读取历史，不重发新消息；若服务端仍 pending，按后续确定的有界查询和超时策略处理。禁止无限轮询。切换会话或账号后，旧请求以会话 ID 和请求代次校验，不得更新新页面。

result 表示拿到最终业务数据；done 为协议结束信号。result 后断线可用已收结果显示，但需核对历史终态，恢复结果以 messageID 去重。done 缺少 result 的成功状态视为协议异常并查历史。

## 本地状态与缓存

client_message_id 在首次提交前生成，同一提交重试保留；正文更改后必须成为新提交。资料草稿可本地保留，服务器资料为权威值。账号身份失效后清除该账号缓存；密钥、完整模型上下文和原始工具响应不下发前端。

具体状态管理库未选定，实施时按 Taro 工程选择最少依赖。认证凭据存储、缓存期限和草稿是否跨启动保留需结合身份方案确定。
