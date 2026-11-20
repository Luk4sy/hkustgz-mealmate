PRAGMA foreign_keys = ON;
BEGIN;

CREATE TABLE app_user (
    id TEXT PRIMARY KEY NOT NULL,
    username TEXT NOT NULL UNIQUE CHECK (length(trim(username)) > 0),
    password_hash TEXT NOT NULL,
    created_at TEXT NOT NULL
);

CREATE TABLE user_profile (
    user_id TEXT PRIMARY KEY NOT NULL REFERENCES app_user(id),
    preferences_text TEXT NOT NULL CHECK (length(trim(preferences_text)) > 0),
    restrictions_text TEXT NOT NULL CHECK (length(trim(restrictions_text)) > 0),
    updated_at TEXT NOT NULL
);

COMMIT;
