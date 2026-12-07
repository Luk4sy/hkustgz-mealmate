PRAGMA foreign_keys = ON;
BEGIN;

-- SQLite trim(X) strips only ASCII space. The second argument lists Unicode White_Space.
CREATE TABLE user_profile_checked (
    user_id TEXT PRIMARY KEY NOT NULL REFERENCES app_user(id),
    preferences_text TEXT NOT NULL CHECK (length(trim(preferences_text, char(
        9,10,11,12,13,32,133,160,5760,8192,8193,8194,8195,8196,8197,8198,
        8199,8200,8201,8202,8232,8233,8239,8287,12288))) > 0),
    restrictions_text TEXT NOT NULL CHECK (length(trim(restrictions_text, char(
        9,10,11,12,13,32,133,160,5760,8192,8193,8194,8195,8196,8197,8198,
        8199,8200,8201,8202,8232,8233,8239,8287,12288))) > 0),
    updated_at TEXT NOT NULL
);

INSERT OR ROLLBACK INTO user_profile_checked (user_id, preferences_text, restrictions_text, updated_at)
SELECT user_id, preferences_text, restrictions_text, updated_at FROM user_profile;
DROP TABLE user_profile;
ALTER TABLE user_profile_checked RENAME TO user_profile;

COMMIT;
