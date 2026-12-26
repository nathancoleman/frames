package store

import (
	"context"
	"crypto/subtle"
	"database/sql"
	"errors"
	"time"
)

const (
	DefaultInterval    = 60
	DefaultOrientation = "landscape"
	// CommandTTL is how long a command waits for its frame.
	CommandTTL = 10 * time.Minute
	// MaxPlaylist caps how many photos one frame is sent.
	MaxPlaylist = 2000
	// KeepEvents is how many events are kept for each frame.
	KeepEvents = 500
)

type NightOff struct {
	Start string `json:"start"`
	End   string `json:"end"`
}

type Screen struct {
	Width  int `json:"width"`
	Height int `json:"height"`
}

type Current struct {
	PhotoID string `json:"photoId"`
	AlbumID string `json:"albumId"`
}

// Frame is a frame as the app sees it. The fields without JSON names are for
// the server only.
type Frame struct {
	ID              string     `json:"id"`
	Name            string     `json:"name"`
	Orientation     string     `json:"orientation"`
	IntervalSeconds int        `json:"intervalSeconds"`
	NightOff        *NightOff  `json:"nightOff"`
	Awake           bool       `json:"awake"`
	Online          bool       `json:"online"`
	LastSeenAt      *time.Time `json:"lastSeenAt"`
	AlbumIDs        []string   `json:"albumIds"`
	Current         *Current   `json:"current"`
	Model           string     `json:"model"`
	Screen          Screen     `json:"screen"`
	HasMotionSensor bool       `json:"hasMotionSensor"`
	ShowCaptions    bool       `json:"showCaptions"`
	ShowLocation    bool       `json:"showLocation"`
	// Standing is the way the frame last said it's showing photos, "landscape" or "portrait";
	// empty until it says. With orientation auto it follows the frame being turned.
	Standing string `json:"standing,omitempty"`
	// GuestUploads lets anyone at the frame add a photo through the QR code on its controls.
	GuestUploads bool `json:"guestUploads"`
	// HiddenCount is how many photos were hidden from this frame's screen.
	HiddenCount int `json:"hiddenCount"`
	// Paused is the frame holding on its current photo (from its controls or the app).
	Paused bool `json:"paused"`
	// EasyToSee draws bigger captions and fewer, bigger controls with more contrast.
	EasyToSee bool `json:"easyToSee"`
	// Brightness is the screen's brightness, 10 to 100 percent.
	Brightness int `json:"brightness"`

	HouseholdID string `json:"-"`
	Rev         int64  `json:"-"`
}

// Hello is what a frame sends when it starts.
type Hello struct {
	ID              string
	SecretHash      string
	ClaimKeyHash    string
	Model           string
	Screen          Screen
	Version         string
	HasMotionSensor bool
}

type PlaylistItem struct {
	PhotoID         string  `json:"photoId"`
	AlbumID         string  `json:"albumId"`
	Caption         *string `json:"caption"`
	Location        *string `json:"location"`
	CaptionPosition string  `json:"captionPosition"`
	Width           int     `json:"width"` // the original's size, so the frame can choose fill or contain
	Height          int     `json:"height"`
	Fit             string  `json:"fit"` // auto, cover or whole
}

type Command struct {
	ID      string  `json:"id"`
	Action  string  `json:"action"`
	PhotoID *string `json:"photoId"`
}

// FrameState is what a frame is told to show.
type FrameState struct {
	Rev             int64          `json:"rev"`
	Claimed         bool           `json:"claimed"`
	Name            string         `json:"name"`
	Orientation     string         `json:"orientation"`
	IntervalSeconds int            `json:"intervalSeconds"`
	NightOff        *NightOff      `json:"nightOff"`
	Awake           bool           `json:"awake"`
	ShowCaptions    bool           `json:"showCaptions"`
	ShowLocation    bool           `json:"showLocation"`
	EasyToSee       bool           `json:"easyToSee"`
	Brightness      int            `json:"brightness"`
	Playlist        []PlaylistItem `json:"playlist"`
	Commands        []Command      `json:"commands"`
	// GuestURL is the page the frame's QR code opens to add a photo; empty when guests can't.
	GuestURL string `json:"guestUrl,omitempty"`
	// GuestCode is the same page as a short code to type at the site, and SiteURL where.
	GuestCode string `json:"guestCode,omitempty"`
	SiteURL   string `json:"siteUrl,omitempty"`
}

