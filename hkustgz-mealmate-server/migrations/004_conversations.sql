PRAGMA foreign_keys = ON;
BEGIN;

CREATE TABLE conversation (
    id TEXT PRIMARY KEY NOT NULL,
    user_id TEXT NOT NULL REFERENCES app_user(id),
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);

CREATE INDEX conversation_by_owner_created ON conversation(user_id, created_at DESC, id DESC);

COMMIT;
