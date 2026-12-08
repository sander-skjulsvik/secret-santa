// Package store keeps draws, participants and picks in SQLite.
package store

import (
	"context"
	crand "crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"math/rand/v2"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/sander-skjulsvik/secret-santa/internal/draw"

	_ "modernc.org/sqlite"
)

// Limits on what the organiser can type.
const (
	MaxTitle       = 100
	MaxDescription = 1000
	MaxName        = 60
)

// tokenBytes is the size of a link token: 128 random bits.
const tokenBytes = 16

var (
	// ErrNotFound means the draw, participant or link doesn't exist.
	ErrNotFound = errors.New("not found")
	// ErrDrawn means the draw has been made, so the group can't change.
	ErrDrawn = errors.New("the draw has been made, so the group can't change. Undo the draw first")
	// ErrNotDrawn means there are no picks yet.
	ErrNotDrawn = errors.New("the draw hasn't been made yet")
)

// InputError is a problem with what the organiser typed. Its text is meant
// to be shown to them.
type InputError string

func (e InputError) Error() string { return string(e) }

// Store is the database.
type Store struct {
	db  *sql.DB
	now func() time.Time
}

// Draw is one Secret Santa draw.
type Draw struct {
	ID          int64
	Title       string
	Description string
	CreatedAt   time.Time
	DrawnAt     time.Time // zero until the draw is made
}

// Drawn reports whether the picks have been made.
func (d Draw) Drawn() bool { return !d.DrawnAt.IsZero() }

// Participant is one person in a draw. It never holds their pick.
type Participant struct {
	ID        int64
	DrawID    int64
	Name      string
	PartnerID int64 // 0 for none
	HasLink   bool
	SeenAt    time.Time // zero until they've looked at their pick
}

// Seen reports whether they've looked at their pick.
func (p Participant) Seen() bool { return !p.SeenAt.IsZero() }

// NewLink is a freshly made link token. The token is only ever available
// here: the database keeps a hash of it.
type NewLink struct {
	ParticipantID int64
	Name          string
	Token         string
}

var migrations = []string{
	`CREATE TABLE draws (
		id          INTEGER PRIMARY KEY,
		title       TEXT NOT NULL,
		description TEXT NOT NULL DEFAULT '',
		created_at  INTEGER NOT NULL,
		drawn_at    INTEGER
	);
	CREATE TABLE participants (
		id         INTEGER PRIMARY KEY,
		draw_id    INTEGER NOT NULL REFERENCES draws(id) ON DELETE CASCADE,
		name       TEXT NOT NULL,
		partner_id INTEGER REFERENCES participants(id) ON DELETE SET NULL,
		token_hash BLOB UNIQUE,
		seen_at    INTEGER
	);
	CREATE UNIQUE INDEX participants_name ON participants (draw_id, name COLLATE NOCASE);
	CREATE TABLE picks (
		draw_id     INTEGER NOT NULL REFERENCES draws(id) ON DELETE CASCADE,
		giver_id    INTEGER PRIMARY KEY REFERENCES participants(id) ON DELETE CASCADE,
		receiver_id INTEGER NOT NULL UNIQUE REFERENCES participants(id) ON DELETE CASCADE
	);`,
}

// Open opens the database at path, creating it if needed, and brings its
// schema up to date.
func Open(path string) (*Store, error) {
	dsn := "file:" + path + "?_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}
	// One connection: SQLite has one writer anyway, and the pragmas above
	// then apply to every query.
	db.SetMaxOpenConns(1)
	s := &Store{db: db, now: time.Now}
	if err := s.migrate(); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

// Close closes the database.
func (s *Store) Close() error { return s.db.Close() }

// SetClock replaces the clock, for tests.
func (s *Store) SetClock(now func() time.Time) { s.now = now }

func (s *Store) migrate() error {
	var version int
	if err := s.db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil {
		return fmt.Errorf("read schema version: %w", err)
	}
	if version > len(migrations) {
		return fmt.Errorf("the database has schema %d, but this version only knows up to %d", version, len(migrations))
	}
	for i := version; i < len(migrations); i++ {
		tx, err := s.db.Begin()
		if err != nil {
			return err
		}
		if _, err := tx.Exec(migrations[i]); err != nil {
			tx.Rollback()
			return fmt.Errorf("migrate to schema %d: %w", i+1, err)
		}
		if _, err := tx.Exec(fmt.Sprintf(`PRAGMA user_version = %d`, i+1)); err != nil {
			tx.Rollback()
			return fmt.Errorf("migrate to schema %d: %w", i+1, err)
		}
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("migrate to schema %d: %w", i+1, err)
		}
	}
	return nil
}

