# MealMate Server

Go + tRPC-Agent-Go 后端工程，提供用户身份、资料、会话、反馈、菜单查询、Agent 推荐和对话进度接口。

用户业务与 Agent 在同一 Go 工程内分模块，通过 Go 接口调用，共同部署为一个服务，使用一个 SQLite 文件。前端通过 HTTP JSON 与对话事件流访问。

Rihan 负责用户业务；Jingxu 负责推荐工具、Agent、MCP 与 Skills。双方共同确定接口及会话衔接。

开发依据：[Spec](../docs/specs/开发-spec.md)、[分工](../docs/开发分工.md)。本目录目前只有工程说明；Go 模块、依赖和实现按后续实施计划初始化。

## 工程 Specs

从 [Specs 入口](specs/README.md) 阅读需求验收、数据模型、任务拆解和测试设计。当前均为设计文档，代码路径是规划路径。