type Event struct {
	Kind    string    `json:"kind"`
	At      time.Time `json:"at"`
	Detail  string    `json:"detail"`
	PhotoID string    `json:"photoId,omitempty"`
}

// FramePatch holds the settings a PATCH changes. Nil fields stay the same;
// SetNightOff with a nil NightOff turns night-off mode off.
type FramePatch struct {
	Name            *string
	Orientation     *string
	IntervalSeconds *int
	SetNightOff     bool
	NightOff        *NightOff
	AlbumIDs        *[]string
	ShowCaptions    *bool
	ShowLocation    *bool
	GuestUploads    *bool
	EasyToSee       *bool
	Brightness      *int
}

const frameSelect = `SELECT f.id, f.name, f.orientation, f.interval_seconds, f.night_start, f.night_end,
	f.awake, f.online, f.last_seen_at, f.model, f.screen_width, f.screen_height, f.has_motion,
	f.show_captions, f.show_location, COALESCE(f.household_id, ''), f.rev, f.current_photo_id, COALESCE(p.album_id, ''),
	f.standing, f.guest_uploads, (SELECT COUNT(*) FROM frame_hidden h WHERE h.frame_id = f.id), f.paused, f.easy_to_see, f.brightness
	FROM frames f LEFT JOIN photos p ON p.id = f.current_photo_id AND p.household_id = f.household_id `

func scanFrame(row interface{ Scan(...any) error }) (Frame, error) {
	var f Frame
	var nightStart, nightEnd, currentPhoto, currentAlbum string
	var lastSeen sql.NullInt64
	err := row.Scan(&f.ID, &f.Name, &f.Orientation, &f.IntervalSeconds, &nightStart, &nightEnd,
		&f.Awake, &f.Online, &lastSeen, &f.Model, &f.Screen.Width, &f.Screen.Height, &f.HasMotionSensor,
		&f.ShowCaptions, &f.ShowLocation, &f.HouseholdID, &f.Rev, &currentPhoto, &currentAlbum, &f.Standing, &f.GuestUploads, &f.HiddenCount, &f.Paused, &f.EasyToSee, &f.Brightness)
	if errors.Is(err, sql.ErrNoRows) {
		return f, ErrNotFound
	}
	if err != nil {
		return f, err
	}

	if nightStart != "" {
		f.NightOff = &NightOff{Start: nightStart, End: nightEnd}
	}
	f.LastSeenAt = nullTime(lastSeen)
	if currentPhoto != "" && currentAlbum != "" {
		f.Current = &Current{PhotoID: currentPhoto, AlbumID: currentAlbum}
	}
	f.AlbumIDs = []string{}

	return f, nil
}

func (s *Store) loadAlbumIDs(ctx context.Context, q querier, f *Frame) error {
	ids, err := queryStrings(ctx, q, `SELECT album_id FROM frame_albums WHERE frame_id = ? ORDER BY rowid`, f.ID)
	if ids != nil {
		f.AlbumIDs = ids
	}
	return err
}

