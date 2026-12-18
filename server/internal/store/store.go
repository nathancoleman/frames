// Package store keeps households, users, frames, albums, photos, commands and
// events in SQLite. Photo files live on disk; see internal/photos.
package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

var (
	ErrNotFound     = errors.New("not found")
	ErrConflict     = errors.New("conflict")
	ErrUnauthorized = errors.New("unauthorized")
	ErrBadRequest   = errors.New("bad request")
)

const schema = `
CREATE TABLE IF NOT EXISTS households (
	id         TEXT PRIMARY KEY,
	name       TEXT NOT NULL,
	created_at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS users (
	id             TEXT PRIMARY KEY,
	apple_sub      TEXT NOT NULL UNIQUE,
	name           TEXT NOT NULL DEFAULT '',
	email          TEXT NOT NULL DEFAULT '',
	household_id   TEXT NOT NULL REFERENCES households(id),
	notify_touched INTEGER NOT NULL DEFAULT 1,
	notify_moved   INTEGER NOT NULL DEFAULT 1,
	notify_offline INTEGER NOT NULL DEFAULT 1,
	created_at     INTEGER NOT NULL
);

-- Only the SHA-256 of a session token is stored.
CREATE TABLE IF NOT EXISTS sessions (
	token_hash TEXT PRIMARY KEY,
	user_id    TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	created_at INTEGER NOT NULL
);

-- session_hash ties a device to the session that registered it, so signing
-- out stops that phone's notifications.
CREATE TABLE IF NOT EXISTS devices (
	token        TEXT PRIMARY KEY,
	user_id      TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	session_hash TEXT NOT NULL DEFAULT '',
	environment  TEXT NOT NULL,
	created_at   INTEGER NOT NULL
);

-- A frame with no household_id is unclaimed. secret_hash is the SHA-256 of
-- the frame's secret; claim_key_hash is stored as the frame sent it.
CREATE TABLE IF NOT EXISTS frames (
	id               TEXT PRIMARY KEY,
	secret_hash      TEXT NOT NULL,
	claim_key_hash   TEXT NOT NULL,
	model            TEXT NOT NULL DEFAULT '',
	screen_width     INTEGER NOT NULL DEFAULT 0,
	screen_height    INTEGER NOT NULL DEFAULT 0,
	version          TEXT NOT NULL DEFAULT '',
	has_motion       INTEGER NOT NULL DEFAULT 0,
	show_captions    INTEGER NOT NULL DEFAULT 1,
	show_location    INTEGER NOT NULL DEFAULT 1,
	household_id     TEXT REFERENCES households(id),
	name             TEXT NOT NULL DEFAULT '',
	orientation      TEXT NOT NULL DEFAULT 'landscape',
	interval_seconds INTEGER NOT NULL DEFAULT 60,
	night_start      TEXT NOT NULL DEFAULT '',
	night_end        TEXT NOT NULL DEFAULT '',
	awake            INTEGER NOT NULL DEFAULT 1,
	online           INTEGER NOT NULL DEFAULT 1,
	last_seen_at     INTEGER,
	current_photo_id TEXT NOT NULL DEFAULT '',
	standing         TEXT NOT NULL DEFAULT '',
	guest_uploads    INTEGER NOT NULL DEFAULT 1,
	guest_token      TEXT NOT NULL DEFAULT '',
	guest_prev_token TEXT NOT NULL DEFAULT '',
	guest_token_at   INTEGER NOT NULL DEFAULT 0,
	guest_album_id   TEXT NOT NULL DEFAULT '',
	paused           INTEGER NOT NULL DEFAULT 0,
	guest_code       TEXT NOT NULL DEFAULT '',
	guest_prev_code  TEXT NOT NULL DEFAULT '',
	easy_to_see      INTEGER NOT NULL DEFAULT 0,
	brightness       INTEGER NOT NULL DEFAULT 100,
	position         INTEGER NOT NULL DEFAULT 0,
	rev              INTEGER NOT NULL DEFAULT 1,
	created_at       INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS albums (
	id             TEXT PRIMARY KEY,
	household_id   TEXT NOT NULL REFERENCES households(id),
	name           TEXT NOT NULL,
	kind           TEXT NOT NULL,
	source_id      TEXT NOT NULL DEFAULT '',
	last_synced_at INTEGER,
	last_synced_by TEXT NOT NULL DEFAULT '',
	-- '' means the first photo is the cover.
	cover_photo_id TEXT NOT NULL DEFAULT '',
	position       INTEGER NOT NULL DEFAULT 0,
	created_at     INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS albums_household ON albums(household_id);

CREATE TABLE IF NOT EXISTS frame_albums (
	frame_id TEXT NOT NULL REFERENCES frames(id) ON DELETE CASCADE,
	album_id TEXT NOT NULL REFERENCES albums(id) ON DELETE CASCADE,
	PRIMARY KEY (frame_id, album_id)
);
CREATE INDEX IF NOT EXISTS frame_albums_album ON frame_albums(album_id);

-- Photos someone hid on one frame from its screen; the frame skips them.
CREATE TABLE IF NOT EXISTS frame_hidden (
	frame_id TEXT NOT NULL REFERENCES frames(id) ON DELETE CASCADE,
	photo_id TEXT NOT NULL REFERENCES photos(id) ON DELETE CASCADE,
	PRIMARY KEY (frame_id, photo_id)
);

-- position is the album order. sort_at is taken_at, or added_at for photos
-- without one; it places new photos in shared albums.
CREATE TABLE IF NOT EXISTS photos (
	id           TEXT PRIMARY KEY,
	household_id TEXT NOT NULL REFERENCES households(id),
	album_id     TEXT NOT NULL REFERENCES albums(id) ON DELETE CASCADE,
	client_id    TEXT NOT NULL DEFAULT '',
	source_id    TEXT NOT NULL DEFAULT '',
	sha256       TEXT NOT NULL,
	width        INTEGER NOT NULL,
	height       INTEGER NOT NULL,
	taken_at     INTEGER,
	added_at     INTEGER NOT NULL,
	sort_at      INTEGER NOT NULL,
	position     INTEGER NOT NULL DEFAULT 0,
	-- '' means none.
	caption          TEXT NOT NULL DEFAULT '',
	location         TEXT NOT NULL DEFAULT '',
	caption_position TEXT NOT NULL DEFAULT 'bottomLeft',
	fit              TEXT NOT NULL DEFAULT 'auto'
);
CREATE UNIQUE INDEX IF NOT EXISTS photos_client ON photos(household_id, client_id) WHERE client_id != '';
CREATE UNIQUE INDEX IF NOT EXISTS photos_source ON photos(album_id, source_id) WHERE source_id != '';
CREATE INDEX IF NOT EXISTS photos_album ON photos(album_id, position);

CREATE TABLE IF NOT EXISTS commands (
	id         TEXT PRIMARY KEY,
	frame_id   TEXT NOT NULL REFERENCES frames(id) ON DELETE CASCADE,
	action     TEXT NOT NULL,
	photo_id   TEXT NOT NULL DEFAULT '',
	created_at INTEGER NOT NULL,
	expires_at INTEGER NOT NULL,
	done       INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS commands_frame ON commands(frame_id, done, expires_at);

CREATE TABLE IF NOT EXISTS events (
	seq      INTEGER PRIMARY KEY AUTOINCREMENT,
	frame_id TEXT NOT NULL REFERENCES frames(id) ON DELETE CASCADE,
	kind     TEXT NOT NULL,
	at       INTEGER NOT NULL,
	detail   TEXT NOT NULL DEFAULT '',
	photo_id TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS events_frame ON events(frame_id, seq);`

