PRAGMA foreign_keys = ON;
BEGIN;

CREATE TABLE meal_choice (
    id TEXT PRIMARY KEY NOT NULL,
    user_id TEXT NOT NULL REFERENCES app_user(id),
    client_choice_id TEXT NOT NULL,
    food_id TEXT NOT NULL REFERENCES food(id),
    variant_id TEXT NOT NULL,
    created_at TEXT NOT NULL,
    deleted_at TEXT,
    UNIQUE (user_id, client_choice_id)
);

COMMIT;
