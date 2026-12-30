package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"errors"
	"net/url"
	"strconv"
	"time"

	_ "modernc.org/sqlite"
)

const schema = `
CREATE TABLE IF NOT EXISTS settings (
	id        INTEGER PRIMARY KEY CHECK (id = 1),
	bride     TEXT NOT NULL DEFAULT '',
	groom     TEXT NOT NULL DEFAULT '',
	date      TEXT NOT NULL DEFAULT '',
	time      TEXT NOT NULL DEFAULT '',
	ceremony  TEXT NOT NULL DEFAULT '',
	reception TEXT NOT NULL DEFAULT '',
	deadline  TEXT NOT NULL DEFAULT '2027-07-15',
	city      TEXT NOT NULL DEFAULT 'Juazeiro',
	reception_time TEXT NOT NULL DEFAULT '', -- empty means 2 hours after the ceremony
	music      TEXT NOT NULL DEFAULT '', -- name of the uploaded file, as the couple knows it
	music_file TEXT NOT NULL DEFAULT '', -- its name in the data folder
	music_start TEXT NOT NULL DEFAULT '0', -- second where the music starts
	music_loop TEXT NOT NULL DEFAULT '1',
	photo      TEXT NOT NULL DEFAULT '', -- file name in the data folder
	photo_focus TEXT NOT NULL DEFAULT '50' -- percentage: the part that shows when the photo is cropped
);
INSERT OR IGNORE INTO settings (id) VALUES (1);
CREATE TABLE IF NOT EXISTS verses (
	id    INTEGER PRIMARY KEY AUTOINCREMENT,
	ref   TEXT NOT NULL,
	text  TEXT NOT NULL,
	align TEXT NOT NULL DEFAULT 'center'
);
CREATE TABLE IF NOT EXISTS groups (
	id         INTEGER PRIMARY KEY AUTOINCREMENT,
	token      TEXT NOT NULL UNIQUE,
	name       TEXT NOT NULL,
	deleted_at INTEGER
);
CREATE TABLE IF NOT EXISTS guests (
	id         INTEGER PRIMARY KEY AUTOINCREMENT,
	group_id   INTEGER NOT NULL REFERENCES groups(id) ON DELETE CASCADE,
	name       TEXT NOT NULL,
	answer     TEXT NOT NULL DEFAULT '' CHECK (answer IN ('', 'yes', 'no')),
	diet       TEXT NOT NULL DEFAULT '',
	token      TEXT NOT NULL DEFAULT '', -- the guest's own link
	message    TEXT NOT NULL DEFAULT '', -- shown only on that link
	deleted_at INTEGER
);
CREATE INDEX IF NOT EXISTS guests_group ON guests(group_id);
CREATE TABLE IF NOT EXISTS admins (
	id            INTEGER PRIMARY KEY AUTOINCREMENT,
	email         TEXT NOT NULL UNIQUE,
	password_hash TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS sessions (
	token_hash BLOB PRIMARY KEY,
	admin_id   INTEGER NOT NULL REFERENCES admins(id) ON DELETE CASCADE,
	expires_at INTEGER NOT NULL
);`

var (
	errNotFound = errors.New("not found")
	errLimit    = errors.New("limit reached")
)

const (
	maxGroups         = 1000
	maxGuestsPerGroup = 60
	undoWindow        = 24 * time.Hour
	sessionLifetime   = 7 * 24 * time.Hour
)

type settings struct {
	Bride, Groom, Date, Time, ReceptionTime, City, Ceremony, Reception, Deadline string
	Music, MusicFile                                                             string
	MusicStart                                                                   int // seconds
	MusicLoop                                                                    bool
	Photo, PhotoFocus                                                            string
}

// ReceptionClock returns the chosen reception time or, without one, 2 hours after the ceremony.
func (c settings) ReceptionClock() (string, bool) {
	if v, ok := clock(c.ReceptionTime, 0); ok {
		return v, true
	}
	return clock(c.Time, 2)
}

type guest struct {
	ID      int64
	GroupID int64
	Name    string
	Answer  string // "", "yes" or "no"
	Diet    string
	Token   string
	Message string
}

type group struct {
	ID     int64
	Token  string
	Name   string
	Guests []guest
	// Personal is set when the link belongs to one guest: Token is then theirs and Guests holds only them.
	Personal bool
}

type store struct{ db *sql.DB }

