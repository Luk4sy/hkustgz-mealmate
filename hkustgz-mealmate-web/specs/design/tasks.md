# 小程序任务拆解

状态：设计级工作分解。W-T02 的 Taro 工程与健康检查适配已建立，业务网络层和真机验收尚未完成。依据 [需求](spec.md)、[状态模型](data-model.md) 和 [测试设计](测试设计.md)。精确实现步骤待契约与页面设计确认后编写。

| 编号 | 工作与规划路径 | 负责人 | 依赖 | 完成判定 |
| --- | --- | --- | --- | --- |
| W-T01 | 页面流程、卡片及异常状态设计；冻结共享接口 | Jingxu，Rihan 参与 | 无 | 设计覆盖 W01–W10，接口示例一致 |
| W-T02 | Taro 工程与网络适配：src/services | Rihan | W-T01 | 微信开发者工具可运行，配置与凭据分离 |
| W-T03 | 资料表单：src/features/profile、src/pages | Rihan | W-T02 | W01，可读回保存结果 |
| W-T04 | 流式解析与状态：src/services、src/features/conversation | Rihan | W-T02、事件契约 | W02、W05、W06，跨块解析和恢复可测试 |
| W-T05 | 对话与卡片：src/pages、src/components | Rihan | W-T01、W-T04 | W02–W04，完整结果展示 |
| W-T06 | 历史与会话：src/features/conversation | Rihan | W-T04 | W07、W09，旧请求不覆盖当前会话 |
| W-T07 | 详情、来源、反馈：src/features、src/components | Rihan | W-T05、对应契约 | W08、W10，失败和撤销一致 |
| W-T08 | 后端联调、真机与交互评测 | 两人 | W-T03–W-T07、后端能力 | W01–W10 有证据，记录环境与差异 |

W-T03 与 W-T04 可用共同 fixtures 独立推进；只有真实后端联调成功才能声明业务已接通。fixtures 放置位置随实施计划确定，不建立第二份独立 API 定义。

每个业务任务先验证关键状态测试再实现。正式计划需给出选定测试工具、命令、文件和断言；本表不是安装依赖或启动开发的自动授权。

## 修正的任务覆盖

W-T04 实现 SSE/JSON 解析及有界恢复；W-T06 恢复消息关联ID和历史错误；W-T07 接入反馈/选择契约；W-T08 验证 W12–W16。

W-T07 实现反馈 unconfirmed、按用户持久化的 PendingChoice/ConfirmedChoice、主动恢复与删除重试；W-T08 覆盖 W17–W19，包括真实页面重建与本地存储故障。
