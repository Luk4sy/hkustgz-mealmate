# MealMate V2 · Slice 2 SQLite Schema 设计

Phase 1 设计送审稿。商品字段批准范围为现有八种 `meal_role`、新增 `item_type` 和 `serving_scope`。本文提出具体存储及约束，Phase 2 开工需另行批准。[ER 图](MealMate-V2-ER-Diagram.md) · [导入映射与审批记录](MealMate-V2-Import-Mapping.md)

## 1. 核实的工程基线

| 证据 | 对本设计的影响 |
| --- | --- |
| V1 实库有 11 家餐厅、831 道商品和 831 条 JSON 规格。规格对象是 `variant_id / name / price_yuan / active`。冻结工作表有 857 道商品、857 条同形状规格。 | 保留餐厅和商品的稳定 ID、来源和启用标记。既有规格 ID 按原值搬入 V2，派生规格沿用已审核 ID。 |
| Go `internal/menu` 的 `LookupDish` 和 `ReadDetail` 读取 `food.variants_json`。`matchingVariants` 检查餐厅、商品、规格启用与 `review_hold`，价格使用 `PriceFen` 转为整分。 | 复用 ID、价格含义、营业解释与可空字段读法。V2 查询先按商品和规格行筛选，再用整数分核验预算。 |
| 本分支的 `internal/v2` 已含 Slice 1 运行层和开发入口。实施计划中的 `internal/v2/catalog` 和餐饮 Finalizer 属于 Slice 2 待实现路径。 | 本文定义 V2 接入，尚无现成 V2 Catalog 查询可切换。Go 代码和公共 HTTP 契约由后续阶段处理。 |

[现有 V1 结构](../../hkustgz-mealmate-server/migrations/001_menu.sql) · [Go Catalog 读取](../../hkustgz-mealmate-server/internal/menu/catalog.go) · [规格与价格核验](../../hkustgz-mealmate-server/internal/menu/detail.go) · [Slice 1 存储](../../hkustgz-mealmate-server/internal/v2/runs/store.go) · [Slice 2 实施计划](MealMate-V2-Implementation-Plan.md)

### 物理存储选择