type rowQuerier interface {
	querier
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func (s *Store) frame(ctx context.Context, q rowQuerier, householdID, id string) (Frame, error) {
	f, err := scanFrame(q.QueryRowContext(ctx, frameSelect+`WHERE f.id = ? AND f.household_id = ?`, id, householdID))
	if err != nil {
		return f, err
	}
	return f, s.loadAlbumIDs(ctx, q, &f)
}

// Frame returns one of the household's frames.
func (s *Store) Frame(ctx context.Context, householdID, id string) (Frame, error) {
	return s.frame(ctx, s.db, householdID, id)
}

// FrameByID returns a frame whoever owns it, for the server's own use.
func (s *Store) FrameByID(ctx context.Context, id string) (Frame, error) {
	f, err := scanFrame(s.db.QueryRowContext(ctx, frameSelect+`WHERE f.id = ?`, id))
	if err != nil {
		return f, err
	}
	return f, s.loadAlbumIDs(ctx, s.db, &f)
}

func (s *Store) Frames(ctx context.Context, householdID string) ([]Frame, error) {
	rows, err := s.db.QueryContext(ctx, frameSelect+`WHERE f.household_id = ? ORDER BY f.position, f.name, f.id`, householdID)
	if err != nil {
		return nil, err
	}

	frames := []Frame{}
	for rows.Next() {
		f, err := scanFrame(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		frames = append(frames, f)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	for i := range frames {
		if err := s.loadAlbumIDs(ctx, s.db, &frames[i]); err != nil {
			return nil, err
		}
	}

	return frames, nil
}

// Hello registers a frame on first contact. Later calls must come with the
// same secret hash (ErrUnauthorized otherwise) and update what the frame
// reports about itself. It counts as a heartbeat.
func (s *Store) Hello(ctx context.Context, h Hello) (claimed bool, err error) {
	now := s.now()
	err = s.tx(ctx, func(tx *sql.Tx, _ *changes) error {
		var secretHash string
		var householdID sql.NullString
		err := tx.QueryRowContext(ctx, `SELECT secret_hash, household_id FROM frames WHERE id = ?`, h.ID).
			Scan(&secretHash, &householdID)
		if errors.Is(err, sql.ErrNoRows) {
			_, err = tx.ExecContext(ctx, `INSERT INTO frames (id, secret_hash, claim_key_hash, model,
				screen_width, screen_height, version, has_motion, online, last_seen_at, created_at)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, 1, ?, ?)`, h.ID, h.SecretHash, h.ClaimKeyHash, h.Model,
				h.Screen.Width, h.Screen.Height, h.Version, h.HasMotionSensor, ms(now), ms(now))
			return err
		}
		if err != nil {
			return err
		}

		if subtle.ConstantTimeCompare([]byte(secretHash), []byte(h.SecretHash)) != 1 {
			return ErrUnauthorized
		}

		claimed = householdID.Valid
		_, err = tx.ExecContext(ctx, `UPDATE frames SET claim_key_hash = ?, model = ?, screen_width = ?,
			screen_height = ?, version = ?, has_motion = ? WHERE id = ?`, h.ClaimKeyHash, h.Model,
			h.Screen.Width, h.Screen.Height, h.Version, h.HasMotionSensor, h.ID)
		if err != nil {
			return err
		}

		return heartbeat(ctx, tx, h.ID, now)
	})

	return claimed, err
}

// heartbeat records that the frame checked in, and an online event if it had
// been marked offline.
func heartbeat(ctx context.Context, tx *sql.Tx, id string, now time.Time) error {
	var online bool
	if err := tx.QueryRowContext(ctx, `SELECT online FROM frames WHERE id = ?`, id).Scan(&online); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}

	if _, err := tx.ExecContext(ctx, `UPDATE frames SET last_seen_at = ?, online = 1 WHERE id = ?`, ms(now), id); err != nil {
		return err
	}

	if !online {
		return insertEvent(ctx, tx, id, Event{Kind: "online", At: now})
	}

	return nil
}

// Heartbeat records a frame's state request.
func (s *Store) Heartbeat(ctx context.Context, id string) error {
	return s.tx(ctx, func(tx *sql.Tx, _ *changes) error { return heartbeat(ctx, tx, id, s.now()) })
}

// FrameSecretHash returns the hash a frame's secret must match.
func (s *Store) FrameSecretHash(ctx context.Context, id string) (string, error) {
	var hash string
	err := s.db.QueryRowContext(ctx, `SELECT secret_hash FROM frames WHERE id = ?`, id).Scan(&hash)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return hash, err
}

func (s *Store) FrameRev(ctx context.Context, id string) (int64, error) {
	var rev int64
	err := s.db.QueryRowContext(ctx, `SELECT rev FROM frames WHERE id = ?`, id).Scan(&rev)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrNotFound
	}
	return rev, err
}

// FrameState builds what the frame shows: its settings, its playlist (albums
// in household order, each in album order, without repeats) and the commands
// it hasn't done yet.
func (s *Store) FrameState(ctx context.Context, id string) (FrameState, error) {
	st := FrameState{Playlist: []PlaylistItem{}, Commands: []Command{}}
	var nightStart, nightEnd string
	var householdID sql.NullString
	err := s.db.QueryRowContext(ctx, `SELECT rev, household_id, name, orientation, interval_seconds,
		night_start, night_end, awake, show_captions, show_location, easy_to_see, brightness FROM frames WHERE id = ?`, id).Scan(&st.Rev,
		&householdID, &st.Name, &st.Orientation, &st.IntervalSeconds, &nightStart, &nightEnd, &st.Awake,
		&st.ShowCaptions, &st.ShowLocation, &st.EasyToSee, &st.Brightness)
	if errors.Is(err, sql.ErrNoRows) {
		return st, ErrNotFound
	}
	if err != nil {
		return st, err
	}

	st.Claimed = householdID.Valid
	if nightStart != "" {
		st.NightOff = &NightOff{Start: nightStart, End: nightEnd}
	}
	if !st.Claimed {
		return st, nil
	}

	rows, err := s.db.QueryContext(ctx, `SELECT p.id, p.album_id, p.sha256, p.source_id, p.caption, p.location, p.caption_position, p.width, p.height, p.fit
		FROM photos p JOIN frame_albums fa ON fa.album_id = p.album_id JOIN albums a ON a.id = p.album_id
		WHERE fa.frame_id = ? AND p.household_id = ?
		AND p.id NOT IN (SELECT photo_id FROM frame_hidden WHERE frame_id = fa.frame_id)
		ORDER BY a.position, a.created_at DESC, a.id, p.position, p.added_at DESC, p.id`, id, householdID.String)
	if err != nil {
		return st, err
	}
	seen := map[string]bool{}
	for rows.Next() {
		var item PlaylistItem
		var sum, source, caption, location string
		if err := rows.Scan(&item.PhotoID, &item.AlbumID, &sum, &source, &caption, &location, &item.CaptionPosition, &item.Width, &item.Height, &item.Fit); err != nil {
			rows.Close()
			return st, err
		}
		// The same picture can be in two albums, as two photos.
		item.Caption, item.Location = nullString(caption), nullString(location)
		keys := []string{"id:" + item.PhotoID, "sha:" + sum}
		if source != "" {
			keys = append(keys, "source:"+source)
		}
		dup := false
		for _, k := range keys {
			dup = dup || seen[k]
			seen[k] = true
		}
		if dup {
			continue
		}
		st.Playlist = append(st.Playlist, item)
		if len(st.Playlist) == MaxPlaylist {
			break
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return st, err
	}

	rows, err = s.db.QueryContext(ctx, `SELECT id, action, photo_id FROM commands
		WHERE frame_id = ? AND done = 0 AND expires_at > ? ORDER BY created_at, rowid`, id, ms(s.now()))
	if err != nil {
		return st, err
	}
	defer rows.Close()
	for rows.Next() {
		var c Command
		var photo string
		if err := rows.Scan(&c.ID, &c.Action, &photo); err != nil {
			return st, err
		}
		c.PhotoID = nullString(photo)
		st.Commands = append(st.Commands, c)
	}

	return st, rows.Err()
}

// ClaimTarget returns what a claim is checked against. householdID is "" for
// an unclaimed frame.
func (s *Store) ClaimTarget(ctx context.Context, frameID string) (claimKeyHash, householdID string, err error) {
	var hh sql.NullString
	err = s.db.QueryRowContext(ctx, `SELECT claim_key_hash, household_id FROM frames WHERE id = ?`, frameID).
		Scan(&claimKeyHash, &hh)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", ErrNotFound
	}
	return claimKeyHash, hh.String, err
}

// Claim gives an unclaimed frame to a household. Claiming a frame the household
// already has (set up again, say on new Wi-Fi) keeps its name: the app sends its
// default name before it knows which frame it is. ErrConflict means another
// household has it. An empty
// orientation means auto for a new frame with a motion sensor, landscape for
// one without, and no change for a frame the household already has.
func (s *Store) Claim(ctx context.Context, householdID, frameID, name, orientation string) (Frame, error) {
	var f Frame
	err := s.tx(ctx, func(tx *sql.Tx, ch *changes) error {
		var current sql.NullString
		var hasMotion bool
		var was string
		err := tx.QueryRowContext(ctx, `SELECT household_id, has_motion, orientation FROM frames WHERE id = ?`, frameID).
			Scan(&current, &hasMotion, &was)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if current.Valid && current.String != householdID {
			return ErrConflict
		}
		if orientation == "" {
			switch {
			case current.Valid: // claiming our own frame again: keep what it has
				orientation = was
			case hasMotion: // a new frame that can tell which way is down follows it
				orientation = "auto"
			default:
				orientation = DefaultOrientation
			}
		}
		if orientation == "auto" && !hasMotion {
			return ErrNoMotionSensor
		}

		if current.Valid {
			_, err = tx.ExecContext(ctx, `UPDATE frames SET orientation = ? WHERE id = ?`, orientation, frameID)
		} else {
			// A new frame goes last.
			_, err = tx.ExecContext(ctx, `UPDATE frames SET household_id = ?, name = ?, orientation = ?,
				position = (SELECT COALESCE(MAX(position), -1) + 1 FROM frames WHERE household_id = ?)
				WHERE id = ?`, householdID, name, orientation, householdID, frameID)
		}
		if err != nil {
			return err
		}
		ch.add(frameID)
		return nil
	})
	if err != nil {
		return f, err
	}

	return s.Frame(ctx, householdID, frameID)
}

// ErrNoMotionSensor is returned for orientation auto on a frame without one.
var ErrNoMotionSensor = errors.New("orientation auto needs a frame with a motion sensor")

// ErrUnknownAlbum is returned when a frame is given an album the household
// doesn't have.
var ErrUnknownAlbum = errors.New("unknown album")

// UpdateFrame applies a PATCH.
func (s *Store) UpdateFrame(ctx context.Context, householdID, id string, p FramePatch) (Frame, error) {
	err := s.tx(ctx, func(tx *sql.Tx, ch *changes) error {
		f, err := s.frame(ctx, tx, householdID, id)
		if err != nil {
			return err
		}

		if p.Name != nil {
			f.Name = *p.Name
		}
		if p.Orientation != nil {
			if *p.Orientation == "auto" && !f.HasMotionSensor {
				return ErrNoMotionSensor
			}
			f.Orientation = *p.Orientation
		}
		if p.IntervalSeconds != nil {
			f.IntervalSeconds = *p.IntervalSeconds
		}
		if p.SetNightOff {
			f.NightOff = p.NightOff
		}
		if p.ShowCaptions != nil {
			f.ShowCaptions = *p.ShowCaptions
		}
		if p.ShowLocation != nil {
			f.ShowLocation = *p.ShowLocation
		}
		if p.GuestUploads != nil {
			f.GuestUploads = *p.GuestUploads
		}
		if p.EasyToSee != nil {
			f.EasyToSee = *p.EasyToSee
		}
		if p.Brightness != nil {
			f.Brightness = *p.Brightness
		}
		var start, end string
		if f.NightOff != nil {
			start, end = f.NightOff.Start, f.NightOff.End
		}

		if _, err := tx.ExecContext(ctx, `UPDATE frames SET name = ?, orientation = ?, interval_seconds = ?,
			night_start = ?, night_end = ?, show_captions = ?, show_location = ?, guest_uploads = ?, easy_to_see = ?, brightness = ? WHERE id = ?`, f.Name,
			f.Orientation, f.IntervalSeconds, start, end, f.ShowCaptions, f.ShowLocation, f.GuestUploads, f.EasyToSee, f.Brightness, id); err != nil {
			return err
		}

		if p.AlbumIDs != nil {
			if _, err := tx.ExecContext(ctx, `DELETE FROM frame_albums WHERE frame_id = ?`, id); err != nil {
				return err
			}
			for _, albumID := range *p.AlbumIDs {
				var ok bool
				if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM albums WHERE id = ? AND household_id = ?)`,
					albumID, householdID).Scan(&ok); err != nil {
					return err
				}
				if !ok {
					return ErrUnknownAlbum
				}
				if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO frame_albums (frame_id, album_id) VALUES (?, ?)`,
					id, albumID); err != nil {
					return err
				}
			}
		}

		ch.add(id)
		return nil
	})
	if err != nil {
		return Frame{}, err
	}

	return s.Frame(ctx, householdID, id)
}

