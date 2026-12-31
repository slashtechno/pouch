// Package store is pouch's database. All of its SQL lives in this file.
package store

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"io/fs"
	"time"

	"github.com/pressly/goose/v3"
	_ "modernc.org/sqlite" // the SQLite driver, written in Go
)

//go:embed migrations/*.sql
var migrationFiles embed.FS

type Store struct {
	db *sql.DB
}

// Rows as the server uses them. The shapes sent over the API are in
// internal/api.

type User struct {
	ID   int64
	Name string
	Role string
	// PasswordHash is empty until the user has chosen a password.
	PasswordHash string
	Created      time.Time
}

type Box struct {
	ID          int64
	Name        string
	OwnerID     int64
	Owner       string
	WantRunning bool
	HostKey     string
}

type App struct {
	Hostname   string
	BoxID      int64
	Box        string
	OwnerID    int64
	Port       int
	Visibility string
}

type Token struct {
	ID      int64
	Label   string
	Created time.Time
}

// CLILogin is a computer waiting for "pouch login" to be approved.
type CLILogin struct {
	Code     string
	Label    string // the computer's name
	UserID   int64  // 0 until someone approves it
	Approved bool
}

// Open opens the database file, creating it and applying any new
// migrations first.
func Open(path string) (*Store, error) {
	dsn := "file:" + path + "?_pragma=foreign_keys(1)&_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	migrations, err := fs.Sub(migrationFiles, "migrations")
	if err != nil {
		return nil, err
	}
	provider, err := goose.NewProvider(goose.DialectSQLite3, db, migrations)
	if err != nil {
		return nil, err
	}
	if _, err := provider.Up(context.Background()); err != nil {
		return nil, err
	}
	return &Store{db: db}, nil
}

func (s *Store) Close() error { return s.db.Close() }

func now() int64 { return time.Now().Unix() }

// scanner is the part of *sql.Row and *sql.Rows that reads one row, so one
// function can read a box (or user, or app) from either.
type scanner interface {
	Scan(dest ...any) error
}

// ---- users ----

const selectUser = `SELECT u.id, u.name, u.role, u.password_hash, u.created_at FROM users u`

func scanUser(row scanner) (User, error) {
	var u User
	var created int64
	err := row.Scan(&u.ID, &u.Name, &u.Role, &u.PasswordHash, &created)
	u.Created = time.Unix(created, 0)
	return u, err
}

func (s *Store) SetUserRole(id int64, role string) error {
	_, err := s.db.Exec(`UPDATE users SET role = ? WHERE id = ?`, role, id)
	return err
}

func (s *Store) CreateUser(name, role string) (User, error) {
	_, err := s.db.Exec(`INSERT INTO users (name, role, created_at) VALUES (?, ?, ?)`, name, role, now())
	if err != nil {
		return User{}, err
	}
	return s.UserByName(name)
}

func (s *Store) UserByName(name string) (User, error) {
	u, err := scanUser(s.db.QueryRow(selectUser+` WHERE u.name = ?`, name))
	return u, err
}

func (s *Store) ListUsers() ([]User, error) {
	rows, err := s.db.Query(selectUser + ` ORDER BY u.name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var users []User
	for rows.Next() {
		u, err := scanUser(rows)
		if err != nil {
			return nil, err
		}
		users = append(users, u)
	}
	return users, rows.Err()
}

// SetPassword stores a new password hash and signs the user's browsers
// out, so a changed password locks out whoever knew the old one. Signed-in
// computers (tokens) are left alone; the web page signs those out.
func (s *Store) SetPassword(userID int64, hash string) error {
	_, err := s.db.Exec(`UPDATE users SET password_hash = ? WHERE id = ?`, hash, userID)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`DELETE FROM credentials WHERE user_id = ? AND kind IN ('session', 'app')`, userID)
	return err
}

// ResetUser forgets a user's password and everything that proves who they
// are: browser sessions, signed-in computers (and with them their SSH
// keys), invite links and logins waiting to be approved.
func (s *Store) ResetUser(userID int64) error {
	// A transaction: all three changes happen, or none does.
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback() // does nothing once Commit has succeeded
	if _, err := tx.Exec(`UPDATE users SET password_hash = '' WHERE id = ?`, userID); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM credentials WHERE user_id = ?`, userID); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM cli_logins WHERE user_id = ?`, userID); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) DeleteUser(id int64) error {
	_, err := s.db.Exec(`DELETE FROM users WHERE id = ?`, id)
	return err
}

// ---- credentials ----

// AddCredential stores the hash of a secret. A zero expires means never.
func (s *Store) AddCredential(userID int64, kind, hash, label, hostname string, expires time.Time) error {
	var expiresAt int64
	if !expires.IsZero() {
		expiresAt = expires.Unix()
	}
	_, err := s.db.Exec(
		`INSERT INTO credentials (user_id, kind, hash, label, hostname, expires_at, created_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		userID, kind, hash, label, hostname, expiresAt, now())
	return err
}

