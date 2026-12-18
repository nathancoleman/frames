package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

type Album struct {
	ID           string  `json:"id"`
	Name         string  `json:"name"`
	Kind         string  `json:"kind"`
	SourceID     *string `json:"sourceId"`
	PhotoCount   int     `json:"photoCount"`
	CoverPhotoID *string `json:"coverPhotoId"`
	// PreviewPhotoIDs are the first 4 photos, cover first.
	PreviewPhotoIDs []string   `json:"previewPhotoIds"`
	LastSyncedAt    *time.Time `json:"lastSyncedAt"`
	LastSyncedBy    *string    `json:"lastSyncedBy"`
}

type Photo struct {
	ID       string     `json:"id"`
	AlbumID  string     `json:"albumId"`
	Width    int        `json:"width"`
	Height   int        `json:"height"`
	TakenAt  *time.Time `json:"takenAt"`
	AddedAt  time.Time  `json:"addedAt"`
	SourceID *string    `json:"sourceId"`
	Caption  *string    `json:"caption"`
	Location *string    `json:"location"`
	// CaptionPosition is where the caption and location sit on the screen.
	CaptionPosition string `json:"captionPosition"`
	// Fit is how a frame shows it: "cover" fills the screen, "whole" shows all of it, "auto"
	// lets the frame choose by how close its shape is to the screen's.
	Fit string `json:"fit"`

	HouseholdID string `json:"-"`
	ClientID    string `json:"-"`
	SHA256      string `json:"-"`
}

// ErrNotShared is returned when syncing an album that isn't a shared one.
var ErrNotShared = errors.New("only shared albums can be synced")

// albumSelect's cover is the chosen cover if it's still in the album.
const albumSelect = `SELECT a.id, a.name, a.kind, a.source_id, a.last_synced_at, a.last_synced_by,
	(SELECT COUNT(*) FROM photos p WHERE p.album_id = a.id),
	COALESCE((SELECT p.id FROM photos p WHERE p.id = a.cover_photo_id AND p.album_id = a.id), '')
	FROM albums a `

// albumOrder puts the newest album first until the household reorders them.
const albumOrder = ` ORDER BY a.position, a.created_at DESC, a.id`

func scanAlbum(row interface{ Scan(...any) error }) (Album, error) {
	var a Album
	var source, by, cover string
	var synced sql.NullInt64
	err := row.Scan(&a.ID, &a.Name, &a.Kind, &source, &synced, &by, &a.PhotoCount, &cover)
	if errors.Is(err, sql.ErrNoRows) {
		return a, ErrNotFound
	}
	a.SourceID, a.LastSyncedBy, a.CoverPhotoID = nullString(source), nullString(by), nullString(cover)
	a.LastSyncedAt = nullTime(synced)
	return a, err
}

// addPreviews fills in the cover (the first photo unless one was chosen)
// and the preview photos.
func (s *Store) addPreviews(ctx context.Context, a *Album) error {
	ids, err := queryStrings(ctx, s.db, `SELECT id FROM photos WHERE album_id = ?`+photoOrder+` LIMIT 5`, a.ID)
	if err != nil {
		return err
	}
	a.PreviewPhotoIDs = []string{}
	if a.CoverPhotoID == nil && len(ids) > 0 {
		a.CoverPhotoID = &ids[0]
	}
	if a.CoverPhotoID != nil {
		a.PreviewPhotoIDs = append(a.PreviewPhotoIDs, *a.CoverPhotoID)
	}
	for _, id := range ids {
		if len(a.PreviewPhotoIDs) == 4 {
			break
		}
		if a.CoverPhotoID == nil || id != *a.CoverPhotoID {
			a.PreviewPhotoIDs = append(a.PreviewPhotoIDs, id)
		}
	}
	return nil
}

