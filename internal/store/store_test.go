package store

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func openTemp(t *testing.T, path string) *Store {
	t.Helper()
	s, err := Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestOpenCreatesDatabaseWithWAL(t *testing.T) {
	path := filepath.Join(t.TempDir(), "gw.db")
	s := openTemp(t, path)
	defer s.Close()

	if _, err := os.Stat(path); err != nil {
		t.Fatalf("database file not created: %v", err)
	}
	var mode string
	if err := s.Writer.QueryRow(`PRAGMA journal_mode`).Scan(&mode); err != nil {
		t.Fatal(err)
	}
	if mode != "wal" {
		t.Errorf("journal_mode = %q, want wal", mode)
	}
	if err := s.Reader.QueryRow(`PRAGMA journal_mode`).Scan(&mode); err != nil {
		t.Fatal(err)
	}
	if mode != "wal" {
		t.Errorf("reader journal_mode = %q, want wal", mode)
	}
	var busy int
	if err := s.Reader.QueryRow(`PRAGMA busy_timeout`).Scan(&busy); err != nil {
		t.Fatal(err)
	}
	if busy != 5000 {
		t.Errorf("busy_timeout = %d, want 5000", busy)
	}
	var n int
	if err := s.Reader.QueryRow(`SELECT COUNT(*) FROM request_logs`).Scan(&n); err != nil {
		t.Fatalf("request_logs missing: %v", err)
	}
}

func TestMigrationsIdempotent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "gw.db")
	s := openTemp(t, path)
	if _, err := s.Writer.Exec(`INSERT INTO request_logs (ts, request_id, status_code) VALUES (1, 'r1', 200)`); err != nil {
		t.Fatal(err)
	}
	s.Close()

	s = openTemp(t, path)
	defer s.Close()
	var migrations, rows int
	if err := s.Reader.QueryRow(`SELECT COUNT(*) FROM schema_migrations`).Scan(&migrations); err != nil {
		t.Fatal(err)
	}
	if err := s.Reader.QueryRow(`SELECT COUNT(*) FROM request_logs`).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if migrations != 1 || rows != 1 {
		t.Errorf("after reopen: %d migrations, %d rows; want 1 and 1", migrations, rows)
	}
}

func TestReaderIsReadOnly(t *testing.T) {
	s := openTemp(t, filepath.Join(t.TempDir(), "gw.db"))
	defer s.Close()
	if _, err := s.Reader.Exec(`INSERT INTO request_logs (ts, request_id, status_code) VALUES (1, 'r1', 200)`); err == nil {
		t.Error("reader accepted a write")
	}
}

func TestSchemaHasNoContentColumns(t *testing.T) {
	s := openTemp(t, filepath.Join(t.TempDir(), "gw.db"))
	defer s.Close()
	rows, err := s.Reader.Query(`SELECT name FROM pragma_table_info('request_logs')`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		switch name {
		case "prompt", "messages", "content", "completion", "response", "body":
			t.Errorf("request_logs has content column %q", name)
		}
	}
}