// UserForCredential finds who an unexpired credential belongs to. The
// hostname must match too; it is empty for every kind except app cookies
// and hand-off codes.
func (s *Store) UserForCredential(kind, hash, hostname string) (User, error) {
	u, err := scanUser(s.db.QueryRow(selectUser+`
		JOIN credentials c ON c.user_id = u.id
		WHERE c.kind = ? AND c.hash = ? AND c.hostname = ?
		  AND (c.expires_at = 0 OR c.expires_at > ?)`,
		kind, hash, hostname, now()))
	return u, err
}

// DeleteCredentialsOf removes all of one user's credentials of one kind.
func (s *Store) DeleteCredentialsOf(userID int64, kind string) error {
	_, err := s.db.Exec(`DELETE FROM credentials WHERE user_id = ? AND kind = ?`, userID, kind)
	return err
}

// DeleteCredential reports whether there was one to delete. One-time
// codes rely on that: of two requests using the same code at the same
// moment, only one deletes it.
func (s *Store) DeleteCredential(kind, hash string) (deleted bool, err error) {
	result, err := s.db.Exec(`DELETE FROM credentials WHERE kind = ? AND hash = ?`, kind, hash)
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	return n > 0, err
}

// DeleteExpired removes credentials and waiting logins whose time is up.
func (s *Store) DeleteExpired() error {
	_, err := s.db.Exec(`DELETE FROM credentials WHERE expires_at != 0 AND expires_at <= ?`, now())
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`DELETE FROM cli_logins WHERE expires_at <= ?`, now())
	return err
}

// HasSignedIn reports whether anyone holds a token or a browser session.
func (s *Store) HasSignedIn() (bool, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM credentials WHERE kind IN ('token', 'session')`).Scan(&n)
	return n > 0, err
}

func (s *Store) ListTokens(userID int64) ([]Token, error) {
	rows, err := s.db.Query(
		`SELECT id, label, created_at FROM credentials WHERE user_id = ? AND kind = 'token' ORDER BY created_at`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var tokens []Token
	for rows.Next() {
		var t Token
		var created int64
		if err := rows.Scan(&t.ID, &t.Label, &created); err != nil {
			return nil, err
		}
		t.Created = time.Unix(created, 0)
		tokens = append(tokens, t)
	}
	return tokens, rows.Err()
}

// DeleteToken removes one of a user's own tokens. Asking for someone
// else's removes nothing.
func (s *Store) DeleteToken(userID, id int64) error {
	_, err := s.db.Exec(`DELETE FROM credentials WHERE id = ? AND user_id = ? AND kind = 'token'`, id, userID)
	return err
}

// ---- signing in a computer ("pouch login") ----

// CountCLILogins is how many logins are waiting to be approved.
func (s *Store) CountCLILogins() (int, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM cli_logins WHERE expires_at > ?`, now()).Scan(&n)
	return n, err
}

func (s *Store) AddCLILogin(secretHash, code, label string, expires time.Time) error {
	_, err := s.db.Exec(`INSERT INTO cli_logins (secret_hash, code, label, expires_at) VALUES (?, ?, ?, ?)`,
		secretHash, code, label, expires.Unix())
	return err
}

