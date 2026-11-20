# Web 前端任务拆解

状态：设计级工作分解。当前基线是 Taro 骨架。React Web 工程迁移、业务页面和浏览器验收待实施。依据 [需求](spec.md)、[状态模型](data-model.md) 和 [测试设计](测试设计.md)。精确实现步骤待契约与页面设计确认后编写。

| 编号 | 工作与规划路径 | 负责人 | 依赖 | 完成判定 |
| --- | --- | --- | --- | --- |
| W-T01 | 页面流程、卡片及异常状态设计；冻结共享接口 | Jingxu、DSH | 无 | 设计覆盖 W01–W10，接口示例一致 |
| W-T02 | React + TypeScript + Vite、浏览器请求与前端 CI | DSH | W-T01 | npm run dev 可打开网页；npm ci、npm run typecheck、npm test、npm run build 及 dist/index.html 产物检查通过 |
| W-T03 | 资料表单：src/features/profile、src/pages | DSH | W-T02 | W01，可读回保存结果 |
| W-T04 | 流式解析与状态：src/services、src/features/conversation | DSH | W-T02、事件契约 | W02、W05、W06，跨块解析和恢复可测试 |
| W-T05 | 对话与卡片：src/pages、src/components | DSH | W-T01、W-T04 | W02–W04，完整结果展示 |
| W-T06 | 历史与会话：src/features/conversation | DSH | W-T04 | W07、W09，旧请求不覆盖当前会话 |
| W-T07 | 详情、来源、反馈：src/features、src/components | DSH | W-T05、对应契约 | W08、W10，失败和撤销一致 |
| W-T08 | 桌面与手机浏览器联调及交互评测 | DSH、Jingxu | W-T03–W-T07、后端能力 | W01–W10 有证据，记录环境与差异 |

首个可演示版本覆盖 Web 工程、测试账号登录、读取和首次保存资料、创建会话、发送消息、接收固定回复、刷新后读回历史。开发时浏览器请求同源 /api/v1 和 /healthz，由 Vite 代理到 Go 服务。迁移时同步 npm 锁文件、前端 README 与 CI 前端作业的构建命令和产物检查。

W-T03 与 W-T04 可用共同 fixtures 独立推进；只有真实后端联调成功才能声明业务已接通。fixtures 放置位置随实施计划确定，不建立第二份独立 API 定义。

每个业务任务先验证关键状态测试再实现。正式计划需给出选定测试工具、命令、文件和断言；本表不是安装依赖或启动开发的自动授权。

## 修正的任务覆盖

W-T04 实现 SSE/JSON 解析及有界恢复；W-T06 恢复消息关联ID和历史错误；W-T07 接入反馈/选择契约；W-T08 验证 W12–W16。

W-T07 实现反馈 unconfirmed、按用户持久化的 PendingChoice/ConfirmedChoice、主动恢复与删除重试；W-T08 覆盖 W17–W19，包括真实页面重建与本地存储故障。
