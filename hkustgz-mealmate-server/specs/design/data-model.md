# 后端数据模型

逻辑设计草案，尚非数据库迁移。领域规则见 [spec](spec.md)，API 字段见[共享契约](../../../docs/specs/开发-spec.md)。

## 领域对象

| 对象 | 关键字段 | 不变量 |
| --- | --- | --- |
| Profile | userID、喜好原文、忌口原文 | 基线保留表单原文；阶段 B 支持有来源的局部更新 |
| Conversation | id、ownerID | 用户隔离；不同会话临时状态独立 |
| Turn | requestID、clientMessageID、status、result | 幂等提交，pending 只进入一个终态 |
| EffectiveConstraints | 预算、忌口、排除菜品、时间条件 | 由服务维护，工具漏传参数不能绕过 |
| Food / Variant | 稳定 ID、restaurantID、规格、元价、active | 一道菜可有多个规格；历史 ID 不复用 |
| RestrictionJudgment | foodID、term、三态、依据、模型版本 | 未知和缺失均不能判为不含 |
| CardSnapshot | cardID、foodID、variantID、事实、理由、来源 | 发布后保留当时内容与顺序 |
| Feedback / Choice | userID、foodID、动作、记录 ID | 反馈可撤销；选择独立保存 |

领域对象无 SQLite、HTTP 或框架 tag；DTO 和存储映射在边界转换。价格域为人民币元（Go float64），导入时保留有效元价。

## 建议存储模型（SQLite）

| 表 | 主要字段 | 约束/索引 |
| --- | --- | --- |
| app_user | id、username、password_hash、created_at | id 主键，username 唯一 |
| user_profile | user_id、preferences_text、restrictions_text、updated_at | user_id 同时为主键和指向 app_user.id 的外键 |
| conversation | id、user_id、created_at、updated_at | 按 user_id、created_at、id 建索引并稳定分页 |
| conversation_turn | request_id、conversation_id、client_message_id、status、result_json、error_json | 归属经 conversation 校验；(conversation_id, client_message_id) 唯一；每会话最多一条 pending |
| message | seq、id、request_id、role、text、created_at | 按 seq 排序；(request_id, role) 唯一，助手结果快照由轮次保存 |
| restaurant | id、code、name、hours_json、closed_weekdays_json、active、sources_json | code 唯一，营业信息可缺失 |
| food | id、code、restaurant_id、name、variants_json、tags_json、review_hold、active | code 唯一，餐厅外键；导入校验规格编号全局唯一 |
| food_feedback | user_id、food_id、value、updated_at | (user_id, food_id) 唯一；存储 liked 或 disliked，撤销时删除该行；无记录时接口返回空反馈 |
| meal_choice | id、user_id、client_choice_id、food_id、variant_id、created_at、deleted_at | (user_id, client_choice_id) 唯一；删除保留幂等记录 |
| meal_search | conversation_id、state_json | 每会话一行。保存已核实条件、校园用餐时刻、已展示 food_id，与轮次成功结果同事务提交 |
| pending_meal | conversation_id、request_id、conditions_json | 每会话至多一条待补请求，记录本餐的条件、原话来源和待核实片段。与对应的助手回复同时提交，下一轮通过账号和会话归属读取。 |
| action_record | request_id、tool、status、duration、usage、error | 记录动作概要与成本，不记录私密推理 |

时间格式与时区转换一致；状态存可校验的文本枚举。仅按真实需求设审计字段，SQLite 使用自己的迁移语法。软删除、外键删除和用户清空规则在迁移前冻结。

## 账号与资料的存储约定

两张表的上述字段均为必填 TEXT。id 为稳定用户编号；username 为预先分配的测试账号名；created_at 和 updated_at 由服务端生成，使用带时区的 RFC3339 时间。本地和课堂演示预建 admin1、admin2，以用户名和密码登录。password_hash 保存 PBKDF2-HMAC-SHA256 结果，编码为 pbkdf2_sha256$迭代次数$盐的十六进制$摘要的十六进制，使用每个账号独立生成的 16 字节随机盐、600000 次迭代和 32 字节摘要。账号名不授予额外权限。

- 创建测试账号时只写 app_user。一个账号可以暂时没有资料，首次成功保存后恰有一条 user_profile。
- GET 和 PUT 均从认证上下文取得 user_id。PUT 应按 Unicode White_Space 校验两项原文均非空白（Go 可用 strings.TrimSpace 判断），判空后仍保存用户原文，首次插入、以后按 user_id 更新，同次写入 updated_at。无效提交保留原资料和时间。
- 个性化候选在同一数据库快照中读取本人资料和反馈。资料未填返回 profile_required；整项去除首尾空白后为“无忌口”时继续筛选。其余原文保留；当前缺少按菜品编号、忌口词及依据核验的离线判定，返回 restriction_check_required 和空候选。后续有逐项证据后仅保留全部判为不含的菜品。
- “无忌口”是有效输入。读取时依据完整资料行是否存在生成 profile_complete。聊天里的当餐预算和临时偏好留在该轮对话中。
- 验收覆盖新账号读取、首次填写、重复修改后行数仍为一、空白提交保留旧值，以及两个测试账号互相隔离。