const selectCLILogin = `SELECT code, label, COALESCE(user_id, 0) FROM cli_logins`

func scanCLILogin(row scanner) (CLILogin, error) {
	var l CLILogin
	err := row.Scan(&l.Code, &l.Label, &l.UserID)
	l.Approved = l.UserID != 0
	return l, err
}

// CLILoginByCode finds a waiting login by the code its person was shown.
func (s *Store) CLILoginByCode(code string) (CLILogin, error) {
	return scanCLILogin(s.db.QueryRow(selectCLILogin+` WHERE code = ? AND expires_at > ?`, code, now()))
}

// CLILoginBySecret finds a waiting login by the secret only the waiting
// command knows.
func (s *Store) CLILoginBySecret(secretHash string) (CLILogin, error) {
	return scanCLILogin(s.db.QueryRow(selectCLILogin+` WHERE secret_hash = ? AND expires_at > ?`, secretHash, now()))
}

// ApproveCLILogin records who the waiting computer may sign in as. A
// login can be approved once, and only while it has not expired.
func (s *Store) ApproveCLILogin(code string, userID int64) error {
	_, err := s.db.Exec(`UPDATE cli_logins SET user_id = ? WHERE code = ? AND user_id IS NULL AND expires_at > ?`, userID, code, now())
	return err
}

func (s *Store) DeleteCLILogin(code string) error {
	_, err := s.db.Exec(`DELETE FROM cli_logins WHERE code = ?`, code)
	return err
}

// ---- SSH keys ----

// AddSSHKey records a computer's public key. tokenID is the sign-in the
// key belongs to, or 0 for boxes on your own computer. It reports whether
// the key is new.
func (s *Store) AddSSHKey(userID, tokenID int64, publicKey string) (added bool, err error) {
	var count int
	err = s.db.QueryRow(`SELECT COUNT(*) FROM ssh_keys WHERE user_id = ? AND public_key = ?`, userID, publicKey).Scan(&count)
	if err != nil {
		return false, err
	}
	// sql.NullInt64 stores "no token" as an empty column instead of 0.
	token := sql.NullInt64{Int64: tokenID, Valid: tokenID != 0}
	_, err = s.db.Exec(`
		INSERT INTO ssh_keys (user_id, token_id, public_key) VALUES (?, ?, ?)
		ON CONFLICT (user_id, public_key) DO UPDATE SET token_id = excluded.token_id`,
		userID, token, publicKey)
	return count == 0, err
}

// TokenID finds a sign-in by the hash of its token.
func (s *Store) TokenID(hash string) (int64, error) {
	var id int64
	err := s.db.QueryRow(`SELECT id FROM credentials WHERE kind = 'token' AND hash = ?`, hash).Scan(&id)
	return id, err
}

// SSHKeysForBoxesOf lists the keys that may log in to a user's boxes:
// that user's own, and every admin's.
func (s *Store) SSHKeysForBoxesOf(ownerID int64) ([]string, error) {
	rows, err := s.db.Query(`
		SELECT DISTINCT k.public_key FROM ssh_keys k
		JOIN users u ON u.id = k.user_id
		WHERE k.user_id = ? OR u.role = 'admin'
		ORDER BY k.public_key`, ownerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var keys []string
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			return nil, err
		}
		keys = append(keys, key)
	}
	return keys, rows.Err()
}

// ---- boxes ----

const selectBox = `
	SELECT b.id, b.name, b.user_id, u.name, b.want_running, b.host_key
	FROM boxes b JOIN users u ON u.id = b.user_id`

func scanBox(row scanner) (Box, error) {
	var b Box
	err := row.Scan(&b.ID, &b.Name, &b.OwnerID, &b.Owner, &b.WantRunning, &b.HostKey)
	return b, err
}

