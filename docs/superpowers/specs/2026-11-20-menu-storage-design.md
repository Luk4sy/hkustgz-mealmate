# MealMate 首版菜单存储设计

本阶段 SQLite 只建 restaurant 和 food 两张菜单表。忌口判断留待后续设计；没有判定依据时保留未知。小程序接口和历史卡片沿用共享契约。

## 工作簿与导入边界

| 工作表 | 读取方式 |
| --- | --- |
| 餐厅信息 | 11 家。按餐厅编号取名称、位置、营业时段、供应餐次、已有来源、采集日期、最后核验日期和补充说明。带“待补”的列已有实际值。 |
| 菜单明细 | 831 行，831 个不同菜品编号。作为首版菜单事实输入。按餐厅编号关联，名称仅用于校验。 |
| 待核对 | 491 条问题：缺少来源 437、同店同名 35、疑似下架 13、非菜品候选 5、价格需核实 1。同一行可关联多个问题，核对明细继续由工作簿维护。 |
| 原始数据 | 831 行，作为原始输入留档，以菜品编号和源 CSV 行号交叉核对。 |
| 采集概览 | 用作对账摘要。记录数、空值和问题数从实际明细重新计算。 |

## 字段字典

除标注可空的字段外均必填。JSON 字段以 SQLite TEXT 保存并校验 JSON 形状；空集合写 []。外部 ID 均为稳定字符串，更新、排序或下架后保留。

| 表 | 字段 | 类型和含义 |
| --- | --- | --- |
| restaurant | id、code、name | TEXT；id 主键，code 唯一，对应 Excel 餐厅编号 |
| restaurant | location、hours_raw、dayparts_raw、notes | TEXT 可空，分别保存位置、营业和餐次原文、备注 |
| restaurant | collected_on、verified_on | TEXT 可空，保留原日期精度 |
| restaurant | hours_json、closed_weekdays_json | TEXT 数组。每段含适用星期、起止分钟、可空餐次和解析状态。停业星期用 1 至 7 表示周一至周日 |
| restaurant | sources_json、active | TEXT 来源数组；INTEGER 启用标记，限 0 或 1 |
| food | id、code、name、restaurant_id | TEXT；id 主键，code 唯一，对应工作簿菜品编号；restaurant_id 外键。同名菜可分别保存 |
| food | category、ingredients_raw、method_raw、image_url、collector_notes、source_raw | TEXT 可空，对应分类、食材、做法、图片、备注和菜品来源原文 |
| food | variants_json | TEXT 数组，每项含 variant_id、name（可空）、price_yuan（可空）、active。独立规格可附来源。首轮一条菜品对应一个规格 |
| food | aliases_json、tags_json、sources_json | TEXT 数组。别名为字符串；标签保留标签名、来源、依据和版本；证据保留稳定 source_id、类型、名称、URL 或定位、采集日期及适用范围 |
| food | source_csv_row、workbook_sha256 | INTEGER 正整数和 TEXT 摘要，定位本版文件和原始记录 |
| food | review_hold、active | INTEGER，均限 0 或 1。review_hold 由表格未解决的阻断问题计算，active 表示菜品是否启用 |

## 一道菜如何存规格

北方家宴的南瓜小米粥 F_BF_059 在工作簿中为“碗”、3.50 元。其 variants_json 如下。

```json
[{"variant_id":"F_BF_059:base","name":"碗","price_yuan":3.5,"active":true}]
```

规格编号全局唯一，首个规格沿用稳定的 :base 编号，新增规格分配独立固定编号。导入校验唯一性和归属，金额以非负元价浮点数保存，最多两位小数。按共享契约将每个有效规格的元价与预算逐项转换为整数分再计算，等于预算通过；未知价格保留 NULL（JSON 内为 null）。下架规格保留原编号并停用。选择接口仍校验 food_id 与 variant_id 的关系，历史卡片保留当时的名称、价格和来源。

## 导入和查询验收

- 按稳定 code 在单个事务中新增或更新，重复导入同一文件时保持记录数量、ID 和内容一致。校验失败整批回滚并报告原行。新文件缺行先核实，避免破坏历史引用。
- 核对明细保留在 Excel。导入时按菜品汇总未解决的疑似下架、非菜品候选、价格需核实三类问题，任一存在就设 review_hold=1。Baiyi 和 Rihan 在工作簿更正事实并更新待核对清单后重新导入。确认属于餐具或已下架的条目须同时停用，再解除待核对标记。
- 首版验收为 11 家餐厅、831 条菜品和 831 个内嵌规格，18 条菜品标记暂缓，其余 813 条再按业务条件筛选。758 条缺规格名的记录保留实际价格。437 条缺菜品来源的记录保留缺失状态；餐厅级证据明确标注层级。
- 按 Asia/Shanghai 本地时间和左闭右开时段判断营业。无星期限定默认七天；明确停业日优先。有时段的北方家宴周日 12:00 营业、14:00 午餐结束，中膳周末关闭。时段缺失或无法解析时返回未知。
- 按菜名、别名、标签检索，按 food.id 关联偏好与排除项。用户要求避免某种食材时，只有该项有依据的不含结论才通过；缺失、不确定、含有均排除。无匹配候选与读取失败分别返回。
