CREATE TABLE restaurant (
    id TEXT PRIMARY KEY NOT NULL CHECK (trim(id) <> ''),
    code TEXT NOT NULL UNIQUE CHECK (trim(code) <> ''),
    name TEXT NOT NULL CHECK (trim(name) <> ''),
    location TEXT,
    hours_raw TEXT,
    dayparts_raw TEXT,
    notes TEXT,
    collected_on TEXT,
    verified_on TEXT,
    hours_json TEXT NOT NULL DEFAULT '[]' CHECK (json_type(hours_json) = 'array'),
    closed_weekdays_json TEXT NOT NULL DEFAULT '[]' CHECK (json_type(closed_weekdays_json) = 'array'),
    sources_json TEXT NOT NULL DEFAULT '[]' CHECK (json_type(sources_json) = 'array'),
    active INTEGER NOT NULL DEFAULT 1 CHECK (active IN (0, 1))
);

CREATE TABLE food (
    id TEXT PRIMARY KEY NOT NULL CHECK (trim(id) <> ''),
    code TEXT NOT NULL UNIQUE CHECK (trim(code) <> ''),
    restaurant_id TEXT NOT NULL REFERENCES restaurant(id) ON UPDATE RESTRICT ON DELETE RESTRICT,
    name TEXT NOT NULL CHECK (trim(name) <> ''),
    category TEXT,
    image_url TEXT,
    collector_notes TEXT,
    source_raw TEXT,
    aliases_json TEXT NOT NULL DEFAULT '[]' CHECK (json_type(aliases_json) = 'array'),
    sources_json TEXT NOT NULL DEFAULT '[]' CHECK (json_type(sources_json) = 'array'),
    source_food_id TEXT,
    source_csv_row INTEGER CHECK (source_csv_row IS NULL OR (typeof(source_csv_row) = 'integer' AND source_csv_row > 0)),
    workbook_sha256 TEXT CHECK (length(workbook_sha256) = 64 AND workbook_sha256 NOT GLOB '*[^0-9a-f]*'),
    meal_role TEXT CHECK (meal_role IN ('main_meal','staple','beverage','snack','side_dish','condiment','non_food','unknown')),
    item_type TEXT CHECK (item_type IN ('standalone','add_on','combo')),
    serving_scope TEXT NOT NULL DEFAULT 'unknown' CHECK (serving_scope IN ('single_person','multi_person','unknown')),
    review_status TEXT NOT NULL DEFAULT 'pending' CHECK (review_status IN ('pending','confirmed')),
    review_note TEXT,
    review_hold INTEGER NOT NULL CHECK (review_hold IN (0, 1)),
    active INTEGER NOT NULL DEFAULT 1 CHECK (active IN (0, 1)),
    CHECK ((review_status = 'pending' AND meal_role IS NULL) OR (review_status = 'confirmed' AND meal_role IS NOT NULL))
);

CREATE TABLE food_variants (
    id TEXT PRIMARY KEY NOT NULL CHECK (trim(id) <> ''),
    food_id TEXT NOT NULL REFERENCES food(id) ON UPDATE RESTRICT ON DELETE RESTRICT,
    name TEXT,
    position INTEGER NOT NULL CHECK (typeof(position) = 'integer' AND position >= 0),
    price_fen INTEGER CHECK (price_fen IS NULL OR (typeof(price_fen) = 'integer' AND price_fen >= 0)),
    price_basis TEXT CHECK (price_basis IN ('listed','starting_at','reference')),
    active INTEGER NOT NULL DEFAULT 1 CHECK (active IN (0, 1)),
    source_variant_id TEXT,
    UNIQUE (food_id, position),
    CHECK ((price_fen IS NULL) = (price_basis IS NULL))
);

CREATE TABLE seed_manifest (
    id INTEGER PRIMARY KEY CHECK (id = 1),
    schema_version INTEGER NOT NULL CHECK (typeof(schema_version) = 'integer' AND schema_version > 0),
    source_db_sha256 TEXT NOT NULL CHECK (length(source_db_sha256) = 64 AND source_db_sha256 NOT GLOB '*[^0-9a-f]*'),
    source_inventory_sha256 TEXT NOT NULL CHECK (length(source_inventory_sha256) = 64 AND source_inventory_sha256 NOT GLOB '*[^0-9a-f]*'),
    inventory_sha256 TEXT NOT NULL CHECK (length(inventory_sha256) = 64 AND inventory_sha256 NOT GLOB '*[^0-9a-f]*'),
    approved_overlay_sha256 TEXT NOT NULL CHECK (length(approved_overlay_sha256) = 64 AND approved_overlay_sha256 NOT GLOB '*[^0-9a-f]*'),
    catalog_sha256 TEXT NOT NULL CHECK (length(catalog_sha256) = 64 AND catalog_sha256 NOT GLOB '*[^0-9a-f]*'),
    source_counts_json TEXT NOT NULL CHECK (
        json_type(source_counts_json) = 'object'
        AND coalesce(json_type(source_counts_json, '$.restaurants') = 'integer' AND json_extract(source_counts_json, '$.restaurants') >= 0, 0)
        AND coalesce(json_type(source_counts_json, '$.foods') = 'integer' AND json_extract(source_counts_json, '$.foods') >= 0, 0)
        AND coalesce(json_type(source_counts_json, '$.variants') = 'integer' AND json_extract(source_counts_json, '$.variants') >= 0, 0)
        AND coalesce(json_type(source_counts_json, '$.review_hold') = 'integer' AND json_extract(source_counts_json, '$.review_hold') >= 0, 0)
    ),
    target_counts_json TEXT NOT NULL CHECK (
        json_type(target_counts_json) = 'object'
        AND coalesce(json_type(target_counts_json, '$.restaurants') = 'integer' AND json_extract(target_counts_json, '$.restaurants') >= 0, 0)
        AND coalesce(json_type(target_counts_json, '$.foods') = 'integer' AND json_extract(target_counts_json, '$.foods') >= 0, 0)
        AND coalesce(json_type(target_counts_json, '$.variants') = 'integer' AND json_extract(target_counts_json, '$.variants') >= 0, 0)
        AND coalesce(json_type(target_counts_json, '$.review_hold') = 'integer' AND json_extract(target_counts_json, '$.review_hold') >= 0, 0)
    )
);

CREATE INDEX food_by_restaurant_name ON food (restaurant_id, name, id);
CREATE INDEX food_variants_by_listed_price ON food_variants (price_fen, food_id, id)
    WHERE active = 1 AND price_basis = 'listed' AND price_fen IS NOT NULL;