func (s *Store) Albums(ctx context.Context, householdID string) ([]Album, error) {
	rows, err := s.db.QueryContext(ctx, albumSelect+`WHERE a.household_id = ?`+albumOrder, householdID)
	if err != nil {
		return nil, err
	}

	albums := []Album{}
	for rows.Next() {
		a, err := scanAlbum(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		albums = append(albums, a)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	for i := range albums {
		if err := s.addPreviews(ctx, &albums[i]); err != nil {
			return nil, err
		}
	}
	return albums, nil
}

func (s *Store) Album(ctx context.Context, householdID, id string) (Album, error) {
	a, err := scanAlbum(s.db.QueryRowContext(ctx, albumSelect+`WHERE a.id = ? AND a.household_id = ?`, id, householdID))
	if err != nil {
		return a, err
	}
	return a, s.addPreviews(ctx, &a)
}

// CreateAlbum adds an album. Linking a shared album the household already
// has returns that album, so a retry doesn't make a second one.
func (s *Store) CreateAlbum(ctx context.Context, householdID, name, kind, sourceID string) (Album, error) {
	if kind == "shared" {
		var id string
		err := s.db.QueryRowContext(ctx, `SELECT id FROM albums WHERE household_id = ? AND kind = 'shared' AND source_id = ?`,
			householdID, sourceID).Scan(&id)
		if err == nil {
			return s.Album(ctx, householdID, id)
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return Album{}, err
		}
	}

	// New albums go first.
	id := NewID()
	if _, err := s.db.ExecContext(ctx, `INSERT INTO albums (id, household_id, name, kind, source_id, position, created_at)
		VALUES (?, ?, ?, ?, ?, (SELECT COALESCE(MIN(position), 1) - 1 FROM albums WHERE household_id = ?), ?)`,
		id, householdID, name, kind, sourceID, householdID, ms(s.now())); err != nil {
		return Album{}, err
	}

	return s.Album(ctx, householdID, id)
}

// AlbumPatch holds what a PATCH changes. SetCover with an empty CoverPhotoID
// goes back to the first photo.
type AlbumPatch struct {
	Name         *string
	SetCover     bool
	CoverPhotoID string
}

func (s *Store) UpdateAlbum(ctx context.Context, householdID, id string, p AlbumPatch) (Album, error) {
	err := s.tx(ctx, func(tx *sql.Tx, _ *changes) error {
		var ok bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM albums WHERE id = ? AND household_id = ?)`,
			id, householdID).Scan(&ok); err != nil {
			return err
		}
		if !ok {
			return ErrNotFound
		}
		if p.Name != nil {
			if _, err := tx.ExecContext(ctx, `UPDATE albums SET name = ? WHERE id = ?`, *p.Name, id); err != nil {
				return err
			}
		}
		if p.SetCover {
			if p.CoverPhotoID != "" {
				if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM photos WHERE id = ? AND album_id = ?)`,
					p.CoverPhotoID, id).Scan(&ok); err != nil {
					return err
				}
				if !ok {
					return ErrCoverNotInAlbum
				}
			}
			if _, err := tx.ExecContext(ctx, `UPDATE albums SET cover_photo_id = ? WHERE id = ?`, p.CoverPhotoID, id); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return Album{}, err
	}
	return s.Album(ctx, householdID, id)
}

// ErrCoverNotInAlbum is returned for a cover photo from somewhere else.
var ErrCoverNotInAlbum = errors.New("coverPhotoId must be a photo in this album")

// ErrBadOrder is returned when a new order doesn't list exactly the
// existing ids.
var ErrBadOrder = errors.New("ids must list each one exactly once")

// setOrder numbers the rows listed by query in the order of ids, which must
// be exactly those rows.
func setOrder(ctx context.Context, tx *sql.Tx, table string, ids []string, query string, args ...any) error {
	existing, err := queryStrings(ctx, tx, query, args...)
	if err != nil {
		return err
	}
	if len(existing) != len(ids) {
		return ErrBadOrder
	}
	want := map[string]bool{}
	for _, id := range existing {
		want[id] = true
	}
	for _, id := range ids {
		if !want[id] {
			return ErrBadOrder
		}
		delete(want, id)
	}
	for i, id := range ids {
		if _, err := tx.ExecContext(ctx, `UPDATE `+table+` SET position = ? WHERE id = ?`, i, id); err != nil {
			return err
		}
	}
	return nil
}

