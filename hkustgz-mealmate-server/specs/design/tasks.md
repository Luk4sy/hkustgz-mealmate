# 后端任务拆解

状态：设计级工作分解，全部未开始。不是可直接执行的实施计划；先冻结 [spec](spec.md) 和 [数据模型](data-model.md)，再用 Superpowers writing-plans 写具体签名、步骤和命令。

路径相对后端工程；每个开发任务先写能暴露业务问题的测试，再实现并提交。fake 与真实外部服务的验证分开记录。

| 编号 | 工作与规划位置 | 负责人 | 依赖 | 完成判定 |
| --- | --- | --- | --- | --- |
| S-T01 | 冻结共享契约、登录、恢复与数据删除决策 | 两人 | 无 | 阻塞项有结论，前后端示例一致 |
| S-T02 | Go 工程、配置、SQLite、迁移与装配：cmd/server、internal/platform | 两人 | S-T01 | 本地启动和迁移可验证，配置缺失有明确错误 |
| S-T03 | 身份与资料：internal/user | Rihan | S-T02 | S01，测试覆盖跨用户访问 |
| S-T04 | 菜单查询与核对：internal/menu | Jingxu | S-T02、数据样本 | S02–S04，规格与价格映射正确 |
| S-T05 | 会话、轮次、幂等、历史：internal/conversation | Rihan | S-T03 | S05–S08、S11 的存储和并发部分 |
| S-T06 | Agent 编排、工具封装：internal/agent | Jingxu | S-T04、S-T05 | S02–S08，先 fake 再授权验证模型 |
| S-T07 | 反馈与选择：internal/feedback | Rihan | S-T03、S-T04 | S09，重复提交与撤销一致 |
| S-T08 | HTTP 与流式事件装配 | 两人 | S-T05–S-T07 | 事件和历史一致，断线不重复执行 |
| S-T09 | MCP 与 Skills 适配 | Jingxu | S-T06、适配器决策 | S10，失败保留合格部分或解释不足 |
| S-T10 | 两端联调与系统评测 | 两人 | S-T08、S-T09、数据版本 | 全部验收有证据；固定流程对照及成本记录 |

S-T04 与用户业务可基于约定数据并行；S-T08 不另建 Agent HTTP 服务。KFC 后续单独形成任务，不能把历史快照当作已接通实时接口。
