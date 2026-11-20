package store

import (
	"context"
	"errors"
	"fmt"
	"net/mail"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// User is a person with an account on the platform.
type User struct {
	ID        uuid.UUID
	Email     string
	CreatedAt time.Time
}

// SetPassword stores the encoded hash of a user's password. Only the system and
// the user itself may set it.
func (s *Store) SetPassword(ctx context.Context, actor Actor, userID uuid.UUID, hash string) error {
	if err := actor.validate(); err != nil {
		return err
	}
	if userID == uuid.Nil || strings.TrimSpace(hash) == "" {
		return fmt.Errorf("%w: a password needs a user and a hash", ErrInvalidInput)
	}
	if !actor.System && actor.UserID != userID {
		return fmt.Errorf("%w: a user sets its own password", ErrNotAllowed)
	}
	return s.inTx(ctx, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx,
			"update users set password_hash = $2, password_updated_at = now() where id = $1",
			userID, hash)
		if err != nil {
			return describe(err)
		}
		if tag.RowsAffected() == 0 {
			return fmt.Errorf("%w: user %s", ErrNotFound, userID)
		}
		return writeAudit(ctx, tx, auditEvent{
			actor:   actor,
			action:  "user.password_set",
			details: map[string]any{"user_id": userID.String()},
		})
	})
}

// PasswordHash reads the stored hash of a user's password. ErrNotFound means
// the user does not exist; an empty hash means it has no password yet.
func (s *Store) PasswordHash(ctx context.Context, email string) (User, string, error) {
	var (
		user User
		hash *string
	)
	err := s.pool.QueryRow(ctx,
		"select id, email, created_at, password_hash from users where lower(email) = lower($1)",
		strings.TrimSpace(email)).Scan(&user.ID, &user.Email, &user.CreatedAt, &hash)
	if errors.Is(err, pgx.ErrNoRows) {
		return User{}, "", fmt.Errorf("%w: user %q", ErrNotFound, email)
	}
	if err != nil {
		return User{}, "", fmt.Errorf("read the password hash: %w", err)
	}
	if hash == nil {
		return user, "", nil
	}
	return user, *hash, nil
}

// RecordFailedSignIn writes one audit event for a sign-in that was refused.
// The email is recorded, the password never is.
func (s *Store) RecordFailedSignIn(ctx context.Context, email, reason string) error {
	return s.inTx(ctx, func(tx pgx.Tx) error {
		return writeAudit(ctx, tx, auditEvent{
			action:  "sign_in.failed",
			details: map[string]any{"email": strings.TrimSpace(email), "reason": reason},
		})
	})
}

// RecordSignIn writes one audit event for a sign-in that succeeded. The token
// it issued is in the event's own actor_token_id.
func (s *Store) RecordSignIn(ctx context.Context, actor Actor) error {
	if err := actor.validate(); err != nil {
		return err
	}
	return s.inTx(ctx, func(tx pgx.Tx) error {
		return writeAudit(ctx, tx, auditEvent{
			actor:   actor,
			action:  "sign_in.succeeded",
			details: map[string]any{"user_id": actor.UserID.String()},
		})
	})
}

// CreateUser records a user. The email is unique regardless of case and is
// stored as given.
func (s *Store) CreateUser(ctx context.Context, actor Actor, email string) (User, error) {
	if err := actor.validate(); err != nil {
		return User{}, err
	}
	email = strings.TrimSpace(email)
	if !validEmail(email) {
		return User{}, fmt.Errorf("%w: email %q", ErrInvalidInput, email)
	}

	var user User
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx,
			"insert into users (email) values ($1) returning id, email, created_at",
			email).Scan(&user.ID, &user.Email, &user.CreatedAt); err != nil {
			return describe(err)
		}
		return writeAudit(ctx, tx, auditEvent{
			actor:   actor,
			action:  "user.created",
			details: map[string]any{"email": user.Email},
		})
	})
	if err != nil {
		return User{}, err
	}
	return user, nil
}

// UserByEmail finds a user by email, ignoring case.
func (s *Store) UserByEmail(ctx context.Context, email string) (User, error) {
	var user User
	err := s.pool.QueryRow(ctx,
		"select id, email, created_at from users where lower(email) = lower($1)",
		strings.TrimSpace(email)).Scan(&user.ID, &user.Email, &user.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return User{}, fmt.Errorf("%w: user %q", ErrNotFound, email)
	}
	if err != nil {
		return User{}, fmt.Errorf("find user by email: %w", err)
	}
	return user, nil
}

func validEmail(email string) bool {
	if len(email) < 3 || len(email) > 320 {
		return false
	}
	address, err := mail.ParseAddress(email)
	return err == nil && address.Address == email
}
