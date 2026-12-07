PRAGMA foreign_keys = ON;
BEGIN;

CREATE TABLE food_feedback (
    user_id TEXT NOT NULL REFERENCES app_user(id),
    food_id TEXT NOT NULL REFERENCES food(id),
    value TEXT NOT NULL CHECK (value IN ('liked', 'disliked')),
    updated_at TEXT NOT NULL,
    PRIMARY KEY (user_id, food_id)
);

COMMIT;
