package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

var errDuplicateIssue = errors.New("token already issued for this request")

type tokenStore struct {
	db *sql.DB
}

// Only public metadata belongs in list responses. The secret is returned
// separately, once, to the caller that successfully inserted the row.
type tokenRecord struct {
	ID         int64      `json:"id"`
	Note       string     `json:"note"`
	Tail       string     `json:"tail"`
	CreatedAt  time.Time  `json:"created_at"`
	LastUsedAt *time.Time `json:"last_used_at"`
	RevokedAt  *time.Time `json:"revoked_at"`
}

func openTokenStore(path string) (*tokenStore, error) {
	if strings.TrimSpace(path) == "" {
		return nil, errors.New("missing token database path")
	}
	path, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	// A build from a source checkout embeds these directories in the binary.
	// In particular, a database under static would become downloadable.
	for _, root := range []string{"static", "config", "adminui"} {
		base, err := filepath.Abs(root)
		if err != nil {
			return nil, err
		}
		if rel, err := filepath.Rel(base, path); err == nil && filepath.IsLocal(rel) {
			return nil, errors.New("token database must be outside embedded directories")
		}
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	// Pre-create the database with private permissions before SQLite opens
	// it. Never silently change permissions on an existing file.
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if err == nil {
		if err := file.Close(); err != nil {
			return nil, err
		}
	} else if errors.Is(err, os.ErrExist) {
		info, err := os.Lstat(path)
		if err != nil {
			return nil, err
		}
		if !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
			return nil, errors.New("token database must be a private regular file (0600)")
		}
	} else {
		return nil, err
	}

	// Escape the filename as a path, so it cannot introduce SQLite options.
	dsn := url.URL{Scheme: "file", Path: filepath.ToSlash(path), RawQuery: "mode=rw&_pragma=busy_timeout(3000)"}
	db, err := sql.Open("sqlite", dsn.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	_, err = db.Exec(`CREATE TABLE IF NOT EXISTS api_tokens (
		id INTEGER PRIMARY KEY,
		issue_digest BLOB NOT NULL UNIQUE,
		token_digest BLOB NOT NULL UNIQUE,
		note TEXT NOT NULL,
		tail TEXT NOT NULL,
		created_at INTEGER NOT NULL,
		last_used_at INTEGER,
		revoked_at INTEGER
	)`)
	if err != nil {
		db.Close()
		return nil, err
	}
	return &tokenStore{db: db}, nil
}

func (s *tokenStore) Close() error { return s.db.Close() }

const tokenPrefix = "dmc_"

func (s *tokenStore) create(ctx context.Context, note, requestID string) (tokenRecord, string, error) {
	var random [32]byte
	rand.Read(random[:])
	secret := tokenPrefix + base64.RawURLEncoding.EncodeToString(random[:])
	digest := sha256.Sum256([]byte(secret))
	issue := sha256.Sum256([]byte(requestID))
	row := tokenRecord{Note: note, Tail: secret[len(secret)-6:], CreatedAt: time.Now().UTC()}
	// A single statement enforces idempotency even across concurrent
	// submissions, service restarts and retries after revocation.
	err := s.db.QueryRowContext(ctx, `
		INSERT INTO api_tokens(issue_digest, token_digest, note, tail, created_at)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(issue_digest) DO NOTHING RETURNING id`,
		issue[:], digest[:], row.Note, row.Tail, row.CreatedAt.UnixNano()).Scan(&row.ID)
	if errors.Is(err, sql.ErrNoRows) {
		return tokenRecord{}, "", errDuplicateIssue
	}
	if err != nil {
		return tokenRecord{}, "", err
	}
	return row, secret, nil
}

func (s *tokenStore) list(ctx context.Context) ([]tokenRecord, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, note, tail, created_at, last_used_at, revoked_at
		FROM api_tokens ORDER BY id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []tokenRecord{}
	for rows.Next() {
		var row tokenRecord
		var created int64
		var used, revoked sql.NullInt64
		if err := rows.Scan(&row.ID, &row.Note, &row.Tail, &created, &used, &revoked); err != nil {
			return nil, err
		}
		row.CreatedAt = time.Unix(0, created).UTC()
		if used.Valid {
			at := time.Unix(0, used.Int64).UTC()
			row.LastUsedAt = &at
		}
		if revoked.Valid {
			at := time.Unix(0, revoked.Int64).UTC()
			row.RevokedAt = &at
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

func (s *tokenStore) revoke(ctx context.Context, id int64) (bool, error) {
	result, err := s.db.ExecContext(ctx, `
		UPDATE api_tokens SET revoked_at = ? WHERE id = ? AND revoked_at IS NULL`,
		time.Now().UnixNano(), id)
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	return n == 1, err
}

func (s *tokenStore) authenticate(ctx context.Context, secret string) (int64, error) {
	if len(secret) != len(tokenPrefix)+base64.RawURLEncoding.EncodedLen(32) || !strings.HasPrefix(secret, tokenPrefix) {
		return 0, nil
	}
	digest := sha256.Sum256([]byte(secret))
	var id int64
	err := s.db.QueryRowContext(ctx, `
		SELECT id FROM api_tokens WHERE token_digest = ? AND revoked_at IS NULL`, digest[:]).Scan(&id)
	if err == sql.ErrNoRows {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	return id, nil
}

func (s *tokenStore) touch(ctx context.Context, id int64) error {
	// Concurrent callers may queue in a different order from their timestamps.
	result, err := s.db.ExecContext(ctx, `
		UPDATE api_tokens SET last_used_at = max(coalesce(last_used_at, 0), ?)
		WHERE id = ? AND revoked_at IS NULL`,
		time.Now().UnixNano(), id)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err == nil && n == 0 {
		return sql.ErrNoRows
	}
	return err
}
