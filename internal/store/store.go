// Package store holds the platform's state in Postgres. Each change and its
// audit event are one transaction.
package store

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Errors a caller tells apart with errors.Is.
var (
	// ErrNotFound is a user, organization, project or token that does not exist.
	ErrNotFound = errors.New("store: not found")
	// ErrAlreadyExists is a value the schema keeps unique, such as an email or
	// an organization slug, that is taken already.
	ErrAlreadyExists = errors.New("store: already exists")
	// ErrQuotaExceeded is an organization at its max_projects.
	ErrQuotaExceeded = errors.New("store: project quota exceeded")
	// ErrNotMember is a user acting on an organization it does not belong to.
	ErrNotMember = errors.New("store: user is not a member of the organization")
	// ErrNotAllowed is a user acting on something that is not its own.
	ErrNotAllowed = errors.New("store: the actor may not do this")
	// ErrInvalidTransition is a project status change outside the lifecycle.
	ErrInvalidTransition = errors.New("store: invalid project status transition")
	// ErrProjectNotHealthy is a change to a project that is coming up, going
	// away or gone: a site of it has nowhere to be served.
	ErrProjectNotHealthy = errors.New("store: the project is not healthy")
	// The refusals of a rollback, each one a thing a person can be told. The
	// message of a Refusal is what the API answers with.
	ErrNoLiveDeploy   = errors.New("store: the project has no live deploy")
	ErrDeployLive     = errors.New("store: the deploy is live already")
	ErrDeployNotFound = errors.New("store: no such deploy")
	// ErrInvalidInput is input the schema or the operation refuses.
	ErrInvalidInput = errors.New("store: invalid input")
	// ErrTokenRevoked and ErrTokenExpired are authentication refusals that are
	// not about the token being unknown.
	ErrTokenRevoked = errors.New("store: token revoked")
	ErrTokenExpired = errors.New("store: token expired")
)

// Refusal is a refusal a person reads: Kind says what sort it is, for errors.Is,
// and Message is the sentence the API answers with.
type Refusal struct {
	Kind    error
	Message string
}

func (r *Refusal) Error() string { return r.Kind.Error() + ": " + r.Message }

// Is makes errors.Is find the kind of the refusal.
func (r *Refusal) Is(target error) bool { return r.Kind == target }

// refuse builds a refusal of a kind with a message a person reads.
func refuse(kind error, format string, args ...any) error {
	return &Refusal{Kind: kind, Message: fmt.Sprintf(format, args...)}
}

// Store is the platform database. It is safe for concurrent use.
type Store struct {
	pool *pgxpool.Pool
}

// Open connects to the database at url and applies the migrations.
func Open(ctx context.Context, url string) (*Store, error) {
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		return nil, fmt.Errorf("open platform database: %w", err)
	}
	store := &Store{pool: pool}
	if err := store.migrate(ctx); err != nil {
		pool.Close()
		return nil, err
	}
	return store, nil
}

// OpenReadOnly opens the platform database for a process that only reads: no
// migration runs, every session is read-only, and the pool is bounded so one
// process serving public traffic cannot take every connection.
func OpenReadOnly(ctx context.Context, url string, maxConns int32) (*Store, error) {
	config, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, fmt.Errorf("open platform database: %w", err)
	}
	config.MaxConns = maxConns
	config.ConnConfig.RuntimeParams["default_transaction_read_only"] = "on"
	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		return nil, fmt.Errorf("open platform database: %w", err)
	}
	return &Store{pool: pool}, nil
}

// Close releases the connections.
func (s *Store) Close() {
	s.pool.Close()
}

// Actor is who performs an operation. Either a user, possibly through an access
// token, or the system acting on its own: the engine and the scripts that run
// with no person behind them. A zero Actor is not valid.
type Actor struct {
	UserID  uuid.UUID
	TokenID uuid.UUID
	System  bool
}

// SystemActor is the platform acting on its own, with no person behind it. It
// is not subject to the membership checks.
var SystemActor = Actor{System: true}

// validate refuses a zero actor, so a caller that forgets to say who acts is
// told instead of quietly acting as the system.
func (a Actor) validate() error {
	if a.System {
		if a.UserID != uuid.Nil || a.TokenID != uuid.Nil {
			return fmt.Errorf("%w: the system actor has no user and no token", ErrInvalidInput)
		}
		return nil
	}
	if a.UserID == uuid.Nil {
		return fmt.Errorf("%w: an operation needs an actor, a user or SystemActor", ErrInvalidInput)
	}
	return nil
}

func (a Actor) userID() *uuid.UUID {
	if a.UserID == uuid.Nil {
		return nil
	}
	return &a.UserID
}

func (a Actor) tokenID() *uuid.UUID {
	if a.TokenID == uuid.Nil {
		return nil
	}
	return &a.TokenID
}

// inTx runs fn in one transaction: committed when it returns nil, rolled back
// otherwise.
func (s *Store) inTx(ctx context.Context, fn func(pgx.Tx) error) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin transaction: %w", err)
	}
	defer func() {
		// A commit already closed the transaction; this is a no-op then.
		_ = tx.Rollback(ctx)
	}()

	if err := fn(tx); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit transaction: %w", err)
	}
	return nil
}

// execer is the part of pgx.Tx the audit writer needs.
type execer interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// auditEvent is one entry of the audit log, written in the transaction of the
// change it describes.
type auditEvent struct {
	actor        Actor
	organization *uuid.UUID
	projectRef   *string
	action       string
	details      map[string]any
}

func writeAudit(ctx context.Context, db execer, event auditEvent) error {
	details := make(map[string]any, len(event.details)+1)
	for key, value := range event.details {
		details[key] = value
	}
	// The audit log has to say when nobody was behind the change.
	if event.actor.System {
		details["actor"] = "system"
	}
	_, err := db.Exec(ctx,
		`insert into audit_events (actor_user_id, actor_token_id, organization_id, project_ref, action, details)
		 values ($1, $2, $3, $4, $5, $6)`,
		event.actor.userID(), event.actor.tokenID(), event.organization, event.projectRef, event.action, details)
	if err != nil {
		return fmt.Errorf("write audit event %s: %w", event.action, err)
	}
	return nil
}

// describe turns a Postgres constraint violation into one of the sentinels a
// caller understands, keeping the database message for the log.
func describe(err error) error {
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) {
		return err
	}
	switch pgErr.Code {
	case "23505": // unique_violation
		return fmt.Errorf("%w: %s", ErrAlreadyExists, pgErr.ConstraintName)
	case "23514", "23502", "22P02": // check_violation, not_null_violation, invalid_text_representation
		return fmt.Errorf("%w: %s", ErrInvalidInput, pgErr.Message)
	case "23503": // foreign_key_violation
		return fmt.Errorf("%w: %s", ErrNotFound, pgErr.ConstraintName)
	}
	return err
}
