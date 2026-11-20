# HKUSTGZ MealMate

AIAA5032 课程项目：面向香港科技大学（广州）学生的个性化用餐推荐 Agent。通过手机和桌面浏览器，结合用户喜好、忌口、预算和校园菜单，提供菜品推荐、多轮追问与反馈。

## 技术栈

- 前端目标：React + TypeScript + Vite
- 后端：Go + tRPC-Agent-Go，Agent 集成在后端服务内
- 数据：SQLite + Python 离线数据管道
- 模型：DeepSeek，结合 MCP 与领域 Skills

## 目录

```text
hkustgz-mealmate-web/      # Web 前端
hkustgz-mealmate-server/   # 后端与 Agent
pipeline/                 # 数据处理
docs/                     # 共享规范与开发分工
```

## 开发文档

- [共享 Spec](docs/specs/开发-spec.md)
- [前端 Specs](hkustgz-mealmate-web/specs/README.md)
- [后端 Specs](hkustgz-mealmate-server/specs/README.md)
- [开发分工](docs/开发分工.md)
- [AI 开发规则](AGENTS.md) · [团队 AI 协作规范](docs/AI协作规范.md)
- [CI 使用说明](docs/CI使用说明.md)：push / PR 自动执行基础检查。

## 开发进度 · 2026-11-20

后端单轮菜单推荐已通过独立复测，对应 `dev/jingxu` 的 `22e0f0e`。15 个业务接口覆盖测试账号、个人资料、菜单搜索与详情、会话与历史、菜品反馈和用餐选择。

- **推荐。** `menu` 模式从 SQLite 菜单选菜，`deepseek` 模式通过 tRPC-Agent-Go 调用菜单工具。Go 在出卡前复核营业时段、预算和账号条件。目标为三道，只有一两道合格时返回实际菜品并说明原因。少选或所选菜品失效时最多重选一次。
- **对话。** 后台异步执行，浏览器通过 SSE 接收处理进度、增量正文和最终卡片。临时数据库上的正式 HTTP 复测已验证断线读回、同编号重试以及成功和失败轮次的历史一致性。模型工具调用使用本地模拟供应商验证。Go 全量竞态测试、构建、数据库脚本测试和文档检查均已通过。
- **下次接续。** DSH 用 React 第一版连接 `MEALMATE_AGENT_MODE=menu` 的后端。用测试账号填写资料，输入“午饭 15 元以内吃什么”，检查正文逐段出现、卡片价格与候选不足提示，再刷新核对历史。后端下一步用真实 DeepSeek 验证选菜质量和重选延迟；多轮追问留待后续开发。

启动、测试与构建命令见 [后端说明](hkustgz-mealmate-server/README.md) 和 [前端说明](hkustgz-mealmate-web/README.md)。当前 CI 仍构建原 Taro 骨架，切换 Web 产物是前端迁移的一部分。
