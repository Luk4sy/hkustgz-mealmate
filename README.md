# HKUSTGZ MealMate

面向香港科技大学（广州）学生的个性化用餐 Agent，通过微信小程序查询真实校园菜单并推荐具体菜品。

## 从这里开始

1. [开发 Spec](docs/specs/开发-spec.md)：范围、产品规则、接口草案和验收场景。
2. [开发分工](docs/开发分工.md)：三位成员的责任和交接边界。

工程级规范：[后端 Specs](hkustgz-mealmate-server/specs/README.md) · [小程序 Specs](hkustgz-mealmate-web/specs/README.md)。

## 技术路线

- 前端：Taro 微信小程序。
- 后端：Go + tRPC-Agent-Go，单业务服务。
- 数据：SQLite；Python 离线清洗、打标和评测统计。
- 模型与外部知识：DeepSeek，Search/Fetch 经 MCP 接入，配合两个领域 Skill。

## 目录规划

```text
hkustgz-mealmate/
├── README.md
├── .gitignore
├── hkustgz-mealmate-server/   # Go 业务后端与 Agent
├── hkustgz-mealmate-web/      # Taro 微信小程序
├── pipeline/                 # 离线数据处理
└── docs/
    ├── 开发分工.md
    └── specs/
        └── 开发-spec.md
```

一个 Git 仓库包含前后端两个独立工程，各自管理依赖、开发与构建，通过 HTTP 接口通信。`hkustgz-mealmate-web` 的目标是微信小程序。Agent 在 `hkustgz-mealmate-server` 内按模块组织，通过 Go 接口与用户业务协作，共同部署为一个服务并使用一个 SQLite 文件。

目录已建立并提供职责说明，应用配置与代码待实施计划落地；后续按需建立 `eval/`。

## 开发状态

2026-10-30：Proposal 已提交；校园菜单已采集，等待补充核对；KFC 数据接入单独推进。资料、对话和卡片的范围已确认，动作进度流式展示，完整卡片和理由核对后整体返回。Spec 中具体接口字段与协议细节待审阅冻结。

旧项目保留在 `../AIAA5032/project/`，用于查阅提案、采集材料和历史验证；本仓库使用新的独立 Git 历史，旧代码、数据库结构与任务计划不自动成为本项目实现依据。

开发前先完成 spec 审阅和实施计划。资料与反馈按用户隔离；密钥通过本地环境配置提供，禁止提交。文档变更按已授权范围进行，一次提交，不 push、不合并 main，除非负责人明确要求。