// Ping checks the database answers.
func (s *Store) Ping(ctx context.Context) error { return s.db.PingContext(ctx) }

func cleanText(field, v string, max int, required bool) (string, error) {
	v = strings.TrimSpace(strings.ReplaceAll(v, "\r\n", "\n"))
	if !utf8.ValidString(v) {
		return "", InputError(field + " isn't valid text.")
	}
	if required && v == "" {
		return "", InputError(field + " can't be empty.")
	}
	if n := utf8.RuneCountInString(v); n > max {
		return "", InputError(fmt.Sprintf("%s can be at most %d characters (it's %d).", field, max, n))
	}
	return v, nil
}

func unixTime(v sql.NullInt64) time.Time {
	if !v.Valid {
		return time.Time{}
	}
	return time.Unix(v.Int64, 0)
}

// CreateDraw adds a draw and returns its ID.
func (s *Store) CreateDraw(title, description string) (int64, error) {
	title, err := cleanText("The title", title, MaxTitle, true)
	if err != nil {
		return 0, err
	}
	description, err = cleanText("The description", description, MaxDescription, false)
	if err != nil {
		return 0, err
	}
	res, err := s.db.Exec(`INSERT INTO draws (title, description, created_at) VALUES (?, ?, ?)`,
		title, description, s.now().Unix())
	if err != nil {
		return 0, fmt.Errorf("create draw: %w", err)
	}
	return res.LastInsertId()
}

// UpdateDraw changes a draw's title and description. They can change at any
// time, also after the draw.
func (s *Store) UpdateDraw(id int64, title, description string) error {
	title, err := cleanText("The title", title, MaxTitle, true)
	if err != nil {
		return err
	}
	description, err = cleanText("The description", description, MaxDescription, false)
	if err != nil {
		return err
	}
	res, err := s.db.Exec(`UPDATE draws SET title = ?, description = ? WHERE id = ?`, title, description, id)
	if err != nil {
		return fmt.Errorf("update draw: %w", err)
	}
	return mustAffect(res)
}

