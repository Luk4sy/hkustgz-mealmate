# MealMate Web 重构规格

2026-11-23。以 React 分支 `feat/react-web@b4d94aa` 为前端起点，对接 Go 分支 `dev/jingxu@de38bc9`。学生要在手机上完成“说出这餐要求 → 看懂几道候选 → 查位置或换一批 → 选定或撤销”，也可以在桌面继续查看同一账号的历史。

1. [页面、视觉与交互验收](design/spec.md)
2. [接口与页面状态](design/data-model.md)
3. [实施顺序](design/tasks.md)
4. [测试与浏览器验收](design/测试设计.md)

[给 Claude 的可复制任务](Claude前端重构交接.md)

## 从哪里开始

在 React 工作树根运行 `git show de38bc9:docs/specs/开发-spec.md` 阅读对应版本的共享契约，重点看 §4–§6.1 和 §8。这个工作树的共享文件和 Go 实现停在较早提交。可用 `git show de38bc9:hkustgz-mealmate-server/README.md` 查看新版服务的启动方式。开发环境使用已迁移至 008 且有菜单的测试库；浏览器经 Vite 同源代理访问 Go，模型凭据只在后端配置。

登录、资料、会话、SSE 解析、草稿和断线恢复已有实现。React 首版曾用真实校园菜单副本和 Go 的 menu 模式验证出卡与刷新。详情、来源、反馈、用餐选择是此次需要补接的真实业务交互；最新多轮行为和线上模型的页面表现需要重新实测。原型（若本机有 design/MealMate_High_Fidelity_Prototype_v2.html）可参考页面关系。菜品、价格、图片、标签、来源和动作结果均以服务响应为准。

范围聚焦现有校园菜单与后端能力。比较菜品、预算搭餐、地图导航、KFC 实时菜单和营养估算留给后续产品设计。

2026-11-24 增补：跨设备选择列表使用本轮 Go 工作区新增的接口。联调需要包含 GET /api/v1/me/meal-choices 的后端版本；数据与验收步骤见[接口与页面状态](design/data-model.md)及[联调记录](联调交接-2026-11-23.md)。
