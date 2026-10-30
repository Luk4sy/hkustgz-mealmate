# 后端数据模型

逻辑设计草案，尚非数据库迁移。领域规则见 [spec](spec.md)，API 字段见[共享契约](../../../docs/specs/开发-spec.md)。

## 领域对象

| 对象 | 关键字段 | 不变量 |
| --- | --- | --- |
| Profile | userID、喜好原文、忌口原文 | 原文保留，聊天不可改写 |
| Conversation | id、ownerID | 用户隔离；不同会话临时状态独立 |
| Turn | requestID、clientMessageID、status、result | 幂等提交，pending 只进入一个终态 |
| EffectiveConstraints | 预算、忌口、排除菜品、时间条件 | 由服务维护，工具漏传参数不能绕过 |
| Food / Variant | 稳定 ID、restaurantID、规格、价格分、active | 一道菜可有多个规格；历史 ID 不复用 |
| RestrictionJudgment | foodID、term、三态、依据、模型版本 | 未知和缺失均不能判为不含 |
| CardSnapshot | cardID、foodID、variantID、事实、理由、来源 | 发布后保留当时内容与顺序 |
| Feedback / Choice | userID、foodID、动作、记录 ID | 反馈可撤销；选择独立保存 |

领域对象无 SQLite、HTTP 或框架 tag；DTO 和存储映射在边界转换。价格域为整数分，导入时以十进制转换人民币元。

## 建议存储模型（SQLite）

| 表 | 主要字段 | 约束/索引 |
| --- | --- | --- |
| app_user | id、openid、created_at | openid 唯一 |
| user_profile | user_id、preferences_text、restrictions_text、updated_at | user_id 唯一且关联用户 |
| conversation | id、user_id、created_at、updated_at | user_id + updated_at 查询 |
| conversation_turn | id、conversation_id、user_id、client_message_id、request_text、status、error_code、error_message、error_retryable | (user_id, conversation_id, client_message_id) 唯一 |
| message | id、conversation_id、turn_id、role、text、result_json、created_at | 会话内稳定排序；一轮消息关联唯一策略待落实 |
| restaurant | id、code、name、location、opening_rules、active、source | code 唯一，营业信息可缺失 |
| food | id、code、restaurant_id、name、category、image_url、active | code 唯一，餐厅外键 |
| variant | id、code、food_id、name、price_cents、active | code 唯一，菜品外键；未知价格可空 |
| food_tag / restriction_judgment | food_id、标签/忌口项、值、origin、evidence、version | 核验与推断区分，保存依据 |
| food_feedback | user_id、food_id、value、updated_at | (user_id, food_id) 唯一；liked/disliked/null 单一当前值 |
| meal_choice | id、user_id、client_choice_id、food_id、variant_id、created_at、deleted_at | (user_id, client_choice_id) 唯一；删除保留幂等记录 |
| action_record | request_id、tool、status、duration、usage、error | 记录动作概要与成本，不记录私密推理 |

时间格式与时区转换一致；状态存可校验的文本枚举。仅按真实需求设审计字段，SQLite 使用自己的迁移语法。软删除、外键删除和用户清空规则在迁移前冻结。

## 事务与恢复

- 消息受理与幂等占位需原子完成，并发规则不能仅靠前端禁用按钮。
- 完成轮次时，将最终消息和结果快照、轮次终态作为一致提交；成功后再向网络发布。
- 框架 session 状态与业务消息的唯一写入责任需明确，禁止双写追加同一历史。若无法共用事务，实施设计需提供可检测、可恢复的一致性策略。
- 重启残留 pending、超时和取消终态需明确定义恢复策略；不以 HTTP 连接存在与否作为唯一判断。
- 菜单下架保留编号和历史卡片，反馈按 food_id，价格按 variant_id 关联。

## 映射与边界

存储记录 → domain → HTTP DTO 分别转换；API ID 为字符串，内部主键类型由迁移设计确定。result_json 保存发布时的卡片事实；Agent 运行对象不直接序列化为前端 DTO。用户清空、日志保存范围以及框架表名称需在实施前确认。

## 请求定位与错误持久化

conversation_turn 还需持久化 request_id；消息经 turn_id 输出 request_id、client_message_id。错误三字段随失败终态一致提交。定位按用户、会话和客户端ID查询，返回两条消息ID、状态、result/error。同 ID 查重先于会话忙碌检查，已存在请求返回 JSON 原状态，不再次执行。

相同反馈 PUT 保留原 updated_at；选择以 (user_id, client_choice_id) 唯一，删除后原 ID 创建返回 choice_deleted，不复活。用户清空时幂等记录的删除依隐私规则确定，不要求无限保留。
