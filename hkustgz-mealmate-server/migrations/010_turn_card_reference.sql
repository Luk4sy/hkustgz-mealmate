PRAGMA foreign_keys = ON;
BEGIN;
CREATE TABLE turn_card_reference (
    request_id TEXT PRIMARY KEY NOT NULL REFERENCES conversation_turn(request_id),
    reference_json TEXT NOT NULL CHECK(json_type(reference_json) = 'object')
);
COMMIT;