## 新阶段的逻辑数据（待设计迁移）

| 数据 | 归属、来源与使用 |
| --- | --- |
| 会话上下文（A） | 使用现有消息、已提交结果、pending_meal 及 meal_search，按 owner 和 conversation_id 重建。给模型提供与当前问题有关的近期对话、卡片顺序与已确认条件；引用无法解析时请求澄清。模型侧 session 不另存一套权威历史。 |
| 长期资料变更（B） | 按用户保存涉及的偏好／忌口／常用餐时、原话、来源轮次、变更前后值与可辨别新旧的版本。撤销针对具体变更；若该项已有更新，先说明冲突。旧资料缺少餐时表示未知。 |
| 实际用餐（C） | 按用户保存一餐、其菜品条目、来源轮次、校园用餐日期、可空餐次和可空钟点、创建时间以及更正或撤销状态。仅在能核对时关联 food_id。meal_choice 保留原有“选择”语义，升级时不把历史选择批量转成已吃。 |

B、C 由服务端在轮次终态的事务内应用经核对的变更，按原轮次幂等。表名、字段、迁移和资料页兼容测试属于对应阶段实施设计；上表描述业务含义。

## 事务与恢复

- 消息受理与幂等占位需原子完成，并发规则不能仅靠前端禁用按钮。
- 完成轮次时，将最终消息和结果快照、轮次终态作为一致提交；成功后再向网络发布。
- 框架 session 状态与业务消息的唯一写入责任需明确，禁止双写追加同一历史。若无法共用事务，实施设计需提供可检测、可恢复的一致性策略。
- 单实例重启将遗留 pending 转为可重试的 failed，保存 server_interrupted 错误；执行器超时保存 model_timeout。断线后仍可按原编号查询。
- 菜单下架保留编号和历史卡片，反馈按 food_id，价格按 variant_id 关联。

## 映射与边界

存储记录 → domain → HTTP DTO 分别转换；API ID 为字符串，内部主键类型由迁移设计确定。result_json 保存发布时的卡片事实；Agent 运行对象不直接序列化为前端 DTO。用户清空、日志保存范围以及框架表名称需在实施前确认。

## 请求定位与错误持久化

conversation_turn 还需持久化 request_id；消息经 turn_id 输出 request_id、client_message_id。错误三字段随失败终态一致提交。定位按用户、会话和客户端ID查询，返回两条消息ID、状态、result/error。同 ID 查重先于会话忙碌检查，已存在请求返回 JSON 原状态，不再次执行。

相同反馈 PUT 保留原 updated_at；选择以 (user_id, client_choice_id) 唯一，删除后原 ID 创建返回 choice_deleted，不复活。用户清空时幂等记录的删除依隐私规则确定，不要求无限保留。

聊天中明确选定推荐卡片时，终态事务按会话所有者和卡片中的 food_id、variant_id 写入 meal_choice。助手结果的可选 choice 字段保存当时的回执，供历史和同编号重试读取。任一写入失败时事务整体回滚。用户撤销更新 meal_choice.deleted_at，保留原聊天结果。

菜单字段与导入验收见[菜单存储设计](../../../docs/superpowers/specs/2026-11-20-menu-storage-design.md)。

### 聊天卡片引用

迁移 010 增加 turn_card_reference，按 request_id 保存规范化的 card_ref。仅点击卡片发起的轮次写入引用，事务内验证源消息的账号、会话、餐厅及菜品归属后与 pending 轮次一起提交。同编号重放先比较原引用，再决定返回既有终态或冲突。

### 找餐焦点与加项

meal_search.state_json 增加可选的 focus_restaurant_id、focus_dish、excluded_restaurant_ids，旧记录按空值读取。完成查卡后更新焦点，换店后保存排除集合。展示菜名只用于同款优先；身份、去重和餐厅隔离使用稳定 ID。food.variants_json 的规格可带 addons，每项记录 name、可空 price_yuan 及可选 sources，归属该规格。没有明确适用关系的独立加料商品不参与总价计算。

### 跨会话续餐

明确请求接续旧餐时，按认证账号读取其他会话中最近已完成的找餐及现行条件。确认提示保存在该轮结果中，包含绑定来源会话、条件快照和校园日期的校验标识。下一轮确认时重新比对，跳过已展示的 food_id，再按现行菜单与用户资料复核。新会话的条件与助手终态在同一事务写入。历史 `meal_search.state_json.serving_plan` 是旧实现写入的可选 JSON 字段，已有记录继续保留。Phase 1 单人路径不启用旧 `group` 或 `combo` 的状态，也不把其中的共享预算继承为个人预算。若用户要接续这种历史记录，先确认个人条件再查询。旧 `one` 和 `variety` 对应的单人选择意图可按单人规则处理。

历史 `conversation_turn.result_json.cards[].quantity` 保持可读，随原快照回放，不从当前菜单重算价格或份数。沿用原表与迁移。

本餐找餐状态的可选 JSON 字段 `preference` 保存当餐的肉类偏好，可与主食关键词及预算并存。旧记录缺少该字段时按无此偏好读取。
