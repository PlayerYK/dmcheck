package main

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestTokenStoreLifecycle(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "private", "tokens #1.sqlite")
	s, err := openTokenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("expected a private database at the configured path")
	}
	if rows, err := s.list(ctx); err != nil || rows == nil || len(rows) != 0 {
		t.Fatal("a new database should return an empty list")
	}
	first, secret, err := s.create(ctx, "项目 A", "first")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(secret, "dmc_"))
	if err != nil || !strings.HasPrefix(secret, "dmc_") || len(raw) != 32 ||
		first.ID <= 0 || first.Note != "项目 A" || first.Tail != secret[len(secret)-6:] ||
		first.LastUsedAt != nil || first.RevokedAt != nil || first.CreatedAt.IsZero() {
		t.Fatal("invalid generated token or metadata")
	}
	second, other, err := s.create(ctx, "项目 A", "second")
	if err != nil || first.ID == second.ID || secret == other {
		t.Fatal("notes are labels, not identities")
	}
	if id, err := s.authenticate(ctx, secret); err != nil || id != first.ID {
		t.Fatal("valid token not recognized")
	}
	for _, invalid := range []string{"", first.Tail, secret + "x", secret[:4] + other[4:12] + secret[12:]} {
		if id, err := s.authenticate(ctx, invalid); err != nil || id != 0 {
			t.Fatal("invalid token accepted")
		}
	}
	if err := s.touch(ctx, first.ID); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.revoke(ctx, first.ID); err != nil || !ok {
		t.Fatal("could not revoke token")
	}
	if ok, err := s.revoke(ctx, first.ID); err != nil || ok {
		t.Fatal("a second revoke must not change the record")
	}
	if err := s.touch(ctx, first.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("revoked tokens must not update last use")
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	digest := sha256.Sum256([]byte(secret))
	if err != nil || bytes.Contains(data, []byte(secret)) || bytes.Contains(data, []byte(other)) ||
		!bytes.Contains(data, digest[:]) {
		t.Fatal("the database must persist a token digest without the secret")
	}
	reopened, err := openTokenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	rows, err := reopened.list(ctx)
	if err != nil || len(rows) != 2 || rows[0] != second ||
		rows[1].ID != first.ID || rows[1].RevokedAt == nil || rows[1].LastUsedAt == nil ||
		rows[1].LastUsedAt.After(*rows[1].RevokedAt) {
		t.Fatal("expected newest-first records with persistent timestamps")
	}
	body, err := json.Marshal(rows)
	if err != nil || bytes.Contains(body, []byte(secret)) || bytes.Contains(body, []byte(other)) ||
		bytes.Contains(body, []byte("digest")) || bytes.Contains(body, []byte("request_id")) {
		t.Fatal("list leaked sensitive data")
	}
	if id, err := reopened.authenticate(ctx, secret); err != nil || id != 0 {
		t.Fatal("revoked token was accepted after restart")
	}
	if id, err := reopened.authenticate(ctx, other); err != nil || id != second.ID {
		t.Fatal("other token was lost after restart")
	}
	if _, key, err := reopened.create(ctx, "retry", "first"); !errors.Is(err, errDuplicateIssue) || key != "" {
		t.Fatal("a replay after restart should not return another token")
	}
}

func TestTokenStoreIssueOnce(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "tokens.sqlite")
	var stores [2]*tokenStore
	for i := range stores {
		s, err := openTokenStore(path)
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		stores[i] = s
	}
	var group sync.WaitGroup
	for i := range 16 {
		group.Go(func() {
			rec, secret, err := stores[i%2].create(ctx, "test", "concurrent")
			switch {
			case err == nil:
				if rec.ID == 0 || secret == "" {
					t.Error("successful issuance did not return a token")
				}
			case errors.Is(err, errDuplicateIssue):
				if rec.ID != 0 || secret != "" {
					t.Error("duplicate issuance exposed a token")
				}
			default:
				t.Error(err)
			}
		})
	}
	group.Wait()
	if rows, err := stores[0].list(ctx); err != nil || len(rows) != 1 {
		t.Fatal("concurrent issuance must leave one token")
	}
}

func TestTokenStoreFailsClosed(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	public := filepath.Join(dir, "public")
	if err := os.WriteFile(public, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(public, 0644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(public, link); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"", dir, link, public} {
		if s, err := openTokenStore(path); err == nil {
			s.Close()
			t.Fatal("unsafe database path accepted")
		}
	}
	s, err := openTokenStore(filepath.Join(dir, "private.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	row, secret, err := s.create(ctx, "test", "closed")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if id, err := s.authenticate(ctx, secret); err == nil || id != 0 {
		t.Fatal("storage failure silently accepted a token")
	}
	if _, key, err := s.create(ctx, "test", "new"); err == nil || key != "" {
		t.Fatal("storage failure silently issued a token")
	}
	if ok, err := s.revoke(ctx, row.ID); err == nil || ok {
		t.Fatal("storage failure silently revoked a token")
	}
}

func TestTokenStoreRejectsEmbeddedPaths(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	for _, root := range []string{"static", "config", "adminui"} {
		path := filepath.Join(dir, root, "test.sqlite")
		if db, err := openTokenStore(path); err == nil {
			db.Close()
			t.Error("embedded database accepted", root)
		}
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Error("created database under embedded directory", root)
		}
	}
}