V2 保留 `restaurant` 与 `food`，增加 `food_variants` 和已规划的单批次 `seed_manifest`。规格独立成行可让 SQLite 直接保证全局规格 ID 唯一、规格必有所属商品，并允许预算索引覆盖相应规格。`food_variants` 是 V2 运行时规格、价格和规格启用状态的唯一来源。V1 `food.variants_json` 与冻结 CSV 中的源规格 JSON 用于离线导入和审计。Go 从 `food_variants` 组装接口规格数组。[技术设计 §2](MealMate-V2-Technical-Design.md#2-数据库初始化与复用)

原始营业和采集证据使用已有 JSON 字段形态。Phase 2 使用商品的原始分类 `category` 与已有别名 `aliases_json`。规范分类、区域和中英别名的 `catalog_map` 归入 Slice 5 的目录扩展。商品审核直接保留在商品行，批准记录留在导入清单。后续 Dish Knowledge、商品数量描述、偏好和约束执行保持各自的阶段。[技术设计 §2](MealMate-V2-Technical-Design.md#2-数据库初始化与复用)

## 2. 核心表

约定：ID 和编码以原大小写及字节值保留。主键显式 `NOT NULL`。必填文本检查去除两端空白后非空。标志列为 `INTEGER NOT NULL CHECK (... IN (0,1))`。JSON 数组列使用 `TEXT NOT NULL DEFAULT '[]'`，做有效 JSON 与数组形状检查，元素结构由导入器核对。

### `restaurant`

| 字段 | 类型和约束 | 用途 |
| --- | --- | --- |
| `id` | TEXT，主键 | 继承 V1 的餐厅 ID。 |
| `code` | TEXT，非空且唯一 | 保存源编码。 |
| `name` | TEXT，非空 | 展示名称，允许同名餐厅。 |
| `location`, `hours_raw`, `dayparts_raw`, `notes` | TEXT，可空 | 原地址、营业时段文本及采集备注。 |
| `collected_on`, `verified_on` | TEXT，可空 | 源记录日期。继承 V1 文本，在导入时校验受支持格式。 |
| `hours_json`, `closed_weekdays_json`, `sources_json` | JSON 数组列 | 周营业时段、休息日、来源证据。无有效营业证据对应未知营业状态。 |
| `active` | INTEGER，布尔，默认 1 | 只控制餐厅实体启用。 |

### `food`

| 字段 | 类型和约束 | 用途 |
| --- | --- | --- |
| `id` | TEXT，主键 | 审核工作表的 `food_id`。 |
| `code` | TEXT，非空且唯一 | 原商品沿用 V1 的 `code`，派生商品采用已冻结的新 ID 作为编码。 |
| `restaurant_id` | TEXT，非空，外键到 `restaurant(id)` | 商品所属门店。 |
| `name` | TEXT，非空 | 当前审核名称，同店同名可有不同 ID。 |
| `category` | TEXT，可空 | 原始菜单类目。原始分类为空时存 NULL。 |
| `image_url`, `collector_notes`, `source_raw` | TEXT，可空 | 商品图及原始采集信息。无可用图片时由读取层给占位。 |
| `aliases_json`, `sources_json` | JSON 数组列 | 沿用源别名和来源对象。当前冻结源别名为空。 |
| `source_food_id` | TEXT，可空，本次导入必填 | V1 源商品 ID。保留行指向自己，派生行指向父条目。源 ID 经导入器核对，允许父条目从当前菜单移出。 |
| `source_csv_row` | INTEGER，可空，非空时必须是正整数 | 已记录的原始 CSV 行号。多个派生行可共享。 |
| `workbook_sha256` | TEXT，可空，非空时必须是 64 个小写十六进制字符 | 已记录的源工作簿 SHA-256，与 `sources_json` 一起回查。 |
| `meal_role` | TEXT，可空，八类枚举 | `main_meal`、`staple`、`beverage`、`snack`、`side_dish`、`condiment`、`non_food`、`unknown`。 |
| `item_type` | TEXT，可空 | `standalone`、`add_on`、`combo`。缺少已批准证据时为 NULL。 |
| `serving_scope` | TEXT，非空，默认 `unknown` | `single_person`、`multi_person`、`unknown`。 |
| `review_status` | TEXT，非空，默认 `pending` | `pending` 或 `confirmed`，见状态约束。 |
| `review_note` | TEXT，可空 | 既有负责人结论和来源说明。批准覆盖可以附审核引用。 |
| `review_hold` | INTEGER，布尔，非空，导入显式填写 | 来源核对标记。分类确认、餐厅启用和 `review_hold` 各自独立。 |
| `active` | INTEGER，布尔，默认 1 | 只控制商品实体启用。 |

这两个来源字段在表结构上分别可空。当前 857 条全部来自已核对的工作簿，导入器要求两列都有值且与原条目一致，包含 69 条从原条目拆出的商品。未来从 API 等来源采集时，用 `sources_json` 记录稳定、可核对的来源标识和定位凭据，缺少的 CSV 行号或工作簿摘要存 SQL NULL。

### `food_variants`

| 字段 | 类型和约束 | 用途 |
| --- | --- | --- |
| `id` | TEXT，主键 | 规格 ID 全局唯一。 |
| `food_id` | TEXT，非空，外键到 `food(id)` | 归属一项商品，门店由商品外键得出。 |
| `name` | TEXT，可空 | 规格名，保留原值。空名用 NULL，读取层可把「份」视为无展示名称。 |
| `position` | INTEGER，非空，0 或正整数，`UNIQUE(food_id,position)` | 源规格数组中的下标。稳定排序与迁移回查使用。 |
| `price_fen` | INTEGER，可空，0 或正整数 | 记录价，单位人民币分。NULL 表示无价，0 表示有证据的零价。 |
| `price_basis` | TEXT，可空 | 此稿提出的规格级价格证据属性。枚举为 `listed`（具体记录价）、`starting_at`（起价）、`reference`（参考价）。无价时 NULL。 |
| `active` | INTEGER，布尔，默认 1 | 只控制该规格启用。 |
| `source_variant_id` | TEXT，可空，本次导入必填 | 原规格 ID。派生规格仍可追溯到原条目相应规格。 |

保留来源层中的原始 JSON。当前快照没有规格内加价或额外规格对象。中膳及饮品店的独立加料是各自的商品及规格。组合价格只使用该组合对应规格自身的记录价。

### `seed_manifest`

| 字段 | 类型和约束 | 用途 |
| --- | --- | --- |
| `id` | INTEGER，主键，`CHECK(id=1)` | 新库单一清单。 |
| `schema_version` | INTEGER，非空，正整数 | 与 V2 Catalog 可读版本核对，具体编号由 Phase 2 实施时登记。 |
| `source_db_sha256`, `source_inventory_sha256`, `inventory_sha256`, `approved_overlay_sha256`, `catalog_sha256` | TEXT，非空，各是 64 个小写十六进制字符 | 源 SQLite、原始 CSV、三条兰州套餐仍为 `pending` 的冻结工作表、独立批准覆盖与目标目录的摘要。摘要口径见导入映射。 |
| `source_counts_json`, `target_counts_json` | TEXT，非空，有效 JSON object | 固定记录 `restaurants / foods / variants / review_hold` 的非负整数计数。 |

## 3. 约束与最小索引

- 两级外键采用 `ON DELETE RESTRICT ON UPDATE RESTRICT`。连接通过 DSN 开启外键，导入及 Go 连接逐一验证。以启用状态表达停售，稳定 ID 留作历史引用。
- 审核状态的关键检查为 `(review_status='confirmed' AND meal_role IS NOT NULL) OR (review_status='pending' AND meal_role IS NULL)`。两种状态和八类角色分别做枚举检查。`item_type` 为 NULL 或三个值之一，`serving_scope` 非空且必须为三个值之一。
- 价格检查要求 `price_fen IS NULL` 与 `price_basis IS NULL` 同时成立，或两列均非空且分别符合非负整数及枚举约束。价格、顺序和非空来源行号都检查 SQLite 整数存储类型。非空工作簿摘要检查十六进制格式。校验小数精度在导入时先于 SQL 写入。
- 保留菜单查询索引 `food_by_restaurant_name (restaurant_id,name,id)`，用于门店菜单、排序及按菜归属校验。`food_variants(food_id,position)` 的唯一索引同时支持按菜读规格。`food_variants(id)` 主键支持 Finalizer 精确重读。
- 预算查询建议用部分索引 `food_variants_by_listed_price (price_fen,food_id,id)`，谓词为 `active=1 AND price_basis='listed' AND price_fen IS NOT NULL`。用 Phase 2 的 `EXPLAIN QUERY PLAN` 验证收益。11 家门店与 857 道商品的规模先沿用现有名称/别名查询，索引额外增长按验证结果决定。

### NULL、unknown 与 pending

| 情况 | 含义 | 例子 |
| --- | --- | --- |
| `item_type IS NULL` | 售卖形态没有批准的结构化值。 | 已确认是主食，但尚未核对能否独立购买。 |
| `meal_role='unknown'` | 已复核的角色值，可能是证据不足或八类中的兼容记录。 | 兰州三款双人套餐用 `unknown`，同时有 `combo / multi_person`。 |
| `serving_scope='unknown'` | 份数无明确结构化结论。 | 一款加料记录了价格，人数没有记录。 |
| `review_status='pending'` | 还没有确认角色，`meal_role` 必须为 SQL NULL。 | 后续导入的待审核商品。 |
| `price_fen IS NULL` | 规格缺少记录价。 | 与明确为零元的商品分开处理。 |
| `review_hold=1` | 仍有源库核对事项。 | 已确认正餐可以继续挂 hold，且不能进入推荐。 |

## 4. Go 查询与发布

| 读取 | 契约 |
| --- | --- |
| Explore / 菜单事实查询 | 使用结构化餐厅、商品和规格标识直查菜单。默认公开读取要求餐厅与商品启用、`review_hold=0`、有至少一个启用规格。未知售价按缺失显示，起价和参考价用对应标签。明确收录的双人套餐和加料可按目录政策展示。 |
| 推荐候选 | 要求三层启用、`review_hold=0`、`review_status='confirmed'`、`meal_role='main_meal'`。剔除已知的 `add_on`、`multi_person`。形态 NULL 或人数 unknown 时沿用已人工确认的一人正餐口径。带硬预算时使用具体规格的 `listed` 价格及整数分比较。营业按 `Asia/Shanghai`、目标日和已记录营业安排核验。 |
| Finalizer | 将 `restaurant_id + food_id + variant_id` 同时传入 V2 Catalog 读取。在同一短事务内验证 `v.id=? AND v.food_id=f.id AND f.id=? AND f.restaurant_id=r.id AND r.id=?`，重读角色、价格、三层状态、原依据及营业字段。金额变化、规格移店或失效等按现有 Run 纠正规则处理。正文和卡片共用该次核验结果，成功提交后才发布。 |
| 旧实现兼容 | V1 继续使用现有 SQL 和 JSON。V2 Catalog 复用 `QueryContext` / `QueryRowContext` 读取形状，可由 `*sql.DB` 或当前 `*sql.Tx` 调用。兼容 API 如需元字段，在序列化边界格式化整数分。 |

一人推荐资格与 SQL 表的有效存储分别测试。价格证据字段及单独规格表是本轮送审的两项实现选择。Phase 2 需验证 SQLite 驱动约束、事务内读取、查询索引，以及 Go 对稳定 ID 和可空价格的读写行为。启动入口需要目标库版本与已提交的 `seed_manifest`。Slice 1 应用 ID 和现有运行表属于独立边界，本设计不借用旧库识别作为目录就绪依据。
