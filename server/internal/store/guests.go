package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// GuestTokenLife is how long a frame keeps showing the same guest QR code. A code stays good for
// one more period after it's replaced, so someone who scanned it just before still gets in.
const GuestTokenLife = 24 * time.Hour

// GuestToken returns the token for the frame's guest QR code, making a new one when the current
// one is a day old. It's empty when the frame isn't claimed or guests can't add photos.
func (s *Store) GuestToken(ctx context.Context, frameID string) (string, error) {
	var token string
	err := s.tx(ctx, func(tx *sql.Tx, _ *changes) error {
		var hh sql.NullString
		var enabled bool
		var at int64
		err := tx.QueryRowContext(ctx, `SELECT household_id, guest_uploads, guest_token, guest_token_at
			FROM frames WHERE id = ?`, frameID).Scan(&hh, &enabled, &token, &at)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if !hh.Valid || !enabled {
			token = ""
			return nil
		}
		now := s.now()
		if token != "" && now.Sub(time.UnixMilli(at)) < GuestTokenLife {
			return nil
		}
		next := NewID()
		_, err = tx.ExecContext(ctx, `UPDATE frames SET guest_prev_token = guest_token, guest_token = ?,
			guest_token_at = ? WHERE id = ?`, next, ms(now), frameID)
		token = next
		return err
	})
	return token, err
}

// GuestFrame finds the claimed frame a guest QR token belongs to. ErrNotFound covers a wrong or
// expired token and a frame whose household turned guest photos off.
func (s *Store) GuestFrame(ctx context.Context, token string) (Frame, error) {
	if token == "" {
		return Frame{}, ErrNotFound
	}
	var id string
	var current, prev string
	var at int64
	err := s.db.QueryRowContext(ctx, `SELECT id, guest_token, guest_prev_token, guest_token_at FROM frames
		WHERE household_id IS NOT NULL AND guest_uploads = 1 AND (guest_token = ? OR guest_prev_token = ?)`,
		token, token).Scan(&id, &current, &prev, &at)
	if errors.Is(err, sql.ErrNoRows) {
		return Frame{}, ErrNotFound
	}
	if err != nil {
		return Frame{}, err
	}
	age := s.now().Sub(time.UnixMilli(at))
	if (token == current && age >= 2*GuestTokenLife) || (token != current && age >= GuestTokenLife) {
		return Frame{}, ErrNotFound
	}
	return s.FrameByID(ctx, id)
}

// GuestAlbum returns the album a frame's guest photos go in, making "<frame> guests" and adding
// it to the frame the first time, or again if someone deleted it.
func (s *Store) GuestAlbum(ctx context.Context, f Frame) (string, error) {
	var albumID string
	err := s.tx(ctx, func(tx *sql.Tx, ch *changes) error {
		if err := tx.QueryRowContext(ctx, `SELECT a.id FROM frames f JOIN albums a ON a.id = f.guest_album_id
			AND a.household_id = f.household_id WHERE f.id = ?`, f.ID).Scan(&albumID); err != nil {
			if !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			albumID = NewID()
			if _, err := tx.ExecContext(ctx, `INSERT INTO albums (id, household_id, name, kind, source_id, position, created_at)
				VALUES (?, ?, ?, 'upload', '', (SELECT COALESCE(MIN(position), 1) - 1 FROM albums WHERE household_id = ?), ?)`,
				albumID, f.HouseholdID, f.Name+" guests", f.HouseholdID, ms(s.now())); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `UPDATE frames SET guest_album_id = ? WHERE id = ?`, albumID, f.ID); err != nil {
				return err
			}
		}
		res, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO frame_albums (frame_id, album_id) VALUES (?, ?)`, f.ID, albumID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n > 0 {
			ch.add(f.ID)
		}
		return nil
	})
	return albumID, err
}

// HidePhoto stops a frame showing one of its household's photos.
func (s *Store) HidePhoto(ctx context.Context, frameID, photoID string) error {
	return s.tx(ctx, func(tx *sql.Tx, ch *changes) error {
		res, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO frame_hidden (frame_id, photo_id)
			SELECT f.id, p.id FROM frames f JOIN photos p ON p.household_id = f.household_id
			WHERE f.id = ? AND p.id = ?`, frameID, photoID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			var one int
			if err := tx.QueryRowContext(ctx, `SELECT 1 FROM frame_hidden WHERE frame_id = ? AND photo_id = ?`,
				frameID, photoID).Scan(&one); err != nil {
				return ErrNotFound
			}
			return nil
		}
		ch.add(frameID)
		return nil
	})
}

// UnhidePhotos shows every photo hidden on a household's frame again.
func (s *Store) UnhidePhotos(ctx context.Context, householdID, frameID string) error {
	if _, err := s.Frame(ctx, householdID, frameID); err != nil {
		return err
	}
	return s.tx(ctx, func(tx *sql.Tx, ch *changes) error {
		res, err := tx.ExecContext(ctx, `DELETE FROM frame_hidden WHERE frame_id = ?`, frameID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n > 0 {
			ch.add(frameID)
		}
		return nil
	})
}

// SetIntervalFromFrame changes a claimed frame's interval from its own screen.
func (s *Store) SetIntervalFromFrame(ctx context.Context, frameID string, seconds int) (Frame, error) {
	f, err := s.FrameByID(ctx, frameID)
	if err != nil {
		return f, err
	}
	if f.HouseholdID == "" {
		return f, ErrNotFound
	}
	return s.UpdateFrame(ctx, f.HouseholdID, frameID, FramePatch{IntervalSeconds: &seconds})
}
