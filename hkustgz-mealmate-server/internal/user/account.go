package user

import (
	"context"
	"crypto/pbkdf2"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"errors"
	"strings"
	"time"
	"unicode/utf8"
)

var ErrInvalidCredentials = errors.New("invalid credentials")

// Authenticate checks the exact password format used by init_demo_accounts.py.
func Authenticate(ctx context.Context, db *sql.DB, username, password string) (string, error) {
	var id, encoded string
	err := db.QueryRowContext(ctx, "SELECT id,password_hash FROM app_user WHERE username=?", username).Scan(&id, &encoded)
	if errors.Is(err, sql.ErrNoRows) {
		// Keep the verification cost comparable for unknown and known account names.
		encoded = "pbkdf2_sha256$600000$00000000000000000000000000000000$" + strings.Repeat("00", 32)
	} else if err != nil {
		return "", err
	}
	parts := strings.Split(encoded, "$")
	if len(parts) != 4 || parts[0] != "pbkdf2_sha256" || parts[1] != "600000" {
		return "", errors.New("unsupported password hash")
	}
	salt, saltErr := hex.DecodeString(parts[2])
	expected, hashErr := hex.DecodeString(parts[3])
	if saltErr != nil || hashErr != nil || len(salt) != 16 || len(expected) != 32 {
		return "", errors.New("invalid stored password hash")
	}
	actual, err := pbkdf2.Key(sha256.New, password, salt, 600000, 32)
	if err != nil {
		return "", err
	}
	if subtle.ConstantTimeCompare(actual, expected) != 1 || id == "" {
		return "", ErrInvalidCredentials
	}
	return id, nil
}

type Profile struct {
	Preferences  *string `json:"preferences_text"`
	Restrictions *string `json:"restrictions_text"`
	Complete     bool    `json:"profile_complete"`
	UpdatedAt    *string `json:"updated_at"`
}

type profileReader interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func ReadProfile(ctx context.Context, db profileReader, id string) (Profile, error) {
	var p Profile
	err := db.QueryRowContext(ctx, "SELECT preferences_text,restrictions_text,updated_at FROM user_profile WHERE user_id=?", id).Scan(&p.Preferences, &p.Restrictions, &p.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return Profile{}, nil
	}
	if err != nil {
		return Profile{}, err
	}
	p.Complete = true
	return p, nil
}

var ErrInvalidProfile = errors.New("preferences and restrictions must be nonblank and at most 2000 characters")

func SaveProfile(ctx context.Context, db *sql.DB, id, preferences, restrictions string) (Profile, error) {
	for _, text := range []string{preferences, restrictions} {
		if strings.TrimSpace(text) == "" || strings.ContainsRune(text, 0) || utf8.RuneCountInString(text) > 2000 {
			return Profile{}, ErrInvalidProfile
		}
	}
	stamp := time.Now().UTC().Format(time.RFC3339Nano)
	_, err := db.ExecContext(ctx, `INSERT INTO user_profile(user_id,preferences_text,restrictions_text,updated_at) VALUES(?,?,?,?)
 ON CONFLICT(user_id) DO UPDATE SET preferences_text=excluded.preferences_text,restrictions_text=excluded.restrictions_text,updated_at=excluded.updated_at`, id, preferences, restrictions, stamp)
	if err != nil {
		return Profile{}, err
	}
	return Profile{Preferences: &preferences, Restrictions: &restrictions, Complete: true, UpdatedAt: &stamp}, nil
}
