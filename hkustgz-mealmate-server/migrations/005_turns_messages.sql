PRAGMA foreign_keys = ON;
BEGIN;
CREATE TABLE conversation_turn (
    request_id TEXT PRIMARY KEY NOT NULL,
    conversation_id TEXT NOT NULL REFERENCES conversation(id),
    client_message_id TEXT NOT NULL,
    status TEXT NOT NULL CHECK(status IN ('pending','completed','failed')),
    result_json TEXT CHECK(result_json IS NULL OR json_valid(result_json)),
    error_json TEXT CHECK(error_json IS NULL OR json_valid(error_json)),
    UNIQUE(conversation_id, client_message_id),
    CHECK (
        (status='completed' AND result_json IS NOT NULL AND error_json IS NULL) OR
        (status='failed' AND result_json IS NULL AND error_json IS NOT NULL) OR
        (status='pending' AND result_json IS NULL AND error_json IS NULL)
    )
);
CREATE UNIQUE INDEX one_pending_turn ON conversation_turn(conversation_id) WHERE status='pending';

CREATE TABLE message (
    seq INTEGER PRIMARY KEY,
    id TEXT NOT NULL UNIQUE,
    request_id TEXT NOT NULL REFERENCES conversation_turn(request_id),
    role TEXT NOT NULL CHECK(role IN ('user','assistant')),
    text TEXT NOT NULL,
    created_at TEXT NOT NULL,
    UNIQUE(request_id,role)
);
COMMIT;
