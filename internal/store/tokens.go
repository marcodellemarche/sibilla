package store

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// AccessToken is a token a user presents instead of a password. The token
// itself is only ever shown once, at issue time.
type AccessToken struct {
	ID         uuid.UUID
	UserID     uuid.UUID
	Name       string
	CreatedAt  time.Time
	LastUsedAt *time.Time
	ExpiresAt  *time.Time
	RevokedAt  *time.Time
}

// TokenPrefix starts every token we issue. The CLI accepts this shape and
// rejects anything else before it sends a request.
const TokenPrefix = "sbp_"

const tokenRandomBytes = 20 // 40 hex characters after the prefix

// IssueTokenParams is what IssueToken needs.
type IssueTokenParams struct {
	UserID    uuid.UUID
	Name      string
	ExpiresAt *time.Time
}

// IssueToken creates a token and returns its plaintext. Only the SHA-256 of the
// token is stored.
func (s *Store) IssueToken(ctx context.Context, actor Actor, params IssueTokenParams) (AccessToken, string, error) {
	if err := actor.validate(); err != nil {
		return AccessToken{}, "", err
	}
	params.Name = strings.TrimSpace(params.Name)
	if params.Name == "" || len(params.Name) > 200 {
		return AccessToken{}, "", fmt.Errorf("%w: token name %q", ErrInvalidInput, params.Name)
	}
	if params.UserID == uuid.Nil {
		return AccessToken{}, "", fmt.Errorf("%w: a token needs a user", ErrInvalidInput)
	}
	if !actor.System && actor.UserID != params.UserID {
		return AccessToken{}, "", fmt.Errorf("%w: a user issues tokens for itself", ErrNotAllowed)
	}

	plaintext, err := newToken()
	if err != nil {
		return AccessToken{}, "", err
	}
	hash := hashToken(plaintext)

	var token AccessToken
	err = s.inTx(ctx, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx,
			`insert into access_tokens (user_id, name, token_hash, expires_at)
			 values ($1, $2, $3, $4)
			 returning id, user_id, name, created_at, last_used_at, expires_at, revoked_at`,
			params.UserID, params.Name, hash, params.ExpiresAt).
			Scan(&token.ID, &token.UserID, &token.Name, &token.CreatedAt,
				&token.LastUsedAt, &token.ExpiresAt, &token.RevokedAt); err != nil {
			return describe(err)
		}
		return writeAudit(ctx, tx, auditEvent{
			actor:   actor,
			action:  "token.issued",
			details: map[string]any{"token_id": token.ID.String(), "user_id": token.UserID.String(), "name": token.Name},
		})
	})
	if err != nil {
		return AccessToken{}, "", err
	}
	return token, plaintext, nil
}

// Authenticate resolves a token to its user and records the use. Using a token
// is not audited: last_used_at says it, and one event per request would bury
// the log. A revoked or expired token is refused, an unknown one is ErrNotFound.
func (s *Store) Authenticate(ctx context.Context, plaintext string) (User, AccessToken, error) {
	plaintext = strings.TrimSpace(plaintext)
	if !strings.HasPrefix(plaintext, TokenPrefix) {
		return User{}, AccessToken{}, fmt.Errorf("%w: token", ErrNotFound)
	}
	hash := hashToken(plaintext)

	var (
		user  User
		token AccessToken
	)
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx,
			`select t.id, t.user_id, t.name, t.created_at, t.last_used_at, t.expires_at, t.revoked_at,
			        u.id, u.email, u.created_at
			 from access_tokens t join users u on u.id = t.user_id
			 where t.token_hash = $1`, hash).
			Scan(&token.ID, &token.UserID, &token.Name, &token.CreatedAt, &token.LastUsedAt,
				&token.ExpiresAt, &token.RevokedAt, &user.ID, &user.Email, &user.CreatedAt)
		if errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("%w: token", ErrNotFound)
		}
		if err != nil {
			return fmt.Errorf("authenticate token: %w", err)
		}
		if token.RevokedAt != nil {
			return fmt.Errorf("%w: token %s", ErrTokenRevoked, token.ID)
		}
		if token.ExpiresAt != nil && !token.ExpiresAt.After(time.Now()) {
			return fmt.Errorf("%w: token %s", ErrTokenExpired, token.ID)
		}

		usedAt := time.Now()
		if err := tx.QueryRow(ctx,
			"update access_tokens set last_used_at = $2 where id = $1 returning last_used_at",
			token.ID, usedAt).Scan(&token.LastUsedAt); err != nil {
			return fmt.Errorf("record token use: %w", err)
		}
		return nil
	})
	if err != nil {
		return User{}, AccessToken{}, err
	}
	return user, token, nil
}