// DeleteDraw deletes a draw with its participants and picks.
func (s *Store) DeleteDraw(id int64) error {
	res, err := s.db.Exec(`DELETE FROM draws WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("delete draw: %w", err)
	}
	return mustAffect(res)
}

func mustAffect(res sql.Result) error {
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

type querier interface {
	QueryRow(query string, args ...any) *sql.Row
	Query(query string, args ...any) (*sql.Rows, error)
}

// Draw returns one draw.
func (s *Store) Draw(id int64) (Draw, error) { return getDraw(s.db, id) }

func getDraw(q querier, id int64) (Draw, error) {
	var d Draw
	var created int64
	var drawn sql.NullInt64
	err := q.QueryRow(`SELECT id, title, description, created_at, drawn_at FROM draws WHERE id = ?`, id).
		Scan(&d.ID, &d.Title, &d.Description, &created, &drawn)
	if errors.Is(err, sql.ErrNoRows) {
		return Draw{}, ErrNotFound
	}
	if err != nil {
		return Draw{}, fmt.Errorf("get draw: %w", err)
	}
	d.CreatedAt = time.Unix(created, 0)
	d.DrawnAt = unixTime(drawn)
	return d, nil
}

// Draws returns every draw, newest first.
func (s *Store) Draws() ([]Draw, error) {
	rows, err := s.db.Query(`SELECT id, title, description, created_at, drawn_at FROM draws ORDER BY created_at DESC, id DESC`)
	if err != nil {
		return nil, fmt.Errorf("list draws: %w", err)
	}
	defer rows.Close()
	var out []Draw
	for rows.Next() {
		var d Draw
		var created int64
		var drawn sql.NullInt64
		if err := rows.Scan(&d.ID, &d.Title, &d.Description, &created, &drawn); err != nil {
			return nil, err
		}
		d.CreatedAt = time.Unix(created, 0)
		d.DrawnAt = unixTime(drawn)
		out = append(out, d)
	}
	return out, rows.Err()
}

// Participants returns everyone in a draw, sorted by name.
func (s *Store) Participants(drawID int64) ([]Participant, error) {
	return participants(s.db, drawID)
}

func participants(q querier, drawID int64) ([]Participant, error) {
	rows, err := q.Query(`SELECT id, draw_id, name, partner_id, token_hash IS NOT NULL, seen_at
		FROM participants WHERE draw_id = ? ORDER BY name COLLATE NOCASE, id`, drawID)
	if err != nil {
		return nil, fmt.Errorf("list participants: %w", err)
	}
	defer rows.Close()
	var out []Participant
	for rows.Next() {
		var p Participant
		var partner, seen sql.NullInt64
		if err := rows.Scan(&p.ID, &p.DrawID, &p.Name, &partner, &p.HasLink, &seen); err != nil {
			return nil, err
		}
		p.PartnerID = partner.Int64
		p.SeenAt = unixTime(seen)
		out = append(out, p)
	}
	return out, rows.Err()
}

// inUndrawn runs fn in a transaction, after checking the draw exists and
// hasn't been made.
func (s *Store) inUndrawn(drawID int64, fn func(tx *sql.Tx) error) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	d, err := getDraw(tx, drawID)
	if err != nil {
		return err
	}
	if d.Drawn() {
		return ErrDrawn
	}
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

// AddParticipant adds someone to a draw that hasn't been made.
func (s *Store) AddParticipant(drawID int64, name string) (int64, error) {
	name, err := cleanText("The name", name, MaxName, true)
	if err != nil {
		return 0, err
	}
	if strings.ContainsAny(name, "\n\t") {
		return 0, InputError("The name must be on one line.")
	}
	var id int64
	err = s.inUndrawn(drawID, func(tx *sql.Tx) error {
		var exists bool
		if err := tx.QueryRow(`SELECT EXISTS (SELECT 1 FROM participants WHERE draw_id = ? AND name = ? COLLATE NOCASE)`,
			drawID, name).Scan(&exists); err != nil {
			return err
		}
		if exists {
			return InputError(fmt.Sprintf("%s is already in this draw.", name))
		}
		res, err := tx.Exec(`INSERT INTO participants (draw_id, name) VALUES (?, ?)`, drawID, name)
		if err != nil {
			return fmt.Errorf("add participant: %w", err)
		}
		id, err = res.LastInsertId()
		return err
	})
	return id, err
}

// RemoveParticipant takes someone out of a draw that hasn't been made. Their
// partner, if any, is left without one.
func (s *Store) RemoveParticipant(drawID, id int64) error {
	return s.inUndrawn(drawID, func(tx *sql.Tx) error {
		res, err := tx.Exec(`DELETE FROM participants WHERE id = ? AND draw_id = ?`, id, drawID)
		if err != nil {
			return fmt.Errorf("remove participant: %w", err)
		}
		return mustAffect(res)
	})
}

// SetPartner makes two people in a draw a couple, so they won't draw each
// other. Anyone either of them was a couple with before is left without a
// partner. partnerID 0 removes the person's partner.
func (s *Store) SetPartner(drawID, id, partnerID int64) error {
	if id == partnerID {
		return InputError("Someone can't be their own partner.")
	}
	return s.inUndrawn(drawID, func(tx *sql.Tx) error {
		ids := []int64{id}
		if partnerID != 0 {
			ids = append(ids, partnerID)
		}
		for _, pid := range ids {
			var n int
			if err := tx.QueryRow(`SELECT COUNT(*) FROM participants WHERE id = ? AND draw_id = ?`, pid, drawID).Scan(&n); err != nil {
				return err
			}
			if n == 0 {
				return ErrNotFound
			}
		}
		for _, pid := range ids {
			// Unpair both people and whoever they were paired with.
			if _, err := tx.Exec(`UPDATE participants SET partner_id = NULL WHERE partner_id = ? OR id = ?`, pid, pid); err != nil {
				return err
			}
		}
		if partnerID == 0 {
			return nil
		}
		_, err := tx.Exec(`UPDATE participants SET partner_id = CASE id WHEN ? THEN ? ELSE ? END WHERE id IN (?, ?)`,
			id, partnerID, id, id, partnerID)
		return err
	})
}

// RunDraw makes the picks for a draw, using r for randomness.
func (s *Store) RunDraw(drawID int64, r *rand.Rand) error {
	return s.inUndrawn(drawID, func(tx *sql.Tx) error {
		people, err := participants(tx, drawID)
		if err != nil {
			return err
		}
		ids := make([]int64, 0, len(people))
		partners := map[int64]int64{}
		for _, p := range people {
			ids = append(ids, p.ID)
			if p.PartnerID != 0 {
				partners[p.ID] = p.PartnerID
			}
		}
		picks, err := draw.Loop(ids, partners, r)
		if err != nil {
			return InputError("Couldn't make the draw: " + err.Error() + ".")
		}
		for giver, receiver := range picks {
			if _, err := tx.Exec(`INSERT INTO picks (draw_id, giver_id, receiver_id) VALUES (?, ?, ?)`,
				drawID, giver, receiver); err != nil {
				return fmt.Errorf("save pick: %w", err)
			}
		}
		_, err = tx.Exec(`UPDATE draws SET drawn_at = ? WHERE id = ?`, s.now().Unix(), drawID)
		return err
	})
}

// UndoDraw throws the picks away, so the group can change and the draw can
// be made again. Links keep working.
func (s *Store) UndoDraw(drawID int64) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	d, err := getDraw(tx, drawID)
	if err != nil {
		return err
	}
	if !d.Drawn() {
		return ErrNotDrawn
	}
	for _, q := range []string{
		`DELETE FROM picks WHERE draw_id = ?`,
		`UPDATE participants SET seen_at = NULL WHERE draw_id = ?`,
		`UPDATE draws SET drawn_at = NULL WHERE id = ?`,
	} {
		if _, err := tx.Exec(q, drawID); err != nil {
			return fmt.Errorf("undo draw: %w", err)
		}
	}
	return tx.Commit()
}

func newToken() (string, []byte) {
	b := make([]byte, tokenBytes)
	crand.Read(b) // never returns an error since Go 1.24
	token := base64.RawURLEncoding.EncodeToString(b)
	return token, hashToken(token)
}

func hashToken(token string) []byte {
	h := sha256.Sum256([]byte(token))
	return h[:]
}

// TokenLooksValid reports whether s has the shape of a link token, so
// anything else can be turned away without a database lookup.
func TokenLooksValid(s string) bool {
	if len(s) != base64.RawURLEncoding.EncodedLen(tokenBytes) {
		return false
	}
	_, err := base64.RawURLEncoding.DecodeString(s)
	return err == nil
}

// ReplaceLink makes a new link for one person. Their old link, if any,
// stops working.
func (s *Store) ReplaceLink(drawID, id int64) (NewLink, error) {
	token, hash := newToken()
	var name string
	err := s.db.QueryRow(`UPDATE participants SET token_hash = ? WHERE id = ? AND draw_id = ? RETURNING name`,
		hash, id, drawID).Scan(&name)
	if errors.Is(err, sql.ErrNoRows) {
		return NewLink{}, ErrNotFound
	}
	if err != nil {
		return NewLink{}, fmt.Errorf("replace link: %w", err)
	}
	return NewLink{ParticipantID: id, Name: name, Token: token}, nil
}

// MakeMissingLinks makes links for everyone in the draw who has none.
func (s *Store) MakeMissingLinks(drawID int64) ([]NewLink, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if _, err := getDraw(tx, drawID); err != nil {
		return nil, err
	}
	people, err := participants(tx, drawID)
	if err != nil {
		return nil, err
	}
	var out []NewLink
	for _, p := range people {
		if p.HasLink {
			continue
		}
		token, hash := newToken()
		if _, err := tx.Exec(`UPDATE participants SET token_hash = ? WHERE id = ?`, hash, p.ID); err != nil {
			return nil, fmt.Errorf("make link: %w", err)
		}
		out = append(out, NewLink{ParticipantID: p.ID, Name: p.Name, Token: token})
	}
	return out, tx.Commit()
}

// ByToken finds the person a link belongs to, with their draw.
func (s *Store) ByToken(token string) (Participant, Draw, error) {
	if !TokenLooksValid(token) {
		return Participant{}, Draw{}, ErrNotFound
	}
	var p Participant
	var partner, seen sql.NullInt64
	err := s.db.QueryRow(`SELECT id, draw_id, name, partner_id, seen_at FROM participants WHERE token_hash = ?`,
		hashToken(token)).Scan(&p.ID, &p.DrawID, &p.Name, &partner, &seen)
	if errors.Is(err, sql.ErrNoRows) {
		return Participant{}, Draw{}, ErrNotFound
	}
	if err != nil {
		return Participant{}, Draw{}, fmt.Errorf("find link: %w", err)
	}
	p.HasLink = true
	p.PartnerID = partner.Int64
	p.SeenAt = unixTime(seen)
	d, err := s.Draw(p.DrawID)
	if err != nil {
		return Participant{}, Draw{}, err
	}
	return p, d, nil
}

// Reveal returns the name of the person someone gives a gift to, and notes
// that they've seen it. This is the only way to read a pick.
func (s *Store) Reveal(participantID int64) (string, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	var receiver string
	err = tx.QueryRow(`SELECT r.name FROM picks
		JOIN participants r ON r.id = picks.receiver_id
		WHERE picks.giver_id = ?`, participantID).Scan(&receiver)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotDrawn
	}
	if err != nil {
		return "", fmt.Errorf("reveal: %w", err)
	}
	if _, err := tx.Exec(`UPDATE participants SET seen_at = ? WHERE id = ? AND seen_at IS NULL`,
		s.now().Unix(), participantID); err != nil {
		return "", fmt.Errorf("reveal: %w", err)
	}
	return receiver, tx.Commit()
}