type Store struct {
	db       *sql.DB
	now      func() time.Time
	onChange func(frameIDs []string)
}

// Open opens (and creates) the database at path.
func Open(ctx context.Context, path string) (*Store, error) {
	dsn := (&url.URL{Scheme: "file", Opaque: path, RawQuery: url.Values{
		"_pragma": {"busy_timeout(5000)", "foreign_keys(1)", "journal_mode(WAL)"},
		"_txlock": {"immediate"},
	}.Encode()}).String()

	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}

	// SQLite allows one writer, and two people's frames are few enough to
	// share one connection.
	db.SetMaxOpenConns(1)

	if _, err := db.ExecContext(ctx, schema); err != nil {
		db.Close()
		return nil, fmt.Errorf("create tables: %w", err)
	}
	if err := addColumns(ctx, db); err != nil {
		db.Close()
		return nil, fmt.Errorf("add columns: %w", err)
	}

	return &Store{db: db, now: time.Now, onChange: func([]string) {}}, nil
}

func (s *Store) Close() error { return s.db.Close() }

// SetClock replaces time.Now, for tests.
func (s *Store) SetClock(now func() time.Time) { s.now = now }

// OnChange is called after a commit that bumped the rev of any frames.
func (s *Store) OnChange(fn func(frameIDs []string)) { s.onChange = fn }

