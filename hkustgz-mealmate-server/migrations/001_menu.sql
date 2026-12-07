PRAGMA foreign_keys = ON;
BEGIN;

CREATE TABLE restaurant (
    id TEXT PRIMARY KEY NOT NULL,
    code TEXT NOT NULL UNIQUE,
    name TEXT NOT NULL,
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
    id TEXT PRIMARY KEY NOT NULL,
    code TEXT NOT NULL UNIQUE,
    restaurant_id TEXT NOT NULL REFERENCES restaurant(id),
    name TEXT NOT NULL,
    category TEXT,
    ingredients_raw TEXT,
    method_raw TEXT,
    image_url TEXT,
    collector_notes TEXT,
    source_raw TEXT,
    variants_json TEXT NOT NULL CHECK (json_type(variants_json) = 'array'),
    aliases_json TEXT NOT NULL DEFAULT '[]' CHECK (json_type(aliases_json) = 'array'),
    tags_json TEXT NOT NULL DEFAULT '[]' CHECK (json_type(tags_json) = 'array'),
    sources_json TEXT NOT NULL DEFAULT '[]' CHECK (json_type(sources_json) = 'array'),
    source_csv_row INTEGER NOT NULL CHECK (typeof(source_csv_row) = 'integer' AND source_csv_row > 0),
    workbook_sha256 TEXT NOT NULL CHECK (length(workbook_sha256) = 64 AND workbook_sha256 NOT GLOB '*[^0-9a-f]*'),
    review_hold INTEGER NOT NULL CHECK (review_hold IN (0, 1)),
    active INTEGER NOT NULL DEFAULT 1 CHECK (active IN (0, 1))
);

CREATE INDEX food_by_restaurant_name ON food (restaurant_id, name);

COMMIT;
