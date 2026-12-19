package repo

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"golang.org/x/crypto/bcrypt"
)

type User struct {
	ID           string    `json:"id"`
	Email        string    `json:"email"`
	Name         string    `json:"name"`
	PasswordHash string    `json:"-"`
	Role         string    `json:"role"`
	GroupID      string    `json:"group_id"`
	Disabled     bool      `json:"disabled"`
	Pending      bool      `json:"pending"`
	GoogleLinked bool      `json:"google_linked"`
	HasPassword  bool      `json:"has_password"` // false for accounts created by Google sign-in until an admin sets one
	ExtraModels  []string  `json:"extra_models"` // granted on top of the group's; empty = none
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

type UserUpdate struct {
	Name         *string   `json:"name"`
	Role         *string   `json:"role"`
	GroupID      *string   `json:"group_id"`
	Disabled     *bool     `json:"disabled"`
	Pending      *bool     `json:"pending"`
	GoogleLinked *bool     `json:"google_linked"` // the console accepts only false (unlink); linking is the password-confirmed Google sign-in
	ExtraModels  *[]string `json:"extra_models"`
	Password     *string   `json:"password"` // absent or empty string = no change; non-empty is bcrypt(12)ed here, by the data layer
}

const userCols = `id, email, name, password_hash, role, group_id, disabled, pending, google_linked, extra_models, created_at, updated_at`

func scanUser(r scanner) (*User, error) {
	var u User
	err := r.Scan(&u.ID, &u.Email, &u.Name, &u.PasswordHash, &u.Role, &u.GroupID, &u.Disabled, &u.Pending, &u.GoogleLinked, &u.ExtraModels, &u.CreatedAt, &u.UpdatedAt)
	u.HasPassword = u.PasswordHash != ""
	return &u, notFound(err)
}

// PasswordCost is the bcrypt cost: 12 in production, bcrypt.MinCost under go test,
// where cost 12 takes ~2s per hash or compare with -race and dominated CI time.
var PasswordCost = func() int {
	if testing.Testing() {
		return bcrypt.MinCost
	}
	return 12
}()

func hashPassword(pw string) (string, error) {
	h, err := bcrypt.GenerateFromPassword([]byte(pw), PasswordCost)
	return string(h), err
}

// noPasswordHash is compared against for accounts with no password, so a failed login
// takes as long for them as for any other account (no timing tell for Google-only ones).
var noPasswordHash = sync.OnceValue(func() []byte {
	h, _ := bcrypt.GenerateFromPassword([]byte(RandomToken(32)), PasswordCost)
	return h
})

// CheckPassword is false for an account with no password (empty hash), whatever pw is.
func CheckPassword(u *User, pw string) bool {
	if u.PasswordHash == "" {
		bcrypt.CompareHashAndPassword(noPasswordHash(), []byte(pw))
		return false
	}
	return bcrypt.CompareHashAndPassword([]byte(u.PasswordHash), []byte(pw)) == nil
}

func (s *Store) CreateUser(ctx context.Context, email, name, password, role, groupID string) (*User, error) {
	return createUser(ctx, s.pool, email, name, password, role, groupID)
}

// rowQuerier is satisfied by both *pgxpool.Pool and pgx.Tx (AcceptInvite uses the latter).
type rowQuerier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

func createUser(ctx context.Context, q rowQuerier, email, name, password, role, groupID string) (*User, error) {
	h, err := hashPassword(password)
	if err != nil {
		return nil, err
	}
	u, err := scanUser(q.QueryRow(ctx, `
		INSERT INTO users (email, name, password_hash, role, group_id)
		VALUES ($1, $2, $3, $4, $5) RETURNING `+userCols,
		NormalizeEmail(email), name, h, role, groupID))
	return u, conflict(err)
}

// CreatePendingUser creates an account that must be approved before it can be used
// (Google sign-in). It has no password (empty hash, so CheckPassword is always false)
// until an admin sets one: HasPassword tells the console it is Google-only.
func (s *Store) CreatePendingUser(ctx context.Context, email, name string) (*User, error) {
	u, err := scanUser(s.pool.QueryRow(ctx, `
		INSERT INTO users (email, name, password_hash, role, group_id, pending, google_linked)
		SELECT $1::text, $2::text, $3::text, 'member'::user_role, g.id, true, true FROM groups g
		WHERE g.name = 'default'
		RETURNING `+userCols,
		NormalizeEmail(email), name, ""))
	return u, conflict(err)
}

// MarkGoogleLinked records that an account has confirmed its Google link (password
// verified once); subsequent Google sign-ins to it skip the password.
func (s *Store) MarkGoogleLinked(ctx context.Context, id string) error {
	_, err := s.pool.Exec(ctx, `UPDATE users SET google_linked = true, updated_at = now() WHERE id = $1`, id)
	return err
}

func (s *Store) CountUsers(ctx context.Context) (n int, err error) {
	err = s.pool.QueryRow(ctx, `SELECT count(*) FROM users`).Scan(&n)
	return n, err
}

// bootstrapLock is the pg_advisory_xact_lock key that serializes first-run setups.
const bootstrapLock int64 = 0x746f6c6c67617465 // "tollgate"

// BootstrapAdmin creates the first user, an admin in the default group, only while
// the users table is empty; otherwise it returns ErrAlreadySetUp. The advisory lock
// is needed because under READ COMMITTED two concurrent INSERT … WHERE NOT EXISTS
// can both see an empty table; with it, the second runs after the first commits.
func (s *Store) BootstrapAdmin(ctx context.Context, email, name, password string) (*User, error) {
	h, err := hashPassword(password)
	if err != nil {
		return nil, err
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, bootstrapLock); err != nil {
		return nil, err
	}
	u, err := scanUser(tx.QueryRow(ctx, `
		INSERT INTO users (email, name, password_hash, role, group_id)
		SELECT $1::text, $2::text, $3::text, 'admin'::user_role, g.id FROM groups g
		WHERE g.name = 'default' AND NOT EXISTS (SELECT 1 FROM users)
		RETURNING `+userCols,
		NormalizeEmail(email), name, h))
	if errors.Is(err, ErrNotFound) {
		return nil, ErrAlreadySetUp
	} else if err != nil {
		return nil, conflict(err)
	}
	return u, tx.Commit(ctx)
}

func (s *Store) GetUser(ctx context.Context, id string) (*User, error) {
	return scanUser(s.pool.QueryRow(ctx, `SELECT `+userCols+` FROM users WHERE id=$1`, id))
}

// NormalizeEmail is the one canonical form of an email address: stored emails,
// lookups and the sign-in throttle keys all use it, so a padded or re-cased
// variant can never reach the same account under a different counter.
func NormalizeEmail(email string) string { return strings.ToLower(strings.TrimSpace(email)) }

func (s *Store) GetUserByEmail(ctx context.Context, email string) (*User, error) {
	return scanUser(s.pool.QueryRow(ctx, `SELECT `+userCols+` FROM users WHERE email=$1`, NormalizeEmail(email)))
}

func (s *Store) ListUsers(ctx context.Context) ([]User, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+userCols+` FROM users ORDER BY created_at`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []User
	for rows.Next() {
		u, err := scanUser(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *u)
	}
	return out, rows.Err()
}

func (s *Store) UpdateUser(ctx context.Context, id string, in UserUpdate) (*User, error) {
	var pw *string
	if in.Password != nil && *in.Password != "" {
		h, err := hashPassword(*in.Password)
		if err != nil {
			return nil, err
		}
		pw = &h
	}
	return scanUser(s.pool.QueryRow(ctx, `
		UPDATE users SET
			name     = COALESCE($2, name),
			role     = COALESCE($3::user_role, role),
			group_id = COALESCE($4::uuid, group_id),
			disabled = COALESCE($5, disabled),
			pending = COALESCE($8, pending),
			google_linked = COALESCE($9, google_linked),
			extra_models = COALESCE($6::text[], extra_models),
			password_hash = COALESCE($7, password_hash),
			updated_at = now()
		WHERE id=$1 RETURNING `+userCols, id, in.Name, in.Role, in.GroupID, in.Disabled, in.ExtraModels, pw, in.Pending, in.GoogleLinked))
}

// DeletePendingUser removes a pending account: a Google sign-up nobody approved. Pending
// is one-way (approval clears it, nothing sets it), so such an account never had
// console or API access and has nothing that must stay attributable: no keys, no
// playground spend (billed without a key and buffered in process, so it can't be
// checked for in the database), no invites. Any other account returns ErrNotPending and
// should be disabled instead. The pending test is part of the DELETE, so an approval
// racing the delete wins or loses atomically. The foreign keys (API keys, spend, invites
// created) are a second guard: ErrUserHasHistory. Audit entries keep the actor's email
// (actor_id is set null); playground sessions go with the user.
func (s *Store) DeletePendingUser(ctx context.Context, id string) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `UPDATE invites SET used_by = NULL WHERE used_by = $1`, id); err != nil {
		return err
	}
	tag, err := tx.Exec(ctx, `DELETE FROM users WHERE id = $1 AND pending`, id)
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "23503" { // foreign_key_violation
		return ErrUserHasHistory
	}
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		var exists bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM users WHERE id = $1)`, id).Scan(&exists); err != nil {
			return err
		}
		if exists {
			return ErrNotPending
		}
		return ErrNotFound
	}
	return tx.Commit(ctx)
}
