# MealMate 数据管道

Rihan 负责的离线 Python 数据处理目录，用于菜单清洗、稳定编号与更新、标签和忌口三态推断、数据质量报告。处理后的数据交付 Go 后端查询。

Baiyi 提供补充后的 Excel、来源证据、人工核对结果和待确认项；Rihan 负责脚本实现、版本化数据与后端导入，开发分支可使用 `feat/menu-import`。

开发依据：[Spec](../docs/specs/开发-spec.md)、[分工](../docs/开发分工.md)。脚本和依赖按后续实施计划初始化。