// Unclaim removes a frame from its household. Its settings, albums, commands
// and events are reset, so its next state says claimed: false.
func (s *Store) Unclaim(ctx context.Context, householdID, id string) error {
	return s.tx(ctx, func(tx *sql.Tx, ch *changes) error {
		res, err := tx.ExecContext(ctx, `UPDATE frames SET household_id = NULL, name = '', orientation = ?,
			interval_seconds = ?, night_start = '', night_end = '', awake = 1, current_photo_id = '',
			show_captions = 1, show_location = 1
			WHERE id = ? AND household_id = ?`, DefaultOrientation, DefaultInterval, id, householdID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrNotFound
		}

		for _, q := range []string{
			`DELETE FROM frame_albums WHERE frame_id = ?`,
			`DELETE FROM commands WHERE frame_id = ?`,
			`DELETE FROM events WHERE frame_id = ?`,
		} {
			if _, err := tx.ExecContext(ctx, q, id); err != nil {
				return err
			}
		}

		ch.add(id)
		return nil
	})
}

// ErrUnknownPhoto is returned for a show command with a photo the household
// doesn't have.
var ErrUnknownPhoto = errors.New("unknown photo")

// QueueCommand queues a command for one of the household's frames. sleep and
// wake also set the frame's awake setting.
func (s *Store) QueueCommand(ctx context.Context, householdID, frameID, action, photoID string) (Command, error) {
	var c Command
	err := s.tx(ctx, func(tx *sql.Tx, ch *changes) error {
		if _, err := s.frame(ctx, tx, householdID, frameID); err != nil {
			return err
		}

		if photoID != "" {
			var ok bool
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM photos WHERE id = ? AND household_id = ?)`,
				photoID, householdID).Scan(&ok); err != nil {
				return err
			}
			if !ok {
				return ErrUnknownPhoto
			}
		}

		switch action {
		case "sleep", "wake":
			if _, err := tx.ExecContext(ctx, `UPDATE frames SET awake = ? WHERE id = ?`, action == "wake", frameID); err != nil {
				return err
			}
		}

		now := s.now()
		c = Command{ID: NewID(), Action: action, PhotoID: nullString(photoID)}
		if _, err := tx.ExecContext(ctx, `INSERT INTO commands (id, frame_id, action, photo_id, created_at, expires_at)
			VALUES (?, ?, ?, ?, ?, ?)`, c.ID, frameID, action, photoID, ms(now), ms(now.Add(CommandTTL))); err != nil {
			return err
		}

		ch.add(frameID)
		return nil
	})

	return c, err
}

// CommandDone marks one of the frame's commands done.
func (s *Store) CommandDone(ctx context.Context, frameID, commandID string) error {
	res, err := s.db.ExecContext(ctx, `UPDATE commands SET done = 1 WHERE id = ? AND frame_id = ?`, commandID, frameID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func insertEvent(ctx context.Context, tx *sql.Tx, frameID string, e Event) error {
	if _, err := tx.ExecContext(ctx, `INSERT INTO events (frame_id, kind, at, detail, photo_id) VALUES (?, ?, ?, ?, ?)`,
		frameID, e.Kind, ms(e.At), e.Detail, e.PhotoID); err != nil {
		return err
	}

	_, err := tx.ExecContext(ctx, `DELETE FROM events WHERE frame_id = ? AND seq <= (
		SELECT seq FROM events WHERE frame_id = ? ORDER BY seq DESC LIMIT 1 OFFSET ?)`, frameID, frameID, KeepEvents)
	return err
}

// AddEvents stores events a frame sent. showing sets the frame's current
// photo, turned the way it's standing, and slept and woke its awake setting.
func (s *Store) AddEvents(ctx context.Context, frameID string, events []Event) error {
	return s.tx(ctx, func(tx *sql.Tx, ch *changes) error {
		var householdID sql.NullString
		var awake bool
		err := tx.QueryRowContext(ctx, `SELECT household_id, awake FROM frames WHERE id = ?`, frameID).Scan(&householdID, &awake)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}

		for _, e := range events {
			if err := insertEvent(ctx, tx, frameID, e); err != nil {
				return err
			}

			switch e.Kind {
			case "showing":
				if e.PhotoID == "" || !householdID.Valid {
					continue
				}
				if _, err := tx.ExecContext(ctx, `UPDATE frames SET current_photo_id = ? WHERE id = ? AND EXISTS (
					SELECT 1 FROM photos WHERE id = ? AND household_id = ?)`,
					e.PhotoID, frameID, e.PhotoID, householdID.String); err != nil {
					return err
				}
			case "paused", "resumed":
				if _, err := tx.ExecContext(ctx, `UPDATE frames SET paused = ? WHERE id = ?`, e.Kind == "paused", frameID); err != nil {
					return err
				}
			case "turned":
				if e.Detail != "landscape" && e.Detail != "portrait" {
					continue
				}
				if _, err := tx.ExecContext(ctx, `UPDATE frames SET standing = ? WHERE id = ?`, e.Detail, frameID); err != nil {
					return err
				}
			case "slept", "woke":
				if now := e.Kind == "woke"; now != awake {
					awake = now
					if _, err := tx.ExecContext(ctx, `UPDATE frames SET awake = ? WHERE id = ?`, awake, frameID); err != nil {
						return err
					}
					ch.add(frameID)
				}
			}
		}

		return nil
	})
}

// Events lists a household frame's events, newest first.
func (s *Store) Events(ctx context.Context, householdID, frameID string, limit int) ([]Event, error) {
	if _, err := s.Frame(ctx, householdID, frameID); err != nil {
		return nil, err
	}

	rows, err := s.db.QueryContext(ctx, `SELECT kind, at, detail, photo_id FROM events WHERE frame_id = ?
		ORDER BY at DESC, seq DESC LIMIT ?`, frameID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	events := []Event{}
	for rows.Next() {
		var e Event
		var at int64
		if err := rows.Scan(&e.Kind, &at, &e.Detail, &e.PhotoID); err != nil {
			return nil, err
		}
		e.At = fromMS(at)
		events = append(events, e)
	}

	return events, rows.Err()
}

// MarkOffline marks frames last seen before cutoff as offline, records an
// offline event for each and returns them.
func (s *Store) MarkOffline(ctx context.Context, cutoff time.Time) ([]Frame, error) {
	var frames []Frame
	err := s.tx(ctx, func(tx *sql.Tx, _ *changes) error {
		ids, err := queryStrings(ctx, tx, `SELECT id FROM frames WHERE online = 1 AND last_seen_at < ?`, ms(cutoff))
		if err != nil {
			return err
		}

		now := s.now()
		for _, id := range ids {
			if _, err := tx.ExecContext(ctx, `UPDATE frames SET online = 0 WHERE id = ?`, id); err != nil {
				return err
			}
			if err := insertEvent(ctx, tx, id, Event{Kind: "offline", At: now}); err != nil {
				return err
			}
			f, err := scanFrame(tx.QueryRowContext(ctx, frameSelect+`WHERE f.id = ?`, id))
			if err != nil {
				return err
			}
			frames = append(frames, f)
		}
		return nil
	})

	return frames, err
}

// Cleanup deletes commands that are done or expired more than a day ago.
func (s *Store) Cleanup(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM commands WHERE expires_at < ?`, ms(s.now().Add(-24*time.Hour)))
	return err
}