func (s *Store) Ping(ctx context.Context) error { return s.db.PingContext(ctx) }

// changes collects the frames whose rev a transaction bumped.
type changes struct{ frames []string }

func (c *changes) add(ids ...string) {
	for _, id := range ids {
		if !slices.Contains(c.frames, id) {
			c.frames = append(c.frames, id)
		}
	}
}

func (s *Store) tx(ctx context.Context, fn func(tx *sql.Tx, ch *changes) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	ch := &changes{}
	if err := fn(tx, ch); err != nil {
		return err
	}

	if len(ch.frames) > 0 {
		for _, id := range ch.frames {
			if _, err := tx.ExecContext(ctx, `UPDATE frames SET rev = rev + 1 WHERE id = ?`, id); err != nil {
				return err
			}
		}
	}

	if err := tx.Commit(); err != nil {
		return err
	}

	if len(ch.frames) > 0 {
		s.onChange(ch.frames)
	}

	return nil
}

// framesForAlbum lists the frames showing an album.
func framesForAlbum(ctx context.Context, tx *sql.Tx, albumID string) ([]string, error) {
	return queryStrings(ctx, tx, `SELECT frame_id FROM frame_albums WHERE album_id = ?`, albumID)
}

type querier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

func queryStrings(ctx context.Context, q querier, query string, args ...any) ([]string, error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []string
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			return nil, err
		}
		out = append(out, v)
	}

	return out, rows.Err()
}

// NewID returns a random, URL-safe id.
func NewID() string { return strings.ToLower(rand.Text()) }

func ms(t time.Time) int64 { return t.UnixMilli() }

func fromMS(v int64) time.Time { return time.UnixMilli(v).UTC() }

func nullTime(v sql.NullInt64) *time.Time {
	if !v.Valid {
		return nil
	}
	t := fromMS(v.Int64)
	return &t
}

func nullString(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// addColumns brings a database made before a column existed up to the schema. CREATE TABLE IF
// NOT EXISTS leaves existing tables alone, so new columns are added here as well.
func addColumns(ctx context.Context, db *sql.DB) error {
	for _, c := range []struct{ table, column, def string }{
		{"frames", "standing", "TEXT NOT NULL DEFAULT ''"},
		{"photos", "fit", "TEXT NOT NULL DEFAULT 'auto'"},
		{"frames", "guest_uploads", "INTEGER NOT NULL DEFAULT 1"},
		{"frames", "guest_token", "TEXT NOT NULL DEFAULT ''"},
		{"frames", "guest_prev_token", "TEXT NOT NULL DEFAULT ''"},
		{"frames", "guest_token_at", "INTEGER NOT NULL DEFAULT 0"},
		{"frames", "guest_album_id", "TEXT NOT NULL DEFAULT ''"},
		{"frames", "paused", "INTEGER NOT NULL DEFAULT 0"},
		{"frames", "guest_code", "TEXT NOT NULL DEFAULT ''"},
		{"frames", "guest_prev_code", "TEXT NOT NULL DEFAULT ''"},
		{"frames", "easy_to_see", "INTEGER NOT NULL DEFAULT 0"},
		{"frames", "brightness", "INTEGER NOT NULL DEFAULT 100"},
	} {
		var n int
		if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM pragma_table_info(?) WHERE name = ?`, c.table, c.column).Scan(&n); err != nil {
			return err
		}
		if n == 0 {
			if _, err := db.ExecContext(ctx, "ALTER TABLE "+c.table+" ADD COLUMN "+c.column+" "+c.def); err != nil {
				return err
			}
		}
	}
	return nil
}
