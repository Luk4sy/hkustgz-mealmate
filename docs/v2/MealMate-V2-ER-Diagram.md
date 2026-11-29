# MealMate V2 · Slice 2 ER 图

Phase 1 设计送审稿。图中的表名是建议的 V2 SQLite 实体。现有 V1 读取使用 `restaurant`、`food` 和 `food.variants_json`。V2 复用前两张表的身份、营业、来源和启用结构，将规格变为可直接核验的关系行。[表结构与约束](MealMate-V2-Database-Schema.md) · [导入映射](MealMate-V2-Import-Mapping.md)

```mermaid
erDiagram
    RESTAURANT ||--o{ FOOD : offers
    FOOD ||--o{ FOOD_VARIANTS : has

    RESTAURANT {
        text id PK
        text code UK
        text name
        text location
        text hours_json
        text closed_weekdays_json
        text sources_json
        integer active
    }
    FOOD {
        text id PK
        text code UK
        text restaurant_id FK
        text name
        text category
        text meal_role
        text item_type
        text serving_scope
        text review_status
        integer review_hold
        text source_food_id
        text sources_json
        integer active
    }
    FOOD_VARIANTS {
        text id PK
        text food_id FK
        text name
        integer position
        integer price_fen
        text price_basis
        text source_variant_id
        integer active
    }
    SEED_MANIFEST {
        integer id PK
        integer schema_version
        text source_db_sha256
        text inventory_sha256
        text approved_overlay_sha256
        text catalog_sha256
    }
```

| 图中名 | SQLite 表名 | 关系与边界 |
| --- | --- | --- |
| `RESTAURANT` | `restaurant` | 一家店可有零道或多道商品。商品有且仅有一家店。 |
| `FOOD` | `food` | 一道商品可有零个或多个规格，当前 857 道每道一个。没有启用规格时，商品无法生成推荐卡。 |
| `FOOD_VARIANTS` | `food_variants` | 每条规格属于唯一商品。价格和规格启用状态都存于该行。门店身份通过商品外键获得。 |
| `SEED_MANIFEST` | `seed_manifest` | 整批导入的校验清单。其输入和产物由摘要关联。 |

`source_food_id` 和 `source_variant_id` 用于回查冻结源快照。父记录经过拆分后可以从当前菜单移出，来源 ID 仍保留并由导入器比对源快照。V2 查询使用 `restaurant.id → food.restaurant_id → food_variants.food_id`，规格、价格和规格启用状态统一读 `food_variants`。同名菜、同菜不同规格和历史卡片通过稳定 ID 区分。

只读 Explore 和 Agent 查询共用 Catalog。Finalizer 在同一提交事务内重读该关系链，核对精确的餐厅、商品和规格，成功提交后才发布正文与卡片。[V2 技术设计](MealMate-V2-Technical-Design.md)