// OrderAlbums sets the household's album order, which is also the order of
// every frame's playlist.
func (s *Store) OrderAlbums(ctx context.Context, householdID string, ids []string) error {
	return s.tx(ctx, func(tx *sql.Tx, ch *changes) error {
		if err := setOrder(ctx, tx, "albums", ids, `SELECT id FROM albums WHERE household_id = ?`, householdID); err != nil {
			return err
		}
		frames, err := queryStrings(ctx, tx, `SELECT DISTINCT fa.frame_id FROM frame_albums fa
			JOIN albums a ON a.id = fa.album_id WHERE a.household_id = ?`, householdID)
		ch.add(frames...)
		return err
	})
}

// OrderPhotos sets an album's photo order.
func (s *Store) OrderPhotos(ctx context.Context, householdID, albumID string, ids []string) error {
	return s.tx(ctx, func(tx *sql.Tx, ch *changes) error {
		var ok bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM albums WHERE id = ? AND household_id = ?)`,
			albumID, householdID).Scan(&ok); err != nil {
			return err
		}
		if !ok {
			return ErrNotFound
		}
		if err := setOrder(ctx, tx, "photos", ids, `SELECT id FROM photos WHERE album_id = ?`, albumID); err != nil {
			return err
		}
		frames, err := framesForAlbum(ctx, tx, albumID)
		ch.add(frames...)
		return err
	})
}

// OrderFrames sets the household's frame order.
func (s *Store) OrderFrames(ctx context.Context, householdID string, ids []string) error {
	return s.tx(ctx, func(tx *sql.Tx, _ *changes) error {
		return setOrder(ctx, tx, "frames", ids, `SELECT id FROM frames WHERE household_id = ?`, householdID)
	})
}

// DeleteAlbum deletes an album and its photos, and returns the photo ids so
// their files can be removed. Frames showing it drop it.
func (s *Store) DeleteAlbum(ctx context.Context, householdID, id string) ([]string, error) {
	var photoIDs []string
	err := s.tx(ctx, func(tx *sql.Tx, ch *changes) error {
		var ok bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM albums WHERE id = ? AND household_id = ?)`,
			id, householdID).Scan(&ok); err != nil {
			return err
		}
		if !ok {
			return ErrNotFound
		}

		frames, err := framesForAlbum(ctx, tx, id)
		if err != nil {
			return err
		}
		ch.add(frames...)

		if photoIDs, err = queryStrings(ctx, tx, `SELECT id FROM photos WHERE album_id = ?`, id); err != nil {
			return err
		}

		for _, q := range []string{
			`DELETE FROM photos WHERE album_id = ?`,
			`DELETE FROM frame_albums WHERE album_id = ?`,
			`DELETE FROM albums WHERE id = ?`,
		} {
			if _, err := tx.ExecContext(ctx, q, id); err != nil {
				return err
			}
		}
		return nil
	})

	return photoIDs, err
}

const photoSelect = `SELECT id, album_id, width, height, taken_at, added_at, source_id, household_id, client_id, sha256,
	caption, location, caption_position, fit FROM photos `

// DefaultCaptionPosition is where a caption goes unless the photo says otherwise.
const DefaultCaptionPosition = "bottomLeft"

// Fits are the ways a photo can be shown; DefaultFit lets the frame choose.
var Fits = map[string]bool{"auto": true, "cover": true, "whole": true}

const DefaultFit = "auto"

const photoOrder = ` ORDER BY position, added_at DESC, id`

func scanPhoto(row interface{ Scan(...any) error }) (Photo, error) {
	var p Photo
	var taken sql.NullInt64
	var added int64
	var source, caption, location string
	err := row.Scan(&p.ID, &p.AlbumID, &p.Width, &p.Height, &taken, &added, &source, &p.HouseholdID, &p.ClientID, &p.SHA256,
		&caption, &location, &p.CaptionPosition, &p.Fit)
	if errors.Is(err, sql.ErrNoRows) {
		return p, ErrNotFound
	}
	p.TakenAt, p.AddedAt, p.SourceID = nullTime(taken), fromMS(added), nullString(source)
	p.Caption, p.Location = nullString(caption), nullString(location)
	return p, err
}