// CreateBox records a new box. madeWith is the server's POUCH_VM.
func (s *Store) CreateBox(name string, userID int64, madeWith string) (Box, error) {
	_, err := s.db.Exec(`INSERT INTO boxes (name, user_id, made_with, created_at) VALUES (?, ?, ?, ?)`, name, userID, madeWith, now())
	if err != nil {
		return Box{}, err
	}
	return s.BoxByName(name)
}

// OtherMadeWith returns what else than madeWith boxes here were made with, or
// "" when there are no such boxes.
func (s *Store) OtherMadeWith(madeWith string) (string, error) {
	var other string
	err := s.db.QueryRow(`SELECT made_with FROM boxes WHERE made_with <> ? LIMIT 1`, madeWith).Scan(&other)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return other, err
}

// MadeWith is OtherMadeWith("") for a database that may be in use by a command
// that is just creating it. Open would get in the way of that.
func MadeWith(path string) (string, error) {
	db, err := sql.Open("sqlite", "file:"+path+"?mode=ro")
	if err != nil {
		return "", err
	}
	defer db.Close()
	return (&Store{db: db}).OtherMadeWith("")
}

func (s *Store) BoxByName(name string) (Box, error) {
	b, err := scanBox(s.db.QueryRow(selectBox+` WHERE b.name = ?`, name))
	return b, err
}

// ListBoxes returns one user's boxes, or everyone's when userID is 0.
func (s *Store) ListBoxes(userID int64) ([]Box, error) {
	rows, err := s.db.Query(selectBox+` WHERE (? = 0 OR b.user_id = ?) ORDER BY b.name`, userID, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var boxes []Box
	for rows.Next() {
		b, err := scanBox(rows)
		if err != nil {
			return nil, err
		}
		boxes = append(boxes, b)
	}
	return boxes, rows.Err()
}

func (s *Store) SetBoxHostKey(id int64, hostKey string) error {
	_, err := s.db.Exec(`UPDATE boxes SET host_key = ? WHERE id = ?`, hostKey, id)
	return err
}

func (s *Store) SetBoxWantRunning(id int64, want bool) error {
	_, err := s.db.Exec(`UPDATE boxes SET want_running = ? WHERE id = ?`, want, id)
	return err
}

// DeleteBox also deletes the box's apps (ON DELETE CASCADE).
func (s *Store) DeleteBox(id int64) error {
	_, err := s.db.Exec(`DELETE FROM boxes WHERE id = ?`, id)
	return err
}

// ---- apps ----

const selectApp = `
	SELECT a.hostname, a.box_id, b.name, b.user_id, a.port, a.visibility
	FROM apps a JOIN boxes b ON b.id = a.box_id`

func scanApp(row scanner) (App, error) {
	var a App
	err := row.Scan(&a.Hostname, &a.BoxID, &a.Box, &a.OwnerID, &a.Port, &a.Visibility)
	return a, err
}

// PutApp creates the app, or points an existing hostname somewhere new.
func (s *Store) PutApp(hostname string, boxID int64, port int, visibility string) error {
	_, err := s.db.Exec(`
		INSERT INTO apps (hostname, box_id, port, visibility, created_at) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (hostname) DO UPDATE SET box_id = excluded.box_id, port = excluded.port, visibility = excluded.visibility`,
		hostname, boxID, port, visibility, now())
	return err
}

func (s *Store) AppByHostname(hostname string) (App, error) {
	a, err := scanApp(s.db.QueryRow(selectApp+` WHERE a.hostname = ?`, hostname))
	return a, err
}

// ListApps returns the apps on one user's boxes, or all apps when userID
// is 0.
func (s *Store) ListApps(userID int64) ([]App, error) {
	rows, err := s.db.Query(selectApp+` WHERE (? = 0 OR b.user_id = ?) ORDER BY a.hostname`, userID, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var apps []App
	for rows.Next() {
		a, err := scanApp(rows)
		if err != nil {
			return nil, err
		}
		apps = append(apps, a)
	}
	return apps, rows.Err()
}

func (s *Store) DeleteApp(hostname string) error {
	_, err := s.db.Exec(`DELETE FROM apps WHERE hostname = ?`, hostname)
	return err
}
