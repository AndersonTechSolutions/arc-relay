package store

import (
	"bytes"
	"database/sql"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"
)

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func captureLogs(t *testing.T) *syncBuffer {
	t.Helper()
	buf := &syncBuffer{}
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(buf, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return buf
}

func waitForLog(t *testing.T, buf *syncBuffer, want string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(buf.String(), want) {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("log %q never appeared; got:\n%s", want, buf.String())
}

var emptyMigrations = fstest.MapFS{}

// corruptDB writes a database whose index disagrees with its table: the
// index b-tree page is overwritten with a copy of a table page.
func corruptDB(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "corrupt.db")
	raw, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	stmts := []string{
		"PRAGMA page_size=4096",
		"CREATE TABLE t(a INTEGER PRIMARY KEY, b TEXT)",
		"CREATE INDEX t_b ON t(b)",
	}
	for _, q := range stmts {
		if _, err := raw.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 2000; i++ {
		if _, err := raw.Exec("INSERT INTO t(b) VALUES (?)", strings.Repeat("x", 20)+string(rune('a'+i%26))); err != nil {
			t.Fatal(err)
		}
	}
	var idxRoot int
	if err := raw.QueryRow("SELECT rootpage FROM sqlite_master WHERE name='t_b'").Scan(&idxRoot); err != nil {
		t.Fatal(err)
	}
	_ = raw.Close()

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	const pg = 4096
	off := (idxRoot - 1) * pg
	for i := off + 100; i < off+pg && i < len(data); i++ {
		data[i] ^= 0x5a
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestOpenRefusesCorruptDatabase(t *testing.T) {
	path := corruptDB(t)
	db, err := Open(path, emptyMigrations)
	if err == nil {
		_ = db.Close()
		t.Fatal("Open succeeded on a corrupt database; want an integrity error")
	}
}

func TestBackgroundIntegrityCheckPasses(t *testing.T) {
	logs := captureLogs(t)
	path := filepath.Join(t.TempDir(), "ok.db")
	db, err := OpenWith(path, emptyMigrations, OpenOptions{BackgroundIntegrityCheck: true})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	waitForLog(t, logs, "background database integrity check passed")
}

func TestBackgroundIntegrityCheckReportsCorruptionWithoutBlocking(t *testing.T) {
	logs := captureLogs(t)
	path := corruptDB(t)
	db, err := OpenWith(path, emptyMigrations, OpenOptions{BackgroundIntegrityCheck: true})
	if err != nil {
		t.Fatalf("OpenWith(BackgroundIntegrityCheck) = %v; want it to open and report later", err)
	}
	defer func() { _ = db.Close() }()
	waitForLog(t, logs, "background database integrity check failed")
}
