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

后端已接通 15 个业务接口，对话返回固定回复。DSH 接手 Web 实现，首个里程碑是在浏览器用测试账号登录、收发消息、刷新后读回历史。

启动、测试与构建命令见 [后端说明](hkustgz-mealmate-server/README.md) 和 [前端说明](hkustgz-mealmate-web/README.md)。当前 CI 仍构建原 Taro 骨架，切换 Web 产物是前端迁移的一部分。
