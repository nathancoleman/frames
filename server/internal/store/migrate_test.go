package store

import (
	"database/sql"
	"path/filepath"
	"testing"

	_ "modernc.org/sqlite"
)

// A database made before frames.standing existed gets the column on Open.
func TestOpenAddsColumns(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE frames (id TEXT PRIMARY KEY, name TEXT NOT NULL DEFAULT ''); CREATE TABLE photos (id TEXT PRIMARY KEY)`); err != nil {
		t.Fatal(err)
	}
	db.Close()

	if err := addColumnsAt(t, path); err != nil {
		t.Fatal(err)
	}
}

func addColumnsAt(t *testing.T, path string) error {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return err
	}
	defer db.Close()
	if err := addColumns(t.Context(), db); err != nil {
		return err
	}
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('frames') WHERE name = 'standing'`).Scan(&n); err != nil {
		return err
	}
	if n != 1 {
		t.Fatalf("standing column: %d", n)
	}
	return addColumns(t.Context(), db) // a second run is a no-op
}