func openStore(path string) (*store, error) {
	q := url.Values{"_pragma": {"journal_mode(WAL)", "synchronous(NORMAL)", "foreign_keys(1)", "busy_timeout(5000)", "secure_delete(1)"}, "_txlock": {"immediate"}}
	db, err := sql.Open("sqlite", "file:"+path+"?"+q.Encode())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(4)
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, err
	}
	if err := errors.Join(addColumns(db), addGuestTokens(db)); err != nil {
		db.Close()
		return nil, err
	}
	return &store{db}, nil
}

// addGuestTokens gives a link to guests created before individual links existed.
func addGuestTokens(db *sql.DB) error {
	for {
		var id int64
		err := db.QueryRow(`SELECT id FROM guests WHERE token = '' LIMIT 1`).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			_, err = db.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS guests_token ON guests(token)`)
			return err
		}
		if err != nil {
			return err
		}
		if _, err := db.Exec(`UPDATE guests SET token = ? WHERE id = ?`, newToken(), id); err != nil {
			return err
		}
	}
}

// addColumns upgrades databases created before these columns existed.
func addColumns(db *sql.DB) error {
	for _, c := range [][3]string{
		{"settings", "city", "'Juazeiro'"}, {"settings", "reception_time", "''"}, {"settings", "music", "''"}, {"settings", "music_file", "''"},
		{"settings", "music_start", "'0'"}, {"settings", "music_loop", "'1'"},
		{"settings", "photo", "''"}, {"settings", "photo_focus", "'50'"},
		{"guests", "token", "''"}, {"guests", "message", "''"},
	} {
		var n int
		if err := db.QueryRow(`SELECT count(*) FROM pragma_table_info(?) WHERE name = ?`, c[0], c[1]).Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			continue
		}
		if _, err := db.Exec(`ALTER TABLE ` + c[0] + ` ADD COLUMN ` + c[1] + ` TEXT NOT NULL DEFAULT ` + c[2]); err != nil {
			return err
		}
	}
	return nil
}

func (s *store) Close() error                   { return s.db.Close() }
func (s *store) Ping(ctx context.Context) error { return s.db.PingContext(ctx) }

// newToken returns 256 bits of randomness in URL-safe form.
func newToken() string {
	b := make([]byte, 32)
	rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

func (s *store) Settings(ctx context.Context) (c settings, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT bride, groom, date, time, reception_time, city, ceremony, reception, deadline, music, music_file, music_start, music_loop, photo, photo_focus FROM settings WHERE id = 1`).
		Scan(&c.Bride, &c.Groom, &c.Date, &c.Time, &c.ReceptionTime, &c.City, &c.Ceremony, &c.Reception, &c.Deadline, &c.Music, &c.MusicFile, &c.MusicStart, &c.MusicLoop, &c.Photo, &c.PhotoFocus)
	return
}

func (s *store) SaveSettings(ctx context.Context, c settings) error {
	_, err := s.db.ExecContext(ctx, `UPDATE settings SET bride=?, groom=?, date=?, time=?, reception_time=?, city=?, ceremony=?, reception=?, deadline=? WHERE id = 1`,
		c.Bride, c.Groom, c.Date, c.Time, c.ReceptionTime, c.City, c.Ceremony, c.Reception, c.Deadline)
	return err
}

// SetMusic changes the background music and returns the file it replaces.
func (s *store) SetMusic(ctx context.Context, name, file string) (old string, err error) {
	return s.swapFile(ctx, `SELECT music_file FROM settings WHERE id = 1`, `UPDATE settings SET music = ?, music_file = ?, music_start = '0' WHERE id = 1`, name, file)
}

func (s *store) SetMusicOptions(ctx context.Context, start int, loop bool) error {
	return s.one(ctx, `UPDATE settings SET music_start = ?, music_loop = ? WHERE id = 1`, start, loop)
}

// SetPhoto changes the couple's photo and returns the file it replaces.
func (s *store) SetPhoto(ctx context.Context, file string) (old string, err error) {
	return s.swapFile(ctx, `SELECT photo FROM settings WHERE id = 1`, `UPDATE settings SET photo = ?, photo_focus = '50' WHERE id = 1`, file)
}

func (s *store) SetPhotoFocus(ctx context.Context, percent int) error {
	return s.one(ctx, `UPDATE settings SET photo_focus = ? WHERE id = 1`, strconv.Itoa(percent))
}

func (s *store) swapFile(ctx context.Context, current, update string, args ...any) (old string, err error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	if err := tx.QueryRowContext(ctx, current).Scan(&old); err != nil {
		return "", err
	}
	if _, err := tx.ExecContext(ctx, update, args...); err != nil {
		return "", err
	}
	return old, tx.Commit()
}