// AlbumPhotos lists an album's photos in album order.
func (s *Store) AlbumPhotos(ctx context.Context, householdID, albumID string) ([]Photo, error) {
	if _, err := s.Album(ctx, householdID, albumID); err != nil {
		return nil, err
	}

	rows, err := s.db.QueryContext(ctx, photoSelect+`WHERE album_id = ? AND household_id = ?`+photoOrder, albumID, householdID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	photos := []Photo{}
	for rows.Next() {
		p, err := scanPhoto(rows)
		if err != nil {
			return nil, err
		}
		photos = append(photos, p)
	}

	return photos, rows.Err()
}

func (s *Store) Photo(ctx context.Context, householdID, id string) (Photo, error) {
	return scanPhoto(s.db.QueryRowContext(ctx, photoSelect+`WHERE id = ? AND household_id = ?`, id, householdID))
}

// FramePhoto returns a photo from the frame's household.
func (s *Store) FramePhoto(ctx context.Context, frameID, photoID string) (Photo, error) {
	return scanPhoto(s.db.QueryRowContext(ctx, photoSelect+`WHERE id = ? AND household_id = (
		SELECT household_id FROM frames WHERE id = ?)`, photoID, frameID))
}

// FindUpload finds the photo an upload repeats: one with the same client id
// anywhere in the household, or the same source id in the same album.
func (s *Store) FindUpload(ctx context.Context, householdID, albumID, clientID, sourceID string) (Photo, error) {
	if clientID != "" {
		p, err := scanPhoto(s.db.QueryRowContext(ctx, photoSelect+`WHERE household_id = ? AND client_id = ?`,
			householdID, clientID))
		if !errors.Is(err, ErrNotFound) {
			return p, err
		}
	}
	if sourceID != "" {
		return scanPhoto(s.db.QueryRowContext(ctx, photoSelect+`WHERE album_id = ? AND household_id = ? AND source_id = ?`,
			albumID, householdID, sourceID))
	}
	return Photo{}, ErrNotFound
}

// AddPhoto saves a new photo. If an upload with the same client or source id
// won a race, that photo is returned with created false.
func (s *Store) AddPhoto(ctx context.Context, p Photo) (Photo, bool, error) {
	if p.Fit == "" {
		p.Fit = DefaultFit
	}
	if p.CaptionPosition == "" {
		p.CaptionPosition = DefaultCaptionPosition
	}
	p.AddedAt = s.now().UTC().Truncate(time.Millisecond)
	sortAt := p.AddedAt
	var taken sql.NullInt64
	if p.TakenAt != nil {
		sortAt = *p.TakenAt
		taken = sql.NullInt64{Int64: ms(*p.TakenAt), Valid: true}
	}
	source := ""
	if p.SourceID != nil {
		source = *p.SourceID
	}

	err := s.tx(ctx, func(tx *sql.Tx, ch *changes) error {
		var kind string
		err := tx.QueryRowContext(ctx, `SELECT kind FROM albums WHERE id = ? AND household_id = ?`,
			p.AlbumID, p.HouseholdID).Scan(&kind)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}

		// Uploads go first. A shared album's photo goes before the first
		// photo taken earlier, so a synced album stays newest first.
		var position int64
		if kind == "shared" {
			var next sql.NullInt64
			if err := tx.QueryRowContext(ctx, `SELECT position FROM photos WHERE album_id = ? AND sort_at < ?`+
				photoOrder+` LIMIT 1`, p.AlbumID, ms(sortAt)).Scan(&next); err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			if next.Valid {
				position = next.Int64
				if _, err := tx.ExecContext(ctx, `UPDATE photos SET position = position + 1
					WHERE album_id = ? AND position >= ?`, p.AlbumID, position); err != nil {
					return err
				}
			} else if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(position), -1) + 1 FROM photos WHERE album_id = ?`,
				p.AlbumID).Scan(&position); err != nil {
				return err
			}
		} else if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MIN(position), 1) - 1 FROM photos WHERE album_id = ?`,
			p.AlbumID).Scan(&position); err != nil {
			return err
		}

		if _, err := tx.ExecContext(ctx, `INSERT INTO photos (id, household_id, album_id, client_id, source_id,
			sha256, width, height, taken_at, added_at, sort_at, position, caption, location, caption_position, fit)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			p.ID, p.HouseholdID, p.AlbumID, p.ClientID, source, p.SHA256, p.Width, p.Height, taken,
			ms(p.AddedAt), ms(sortAt), position, deref(p.Caption), deref(p.Location), p.CaptionPosition, p.Fit); err != nil {
			return err
		}

		frames, err := framesForAlbum(ctx, tx, p.AlbumID)
		ch.add(frames...)
		return err
	})
	if err != nil && strings.Contains(err.Error(), "UNIQUE constraint failed") {
		existing, findErr := s.FindUpload(ctx, p.HouseholdID, p.AlbumID, p.ClientID, source)
		if findErr == nil {
			return existing, false, nil
		}
	}
	if err != nil {
		return Photo{}, false, err
	}

	return p, true, nil
}

// SyncAlbum deletes the shared album's photos whose source id isn't listed,
// and returns their ids so the files can be removed.
func (s *Store) SyncAlbum(ctx context.Context, householdID, albumID string, sourceIDs []string, by string) ([]string, error) {
	keep := make(map[string]bool, len(sourceIDs))
	for _, id := range sourceIDs {
		keep[id] = true
	}

	var removed []string
	err := s.tx(ctx, func(tx *sql.Tx, ch *changes) error {
		var kind string
		err := tx.QueryRowContext(ctx, `SELECT kind FROM albums WHERE id = ? AND household_id = ?`, albumID, householdID).Scan(&kind)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if kind != "shared" {
			return ErrNotShared
		}

		rows, err := tx.QueryContext(ctx, `SELECT id, source_id FROM photos WHERE album_id = ?`, albumID)
		if err != nil {
			return err
		}
		for rows.Next() {
			var id, source string
			if err := rows.Scan(&id, &source); err != nil {
				rows.Close()
				return err
			}
			if !keep[source] {
				removed = append(removed, id)
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}

		for _, id := range removed {
			if _, err := tx.ExecContext(ctx, `DELETE FROM photos WHERE id = ?`, id); err != nil {
				return err
			}
		}

		if _, err := tx.ExecContext(ctx, `UPDATE albums SET last_synced_at = ?, last_synced_by = ? WHERE id = ?`,
			ms(s.now()), by, albumID); err != nil {
			return err
		}

		if len(removed) > 0 {
			frames, err := framesForAlbum(ctx, tx, albumID)
			if err != nil {
				return err
			}
			ch.add(frames...)
		}
		return nil
	})

	return removed, err
}

func (s *Store) DeletePhoto(ctx context.Context, householdID, id string) error {
	return s.tx(ctx, func(tx *sql.Tx, ch *changes) error {
		var albumID string
		err := tx.QueryRowContext(ctx, `SELECT album_id FROM photos WHERE id = ? AND household_id = ?`, id, householdID).Scan(&albumID)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}

		if _, err := tx.ExecContext(ctx, `DELETE FROM photos WHERE id = ?`, id); err != nil {
			return err
		}

		frames, err := framesForAlbum(ctx, tx, albumID)
		ch.add(frames...)
		return err
	})
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// PhotoPatch holds what a photo PATCH changes. A set field with an empty
// value clears the caption or location.
type PhotoPatch struct {
	Caption         *string
	Location        *string
	CaptionPosition *string
	Fit             *string
}

// UpdatePhoto changes a photo's caption, location or caption position, and
// bumps the frames showing its album.
func (s *Store) UpdatePhoto(ctx context.Context, householdID, id string, p PhotoPatch) (Photo, error) {
	err := s.tx(ctx, func(tx *sql.Tx, ch *changes) error {
		var albumID string
		err := tx.QueryRowContext(ctx, `SELECT album_id FROM photos WHERE id = ? AND household_id = ?`, id, householdID).Scan(&albumID)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}

		for _, f := range []struct {
			column string
			value  *string
		}{{"caption", p.Caption}, {"location", p.Location}, {"caption_position", p.CaptionPosition}, {"fit", p.Fit}} {
			if f.value == nil {
				continue
			}
			if _, err := tx.ExecContext(ctx, `UPDATE photos SET `+f.column+` = ? WHERE id = ?`, *f.value, id); err != nil {
				return err
			}
		}

		frames, err := framesForAlbum(ctx, tx, albumID)
		ch.add(frames...)
		return err
	})
	if err != nil {
		return Photo{}, err
	}
	return s.Photo(ctx, householdID, id)
}
