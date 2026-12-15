// Package users manages named credentials. Provisioning is local to the database.
package users

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"
)

var (
	ErrName    = errors.New("Use a name of 1 to 100 characters without control characters or surrounding whitespace.")
	ErrExists  = errors.New("A user with that name already exists.")
	ErrMissing = errors.New("No user with that name exists.")
)

type Credential struct {
	Name   string `json:"name"`
	Token  string `json:"token,omitempty"`
	Active bool   `json:"active"`
}

func ValidName(name string) bool {
	return name != "" && name == strings.TrimSpace(name) && utf8.ValidString(name) &&
		utf8.RuneCountInString(name) <= 100 && strings.IndexFunc(name, unicode.IsControl) < 0
}

// Manage returns a newly issued token once. Only its digest reaches PostgreSQL.
func Manage(ctx context.Context, db *sql.DB, action, name string) (Credential, error) {
	if !ValidName(name) {
		return Credential{}, ErrName
	}
	var query string
	switch action {
	case "create":
		query = "INSERT INTO users (name, token_hash) VALUES ($1,$2) ON CONFLICT (name) DO NOTHING"
	case "rotate", "revoke":
		query = "UPDATE users SET token_hash=$2 WHERE name=$1"
	default:
		return Credential{}, errors.New("Unknown user operation.")
	}
	result := Credential{Name: name, Active: action != "revoke"}
	var digest any // SQL NULL for a revoked account
	if result.Active {
		var key [32]byte
		if _, err := rand.Read(key[:]); err != nil {
			return Credential{}, err
		}
		result.Token = hex.EncodeToString(key[:])
		sum := sha256.Sum256([]byte(result.Token))
		digest = sum[:]
	}
	res, err := db.ExecContext(ctx, query, name, digest)
	if err != nil {
		return Credential{}, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return Credential{}, err
	}
	if n == 0 {
		if action == "create" {
			return Credential{}, ErrExists
		}
		return Credential{}, ErrMissing
	}
	return result, nil
}

func Authenticate(ctx context.Context, db *sql.DB, token string) (string, error) {
	if len(token) != 64 {
		return "", sql.ErrNoRows
	}
	digest := sha256.Sum256([]byte(token))
	var name string
	err := db.QueryRowContext(ctx, "SELECT name FROM users WHERE token_hash=$1", digest[:]).Scan(&name)
	return name, err
}
