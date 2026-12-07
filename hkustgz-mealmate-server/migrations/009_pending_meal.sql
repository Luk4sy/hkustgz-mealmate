PRAGMA foreign_keys = ON;
BEGIN;

-- Unfinished requests survive intervening questions and history trimming.
CREATE TABLE pending_meal (
    conversation_id TEXT PRIMARY KEY NOT NULL REFERENCES conversation(id) ON DELETE CASCADE,
    request_id TEXT NOT NULL REFERENCES conversation_turn(request_id),
    conditions_json TEXT NOT NULL CHECK (json_type(conditions_json) = 'object')
);

COMMIT;