// TokensForUser lists a user's tokens, newest first, revoked and expired ones
// included: the console shows them so they can be cleaned up.
func (s *Store) TokensForUser(ctx context.Context, userID uuid.UUID) ([]AccessToken, error) {
	rows, err := s.pool.Query(ctx,
		`select id, user_id, name, created_at, last_used_at, expires_at, revoked_at
		 from access_tokens where user_id = $1
		 order by created_at desc, id desc`, userID)
	if err != nil {
		return nil, fmt.Errorf("list tokens: %w", err)
	}
	defer rows.Close()

	tokens := make([]AccessToken, 0)
	for rows.Next() {
		var t AccessToken
		if err := rows.Scan(&t.ID, &t.UserID, &t.Name, &t.CreatedAt,
			&t.LastUsedAt, &t.ExpiresAt, &t.RevokedAt); err != nil {
			return nil, fmt.Errorf("list tokens: %w", err)
		}
		tokens = append(tokens, t)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list tokens: %w", err)
	}
	return tokens, nil
}

// RevokeToken refuses a token from now on, for its own user or the system.
// Revoking twice is not an error.
func (s *Store) RevokeToken(ctx context.Context, actor Actor, tokenID uuid.UUID) error {
	if err := actor.validate(); err != nil {
		return err
	}
	return s.inTx(ctx, func(tx pgx.Tx) error {
		var token AccessToken
		if err := tx.QueryRow(ctx,
			`update access_tokens set revoked_at = coalesce(revoked_at, now())
			 where id = $1 and ($2 or user_id = $3)
			 returning id, user_id, name, created_at, last_used_at, expires_at, revoked_at`,
			tokenID, actor.System, actor.UserID).
			Scan(&token.ID, &token.UserID, &token.Name, &token.CreatedAt,
				&token.LastUsedAt, &token.ExpiresAt, &token.RevokedAt); err != nil {
			if !errors.Is(err, pgx.ErrNoRows) {
				return fmt.Errorf("revoke token: %w", err)
			}
			// No row: either there is no such token or it is someone else's.
			var owner uuid.UUID
			err := tx.QueryRow(ctx, "select user_id from access_tokens where id = $1", tokenID).Scan(&owner)
			if errors.Is(err, pgx.ErrNoRows) {
				return fmt.Errorf("%w: token %s", ErrNotFound, tokenID)
			}
			if err != nil {
				return fmt.Errorf("revoke token: %w", err)
			}
			return fmt.Errorf("%w: token %s belongs to user %s", ErrNotAllowed, tokenID, owner)
		}
		return writeAudit(ctx, tx, auditEvent{
			actor:   actor,
			action:  "token.revoked",
			details: map[string]any{"token_id": token.ID.String(), "user_id": token.UserID.String()},
		})
	})
}

// newToken draws a token of the shape the CLI expects: sbp_ and 40 hex digits.
func newToken() (string, error) {
	buf := make([]byte, tokenRandomBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("generate a token: %w", err)
	}
	return TokenPrefix + hex.EncodeToString(buf), nil
}

func hashToken(plaintext string) []byte {
	sum := sha256.Sum256([]byte(plaintext))
	return sum[:]
}
