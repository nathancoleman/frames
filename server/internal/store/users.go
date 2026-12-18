package store

import (
	"context"
	"database/sql"
	"errors"
)

type Household struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type Notify struct {
	Touched bool `json:"touched"`
	Moved   bool `json:"moved"`
	Offline bool `json:"offline"`
}

// Allows reports whether these settings allow a push of this kind.
func (n Notify) Allows(kind string) bool {
	switch kind {
	case "touched":
		return n.Touched
	case "moved":
		return n.Moved
	case "offline":
		return n.Offline
	case "guest": // a visitor added a photo: always worth knowing
		return true
	}
	return false
}

type User struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Email       string `json:"email"`
	HouseholdID string `json:"-"`
	Notify      Notify `json:"-"`
}

type Device struct {
	Token       string
	Environment string
	UserID      string
}

// DefaultHouseholdName names the household created on the first sign-in.
const DefaultHouseholdName = "Home"

const userColumns = `id, name, email, household_id, notify_touched, notify_moved, notify_offline`

func scanUser(row interface{ Scan(...any) error }) (User, error) {
	var u User
	err := row.Scan(&u.ID, &u.Name, &u.Email, &u.HouseholdID, &u.Notify.Touched, &u.Notify.Moved, &u.Notify.Offline)
	if errors.Is(err, sql.ErrNoRows) {
		return u, ErrNotFound
	}
	return u, err
}

// SignIn finds or creates the user with this Apple sub. A new user joins the
// oldest household, which is created if there isn't one yet. A blank name or
// email leaves the saved one alone.
func (s *Store) SignIn(ctx context.Context, sub, name, email string) (User, Household, error) {
	var u User
	err := s.tx(ctx, func(tx *sql.Tx, _ *changes) error {
		var err error
		u, err = scanUser(tx.QueryRowContext(ctx, `SELECT `+userColumns+` FROM users WHERE apple_sub = ?`, sub))
		if err == nil {
			if name != "" && u.Name == "" {
				u.Name = name
			}
			if email != "" {
				u.Email = email
			}
			_, err = tx.ExecContext(ctx, `UPDATE users SET name = ?, email = ? WHERE id = ?`, u.Name, u.Email, u.ID)
			return err
		}
		if !errors.Is(err, ErrNotFound) {
			return err
		}

		var householdID string
		err = tx.QueryRowContext(ctx, `SELECT id FROM households ORDER BY created_at, id LIMIT 1`).Scan(&householdID)
		if errors.Is(err, sql.ErrNoRows) {
			householdID = NewID()
			_, err = tx.ExecContext(ctx, `INSERT INTO households (id, name, created_at) VALUES (?, ?, ?)`,
				householdID, DefaultHouseholdName, ms(s.now()))
		}
		if err != nil {
			return err
		}

		u = User{ID: NewID(), Name: name, Email: email, HouseholdID: householdID,
			Notify: Notify{Touched: true, Moved: true, Offline: true}}
		_, err = tx.ExecContext(ctx, `INSERT INTO users (id, apple_sub, name, email, household_id, created_at)
			VALUES (?, ?, ?, ?, ?, ?)`, u.ID, sub, u.Name, u.Email, householdID, ms(s.now()))
		return err
	})
	if err != nil {
		return User{}, Household{}, err
	}

	h, err := s.Household(ctx, u.HouseholdID)
	return u, h, err
}

func (s *Store) Household(ctx context.Context, id string) (Household, error) {
	var h Household
	err := s.db.QueryRowContext(ctx, `SELECT id, name FROM households WHERE id = ?`, id).Scan(&h.ID, &h.Name)
	if errors.Is(err, sql.ErrNoRows) {
		return h, ErrNotFound
	}
	return h, err
}

func (s *Store) CreateSession(ctx context.Context, userID, tokenHash string) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO sessions (token_hash, user_id, created_at) VALUES (?, ?, ?)`,
		tokenHash, userID, ms(s.now()))
	return err
}

// SessionUser returns the user signed in with this session.
func (s *Store) SessionUser(ctx context.Context, tokenHash string) (User, error) {
	return scanUser(s.db.QueryRowContext(ctx, `SELECT `+userColumns+` FROM users
		WHERE id = (SELECT user_id FROM sessions WHERE token_hash = ?)`, tokenHash))
}

// DeleteSession signs out, and forgets the devices that session registered.
func (s *Store) DeleteSession(ctx context.Context, tokenHash string) error {
	return s.tx(ctx, func(tx *sql.Tx, _ *changes) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM devices WHERE session_hash = ?`, tokenHash); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `DELETE FROM sessions WHERE token_hash = ?`, tokenHash)
		return err
	})
}

func (s *Store) SetNotify(ctx context.Context, userID string, n Notify) error {
	_, err := s.db.ExecContext(ctx, `UPDATE users SET notify_touched = ?, notify_moved = ?, notify_offline = ?
		WHERE id = ?`, n.Touched, n.Moved, n.Offline, userID)
	return err
}

// SaveDevice adds or moves an APNs token to this user and session.
func (s *Store) SaveDevice(ctx context.Context, userID, sessionHash, token, environment string) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO devices (token, user_id, session_hash, environment, created_at)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (token) DO UPDATE SET user_id = excluded.user_id, session_hash = excluded.session_hash,
			environment = excluded.environment`, token, userID, sessionHash, environment, ms(s.now()))
	return err
}

// DeleteDevice removes one of this user's devices. Someone else's token is
// left alone.
func (s *Store) DeleteDevice(ctx context.Context, userID, token string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM devices WHERE token = ? AND user_id = ?`, token, userID)
	return err
}

// ForgetDevice removes a token APNs said is no longer valid.
func (s *Store) ForgetDevice(ctx context.Context, token string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM devices WHERE token = ?`, token)
	return err
}

// PushTargets lists the devices of every user in the household whose
// settings allow this kind of push.
func (s *Store) PushTargets(ctx context.Context, householdID, kind string) ([]Device, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT d.token, d.environment, d.user_id,
			u.notify_touched, u.notify_moved, u.notify_offline
		FROM devices d JOIN users u ON u.id = d.user_id
		WHERE u.household_id = ? ORDER BY d.created_at, d.token`, householdID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []Device
	for rows.Next() {
		var d Device
		var n Notify
		if err := rows.Scan(&d.Token, &d.Environment, &d.UserID, &n.Touched, &n.Moved, &n.Offline); err != nil {
			return nil, err
		}
		if n.Allows(kind) {
			out = append(out, d)
		}
	}

	return out, rows.Err()
}

// NewHousehold creates an empty household. Sign-in always joins the oldest
// one; this and MoveUser are for when more households exist.
func (s *Store) NewHousehold(ctx context.Context, name string) (Household, error) {
	h := Household{ID: NewID(), Name: name}
	_, err := s.db.ExecContext(ctx, `INSERT INTO households (id, name, created_at) VALUES (?, ?, ?)`, h.ID, h.Name, ms(s.now()))
	return h, err
}

// MoveUser puts a user in another household.
func (s *Store) MoveUser(ctx context.Context, userID, householdID string) error {
	res, err := s.db.ExecContext(ctx, `UPDATE users SET household_id = ? WHERE id = ?`, householdID, userID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}
