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
