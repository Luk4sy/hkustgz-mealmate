# MealMate V2 · Slice 2 导入映射与审批记录

Phase 1 设计送审稿。目标为 11 家餐厅、857 项商品、857 个规格及 18 项 `review_hold`，全部以只读快照、审核表和明确批准的覆盖为依据。[SQLite Schema](MealMate-V2-Database-Schema.md)

## 1. 冻结输入

| 输入 | 作用 | SHA-256 |
| --- | --- | --- |
| 已归档 V1 菜单备份，通过 `--source-db` 指定 | 餐厅、源商品、规格原值和来源字段。 | `4ab1b7f068ba6130ab1573964fbb6d532444b30ef78a547797da5d0510bbed7f` |
| [原始 Inventory](meal-role-review/Meal-Role-Inventory.csv) | 831 个来源商品的审计对照。 | `3458f969e40fad480802a34c412c21ccec410f86574e422b219a964031deb0b5` |
| 冻结审核底稿（审批前） | 857 个商品及规格。854 条 `confirmed`，三条兰州套餐为 `pending` 且角色为空。 | `b87ee0aff68258d5c7ca5bfdd1681c7b4c6eb49afdd2852b2cedd5b24317f429` |
| [现存审核工作表](meal-role-review/Meal-Role-Inventory-Working.csv) | 审批结果已登记的工作副本。用于校验和恢复上面的审批前底稿。 | `c0e68eb0645333abf2246becaaca9b10bb9bf72581028126749224625afe48f9` |
| [Approval Overlay](meal-role-review/Meal-Role-Approval-Overlay.json) | 兰州 3 条待确认记录的正式审批，以及 663 条已确认商品的形态及人数映射。摘要按 §3 的规范化 JSON 口径计算。 | `6d090ba087da423355878e23c1bac72f90783907c84ee3a09ac604214ea37f36` |

源库是当前已归档的静态 SQLite 快照。以只读方式检查摘要、完整性和外键。若以后输入是使用活动 WAL 的文件，先取得 SQLite 一致读备份。导入模拟目标与源路径必须不同，目标必须是尚未存在的新文件。源目录、旧开发库和冻结 CSV 均以只读方式打开。

### 审批前底稿的校验

优先读取匹配 `b87ee0…` 完整摘要的审批前字节。当前磁盘上的工作表匹配 `c0e68e…`，三条兰州套餐已登记确认。已验证可从该副本在内存中恢复审批前字节。具体做法是先校验该副本完整摘要，再将 `LZLM_139`、`LZLM_140`、`LZLM_141` 的 `review_status` 还原为 `pending`，清空 `confirmed_role`，并还原其原备注「负责人确认，按双人套餐记录。保留菜单记录，不作为单人正餐。」。保持列与行顺序，以 UTF-8 BOM、LF 换行和标准 CSV 最少引用规则序列化。恢复字节必须完全匹配 `b87ee0…` 完整摘要，否则停止导入。该校验只读取文件，在内存中完成，现存工作表与审批前冻结文件均保持原始字节。

### 负责人审批记录（Approval Overlay）

独立 JSON 文件通过 `inventory_sha256` 绑定审批前底稿。原有 `approval_id`、顶层 `restaurant_id` 和 `items` 保存兰州三条待确认记录的审批。导入核对原规格和 58、54、65 元的价格，再将三条从 `pending` 转为 `confirmed`，角色为 `unknown`，形态和人数为 `combo / multi_person`。[批准覆盖输入](meal-role-review/Meal-Role-Approval-Overlay.json)

`confirmed_classifications` 用于工作表中已确认的商品，以各行的 `food_id` 和 `restaurant_id` 绑定原记录，仅写入 `item_type` 和 `serving_scope`。

| 商品 | 审核依据 | `item_type` / `serving_scope` | 已确认角色 |
| --- | --- | --- | --- |
| `ZGF_041`、`ZGF_049`、`ZGF_050` | 真功夫工作表备注确认按双人套餐保留 | `combo / multi_person` | `unknown` |
| `F_XLJ_079`–`F_XLJ_082` | 小栗家工作表备注确认按饮品加料保留，原采集备注为「加料」 | `add_on / unknown` | `unknown` |
| `ZS_014_ADDON`–`ZS_019_ADDON` | 中膳工作表逐条记录拆分来源及每份 5 元的加料价格 | `add_on / unknown` | `side_dish` |

在原有 13 条形态映射之后，沙县 Batch 01 记录 25 条审批。全量分类按负责人批准的规则级审批追加 625 条，包含形态置信度 HIGH 98 条和 MEDIUM 527 条，适用人数均为 `unknown`。分类依据、原始复核标记和来源保留在仓库外审批审计 CSV。未获本轮审批的 191 项继续保留 `item_type=NULL` 和 `serving_scope=unknown`，包括中膳 `ZS_004` 及形态置信度 LOW 的 190 项。[审核工作表](meal-role-review/Meal-Role-Inventory-Working.csv)

