# HKUSTGZ MealMate

AIAA5032 课程项目：面向香港科技大学（广州）学生的个性化用餐推荐 Agent。通过微信小程序，结合用户喜好、忌口、预算和校园菜单，提供菜品推荐、多轮追问与反馈。

## 技术栈

- 前端：Taro 微信小程序
- 后端：Go + tRPC-Agent-Go，Agent 集成在后端服务内
- 数据：SQLite + Python 离线数据管道
- 模型：DeepSeek，结合 MCP 与领域 Skills

## 目录

```text
hkustgz-mealmate-web/      # 小程序
hkustgz-mealmate-server/   # 后端与 Agent
pipeline/                 # 数据处理
docs/                     # 共享规范与开发分工
```

## 开发文档

- [共享 Spec](docs/specs/开发-spec.md)
- [前端 Specs](hkustgz-mealmate-web/specs/README.md)
- [后端 Specs](hkustgz-mealmate-server/specs/README.md)
- [开发分工](docs/开发分工.md)
- [CI 使用说明](docs/CI使用说明.md)：push / PR 自动执行基础检查。

目前已完成项目结构与设计文档，应用代码待实现。启动与测试说明将在工程初始化后补充。