func (s *store) Verses(ctx context.Context) ([]verse, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, ref, text, align FROM verses ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []verse
	for rows.Next() {
		var v verse
		if err := rows.Scan(&v.ID, &v.Ref, &v.Text, &v.Align); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func (s *store) AddVerse(ctx context.Context, v verse) error {
	_, err := s.insertLimited(ctx, `INSERT INTO verses (ref, text, align) SELECT ?, ?, ? WHERE (SELECT COUNT(*) FROM verses) < ?`, v.Ref, v.Text, v.Align, maxVerses)
	return err
}

func (s *store) SaveVerse(ctx context.Context, v verse) error {
	return s.one(ctx, `UPDATE verses SET ref = ?, text = ?, align = ? WHERE id = ?`, v.Ref, v.Text, v.Align, v.ID)
}

func (s *store) DeleteVerse(ctx context.Context, id int64) error {
	return s.one(ctx, `DELETE FROM verses WHERE id = ?`, id)
}

func (s *store) guests(ctx context.Context, where string, args ...any) ([]guest, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, group_id, name, answer, diet, token, message FROM guests WHERE deleted_at IS NULL `+where+` ORDER BY id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []guest
	for rows.Next() {
		var g guest
		if err := rows.Scan(&g.ID, &g.GroupID, &g.Name, &g.Answer, &g.Diet, &g.Token, &g.Message); err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

// GroupByToken finds the invitation behind a link, which belongs to a whole family or to one guest.
func (s *store) GroupByToken(ctx context.Context, token string) (g group, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT id, token, name FROM groups WHERE token = ? AND deleted_at IS NULL`, token).Scan(&g.ID, &g.Token, &g.Name)
	if err == nil {
		g.Guests, err = s.guests(ctx, `AND group_id = ?`, g.ID)
		return g, err
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return g, err
	}
	g.Guests, err = s.guests(ctx, `AND token = ? AND token <> '' AND group_id IN (SELECT id FROM groups WHERE deleted_at IS NULL)`, token)
	if err == nil && len(g.Guests) == 0 {
		err = errNotFound
	}
	if err != nil {
		return g, err
	}
	g.ID, g.Token, g.Personal = g.Guests[0].GroupID, token, true
	return g, nil
}

func (s *store) Groups(ctx context.Context) ([]group, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, token, name FROM groups WHERE deleted_at IS NULL ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []group
	index := map[int64]int{}
	for rows.Next() {
		var g group
		if err := rows.Scan(&g.ID, &g.Token, &g.Name); err != nil {
			return nil, err
		}
		index[g.ID] = len(out)
		out = append(out, g)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	guests, err := s.guests(ctx, "")
	if err != nil {
		return nil, err
	}
	for _, p := range guests {
		if i, ok := index[p.GroupID]; ok {
			out[i].Guests = append(out[i].Guests, p)
		}
	}
	return out, nil
}

// SaveAnswers stores the RSVP of one group. Every update is scoped by group, so
// a guest id from another family is silently ignored.
func (s *store) SaveAnswers(ctx context.Context, groupID int64, answers []guest) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, a := range answers {
		if _, err := tx.ExecContext(ctx, `UPDATE guests SET answer = ?, diet = ? WHERE id = ? AND group_id = ? AND deleted_at IS NULL`, a.Answer, a.Diet, a.ID, groupID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *store) AddGroup(ctx context.Context, name string) (int64, error) {
	return s.insertLimited(ctx, `INSERT INTO groups (token, name) SELECT ?, ? WHERE (SELECT COUNT(*) FROM groups WHERE deleted_at IS NULL) < ?`, newToken(), name, maxGroups)
}

// RenameGroup keeps the token, so the family's link stays the same.
func (s *store) RenameGroup(ctx context.Context, id int64, name string) error {
	return s.one(ctx, `UPDATE groups SET name = ? WHERE id = ? AND deleted_at IS NULL`, name, id)
}

func (s *store) AddGuest(ctx context.Context, groupID int64, name string) (int64, error) {
	return s.insertLimited(ctx, `INSERT INTO guests (group_id, name, token) SELECT id, ?, ? FROM groups
		WHERE id = ? AND deleted_at IS NULL AND (SELECT COUNT(*) FROM guests WHERE group_id = groups.id AND deleted_at IS NULL) < ?`, name, newToken(), groupID, maxGuestsPerGroup)
}

func (s *store) insertLimited(ctx context.Context, query string, args ...any) (int64, error) {
	res, err := s.db.ExecContext(ctx, query, args...)
	if err != nil {
		return 0, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return 0, errLimit
	}
	return res.LastInsertId()
}

// SetAnswer is the couple's manual override; the diet note only makes sense for "yes".
func (s *store) SetAnswer(ctx context.Context, guestID int64, answer string) error {
	return s.one(ctx, `UPDATE guests SET answer = ?1, diet = CASE WHEN ?1 = 'yes' THEN diet ELSE '' END WHERE id = ?2 AND deleted_at IS NULL`, answer, guestID)
}

func (s *store) SetMessage(ctx context.Context, guestID int64, message string) error {
	return s.one(ctx, `UPDATE guests SET message = ? WHERE id = ? AND deleted_at IS NULL`, message, guestID)
}

func (s *store) DeleteGuest(ctx context.Context, id int64) error {
	return s.one(ctx, `UPDATE guests SET deleted_at = ? WHERE id = ? AND deleted_at IS NULL`, time.Now().Unix(), id)
}
func (s *store) RestoreGuest(ctx context.Context, id int64) error {
	return s.one(ctx, `UPDATE guests SET deleted_at = NULL WHERE id = ? AND deleted_at IS NOT NULL`, id)
}
func (s *store) DeleteGroup(ctx context.Context, id int64) error {
	return s.one(ctx, `UPDATE groups SET deleted_at = ? WHERE id = ? AND deleted_at IS NULL`, time.Now().Unix(), id)
}
func (s *store) RestoreGroup(ctx context.Context, id int64) error {
	return s.one(ctx, `UPDATE groups SET deleted_at = NULL WHERE id = ? AND deleted_at IS NOT NULL`, id)
}

// DeletedName returns the name of a removed group or guest, for the undo bar.
func (s *store) DeletedName(ctx context.Context, kind string, id int64) (name string, err error) {
	query := `SELECT name FROM guests WHERE id = ? AND deleted_at IS NOT NULL`
	if kind == "group" {
		query = `SELECT name FROM groups WHERE id = ? AND deleted_at IS NOT NULL`
	}
	err = s.db.QueryRowContext(ctx, query, id).Scan(&name)
	return
}

func (s *store) one(ctx context.Context, query string, args ...any) error {
	res, err := s.db.ExecContext(ctx, query, args...)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return errNotFound
	}
	return nil
}

func (s *store) Admin(ctx context.Context, email string) (id int64, hash string, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT id, password_hash FROM admins WHERE email = ?`, email).Scan(&id, &hash)
	if errors.Is(err, sql.ErrNoRows) {
		err = errNotFound
	}
	return
}

// SetPassword creates the admin or replaces its password, ending every open session.
func (s *store) SetPassword(ctx context.Context, email, hash string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `INSERT INTO admins (email, password_hash) VALUES (?, ?) ON CONFLICT (email) DO UPDATE SET password_hash = excluded.password_hash`, email, hash); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM sessions WHERE admin_id = (SELECT id FROM admins WHERE email = ?)`, email); err != nil {
		return err
	}
	return tx.Commit()
}

func tokenHash(token string) []byte { h := sha256.Sum256([]byte(token)); return h[:] }

func (s *store) NewSession(ctx context.Context, adminID int64) (string, error) {
	token := newToken()
	_, err := s.db.ExecContext(ctx, `INSERT INTO sessions (token_hash, admin_id, expires_at) VALUES (?, ?, ?)`, tokenHash(token), adminID, time.Now().Add(sessionLifetime).Unix())
	return token, err
}

func (s *store) SessionValid(ctx context.Context, token string) (bool, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sessions WHERE token_hash = ? AND expires_at > ?`, tokenHash(token), time.Now().Unix()).Scan(&n)
	return n > 0, err
}

func (s *store) EndSession(ctx context.Context, token string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE token_hash = ?`, tokenHash(token))
	return err
}

// Purge permanently removes expired sessions and anything deleted before the undo window.
func (s *store) Purge(ctx context.Context) error {
	limit := time.Now().Add(-undoWindow).Unix()
	for _, q := range []struct {
		sql string
		arg int64
	}{
		{`DELETE FROM sessions WHERE expires_at < ?`, time.Now().Unix()},
		{`DELETE FROM guests WHERE deleted_at < ?`, limit},
		{`DELETE FROM groups WHERE deleted_at < ?`, limit},
	} {
		if _, err := s.db.ExecContext(ctx, q.sql, q.arg); err != nil {
			return err
		}
	}
	return nil
}