### 导入优先级

1. **V1 SQLite 源快照**提供餐厅事实、源商品和源规格身份及来源凭据。
2. **审批前冻结 Inventory**提供当前目录名单、拆分、移出、已审核名称、规格记录价和审核底稿。三款兰州套餐仍使用底稿的 `pending` 状态。
3. **Approval Overlay** 按 ID 应用两个映射集合。`confirmed_classifications` 校验商品已确认及归属门店，覆盖两个分类字段。`items` 按原兰州审批规则写入四个审批字段。商品归属、来源、价格、规格和启用状态均来自已核验底稿。完成覆盖后，857 条角色审核状态均为 `confirmed`，共有 666 个唯一商品 ID 获得分类覆盖。完整审批摘要不匹配或记录的前置状态不符时，目标构建失败。

## 2. 行与字段映射

| 目标 | 输入及规则 |
| --- | --- |
| `restaurant` 11 行 | 以 V1 `restaurant.id` 唯一定位，复用 `code`、名称、地址、原营业文本、已解析营业 JSON、采集日期、来源和 `active`。每个工作表行的餐厅 ID、名称和启用标记核对一致。构造时以源库餐厅实体为准。 |
| `food` 保留源 ID 的 788 行 | 按冻结 CSV 的 `food_id` 拷贝当前名称、状态、审核和采集字段。源 SQLite 提供 `code` 和源别名。保留现有餐厅归属，按 `source_food_id` 记录来源。顺带核对保留行与源字段的差异，包括三条已审核改名。 |
| `food` 派生的 69 行 | 使用工作表中新 ID 和已审核的名字。通过 `sources_json[].source_id`、原工作簿摘要与行号唯一关联 34 个源 ID，核对原归属和来源字段。派生 `code=food_id`，保留 `source_food_id`。别名仅继承已明确属于派生商品的值，当前源别名为空。 |
| `food.meal_role` 等审核字段 | `confirmed_role → meal_role`，空角色写 SQL NULL。`review_status`、`review_note`、`review_hold` 保留其各自含义。`food_active → food.active`。初始 `item_type=NULL`、`serving_scope=unknown`。审批覆盖确认兰州三条待确认记录，并填写 663 条已确认记录的商品形态及人数。 |
| `food.source_csv_row`、`food.workbook_sha256` | SQLite 两列各自可空。此次工作簿来源的 857 行均须保留有效的原始行号及摘要，并与源记录核对。未来非 CSV 来源在缺少任一项时写 SQL NULL，使用 `sources_json` 保存可回查的来源 ID 与定位凭据。 |
| `food_variants` 857 行 | 离线展开冻结底稿 `variants_json`，每个元素写一条。取 `variant_id → id`、`food_id`、`name`、数组位置、`active` 和 `price_yuan → price_fen`。同时校验单规格平铺列与数组一致。保留空规格名和原名「份」的区别。生成后由 `food_variants` 统一提供 V2 运行时规格、价格和规格启用状态。 |
| `food_variants.source_variant_id` | 保留 ID 的规格按原 ID 关联。派生规格关联审核来源中唯一的 V1 原规格。所有 34 个派生父记录均有一个原规格。若以后父条目有多个规格，必须有显式映射，否则导入校验失败。 |
| `seed_manifest` | 源数量、目标数量、原始 Inventory 与源库字节摘要、审批前冻结底稿摘要、独立 Approval Overlay 摘要、已写入目录的内容摘要及版本。 |

校对来源时以证据和已审核的源映射为准，新增 ID 的前缀只作复核信号。34 个被替换的原商品及另 9 个移出项在当前目录中没有对应原商品行。子条目拥有独立菜品和规格标识。`831 − 34 − 9 + 69 = 857` 的具体回查表见归档的《Inventory 最终审计与冻结记录》。同名菜保留独立 ID，半份和整份按审核记录分别落库。

导入器的字段白名单按本设计列清单执行。源库与原始快照继续保存未纳入的旧菜品属性，供后续 Dish Knowledge 使用。V1 用户、历史、反馈和会话数据各有自己的生命周期，目标运行表按新库方式初始化。

### 规格价格及证据

