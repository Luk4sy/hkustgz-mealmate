PRAGMA foreign_keys = ON;
BEGIN;

CREATE TABLE meal_search (
    conversation_id TEXT PRIMARY KEY NOT NULL REFERENCES conversation(id) ON DELETE CASCADE,
    state_json TEXT NOT NULL CHECK (json_type(state_json) = 'object')
);

COMMIT;