- 使用十进制解析规格元价，计算整数分。结果必须精确、非负且在 SQLite 有符号 64 位整数范围内。无法得到合法整分时该次导入失败。缺失是 NULL，真实零价仍为 0。工作表文本价格与 JSON 数字按十进制值校验。
- `price_fen` 保存界面可展示的金额。按本冻结快照的备注核对出 27 个起价规格及 34 个参考价规格，二者无交集。其余 796 个当前规格使用 `listed` 表示具体的记录价。有待核对的真实零价规格也可有具体记录价，但保留其 `review_hold=1`。
- 27 个起价规格的商品 ID 是 `F_XLJ_001`–`005`、`066`–`071`、`074`、`075`、`078` 和 `YL_091`–`103`。34 个参考价规格来自 `ZGF_011`–`044` 连续范围。本批每个商品均只含一个规格。Phase 2 按冻结摘要核对这些明确 ID 及备注，生成价格依据。未知价的合成测试使用 `price_fen=NULL` 和 `price_basis=NULL`。
- 档位变价、追加规格或价格证据修订时按新快照及新审核决定重算规则。可比较预算的价格来自明确的具体规格。起价与参考价按依据展示。
- 中膳六种粿条各 1500 分，六种加料各 500 分，三款双拼饭各 1600 分。沙县和嗦粉馆拆出的规格遵守相应确认价格。既有价从正确的原记录或已审核覆写读出，禁止同名合并或跨规格继承。

## 3. 导入顺序及完整性门

1. 核对审批前冻结摘要与完整审批覆盖摘要。检查空 ID、重复 ID、餐厅及规格归属、未识别的枚举、启用字段、角色与审核状态配对。校验兰州三条处于 `pending`、补录形态的商品均已 `confirmed`。每个集合按其字段白名单和归属验证。遇到未知键、重复记录或来源变化时报错。审计生成的 `review_hold` 继续独立保留。
2. 为未来 Phase 2 准备隔离的新目标文件，开启外键后在一个事务中依次写入餐厅、商品、规格和清单。写入清单后做目标行数、`foreign_key_check`、`quick_check`、规格价格和源引用检查。失败则回滚并放弃临时产物。成功提交并关闭连接后，将已校验的临时文件原子发布到新的目标位置，发布时仍须保证目标不存在。后续启动只读取并验证数据库标识、版本和清单。
3. 按源层 `11 / 831 / 831 / 18` 与目标层 `11 / 857 / 857 / 18` 分别核对餐厅、商品、规格、hold。857 条审核状态均为 `confirmed`。商品形态分布为 597 条 `standalone`、17 条 `add_on`、52 条 `combo` 和 191 条 NULL。适用人数为 6 条 `multi_person`、851 条 `unknown` 和 0 条 `single_person`。价格依据分布为 796 条 `listed`、27 条 `starting_at`、34 条 `reference`。角色分布以最终汇总 CSV 为准。[分类汇总](meal-role-review/Meal-Role-Final-Summary.csv)
4. 源输入摘要使用文件原始字节。批准覆盖摘要使用 JSON 按字典键排序、保留数组次序，以 UTF-8 紧凑序列化为无 BOM 字节后计算 SHA-256。目标 `catalog_sha256` 依次读取 `restaurant`、`food`、`food_variants`。每张表先输出 `[表名, 列名数组]`，再按主键 `BINARY` 升序输出字段值数组，列顺序固定为 Schema 字段表的列名列从上到下。每行写入以 LF 结尾的紧凑 JSON，保留 UTF-8 字符，字段使用 SQLite 读回的 NULL、整数或文本，JSON 文本列仍按原字符串编码。清单和运行状态排除在目录摘要之外。用固定夹具验证摘要复现。

## 4. Phase 2 验收计划

| 阶段 | 验收要点 |
| --- | --- |
| RED | 固定真实基线只读数据与合成异常夹具。先断言三款套餐在底稿为 `pending`，应用覆盖后为 `confirmed`，来源、规格和价格一致。校验目标 857 规则、拆分父子 ID、重复或孤立规格、工作簿来源追溯字段、非 CSV 来源可空、零价与未知价。编写 `TestCatalogSeedIdentity`、`TestDishAndRestaurantFirst`、`TestVerifyAndPublish` 等，证明旧路径缺少新契约。 |
| GREEN | 实现可复跑的新库初始化。用正式 Go SQLite 驱动证明外键、枚举检查、不可越界预算、规格所属餐厅一致，并验证 Catalog 与 Finalizer 的共享读取。用可控模型验证 SQLite 成功提交后才有正式 SSE。 |
| 回归 | 覆盖拆分与旧 ID 移出、同店同名跨规格、错店 ID、停用规格、`review_hold`、多人套餐、加料、15.00 元与 15.01 元边界、起价和参考价、事务内改价及失败回滚。跑 Slice 1 运行层测试和新的管道测试，核对源摘要未变。 |
| 独立验收 | 在另一份临时目标库复跑，核对源/目标计数与摘要、最终选择和发布结果。测试证据按真实快照和合成夹具区分，负责人签收后再推进下一阶段。 |

本稿用于审阅物理表、价格证据与映射细节。Phase 2 批准后再落地导入器和数据库结构。
