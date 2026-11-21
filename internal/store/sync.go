package store

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
)

// SyncTokenPrefix starts every sync token. It is deliberately not the access
// token prefix, so a sync token can never authenticate a user and a user's
// token can never be mistaken for one.
const SyncTokenPrefix = "sbsync_"

const syncTokenRandomBytes = 20 // 40 hex characters after the prefix

// NewSyncToken draws a sync token and returns it with the hash the API stores.
// The plaintext never touches the platform database.
func NewSyncToken() (plaintext, digest string, err error) {
	buf := make([]byte, syncTokenRandomBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", "", fmt.Errorf("generate a sync token: %w", err)
	}
	plaintext = SyncTokenPrefix + hex.EncodeToString(buf)
	return plaintext, SyncTokenDigest(plaintext), nil
}

// SyncTokenDigest is the stored form of a sync token: its SHA-256, in hex.
func SyncTokenDigest(plaintext string) string {
	return hex.EncodeToString(hashToken(plaintext))
}

// EnsureSyncToken stores the digest of a project's sync token. A project
// with a token already keeps it: the token is drawn once, with the project.
func (s *Store) EnsureSyncToken(ctx context.Context, projectRef, digest string) (string, error) {
	stored := digest
	err := s.pool.QueryRow(ctx,
		`insert into project_sync_tokens (project_ref, token_sha256) values ($1, $2)
		 on conflict (project_ref) do nothing
		 returning token_sha256`,
		projectRef, digest).Scan(&stored)
	if errors.Is(err, pgx.ErrNoRows) {
		// The row was there: read the digest that applies.
		return s.SyncTokenHash(ctx, projectRef)
	}
	if err != nil {
		return "", fmt.Errorf("write the sync token of %s: %w", projectRef, err)
	}
	return stored, nil
}

// SyncTokenHash reads the digest of a project's sync token. A project with
// none is ErrNotFound: nothing may poll its functions.
func (s *Store) SyncTokenHash(ctx context.Context, projectRef string) (string, error) {
	var digest string
	err := s.pool.QueryRow(ctx,
		"select token_sha256 from project_sync_tokens where project_ref = $1", projectRef).
		Scan(&digest)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", fmt.Errorf("%w: sync token of %s", ErrNotFound, projectRef)
	}
	if err != nil {
		return "", fmt.Errorf("read the sync token of %s: %w", projectRef, err)
	}
	return digest, nil
}

// SyncTokenProject resolves a sync token to its project. The token names its
// own project and nothing else: another ref is ErrNotFound, so a sidecar can
// never read another project's functions. A deleted project has no token row
// either, so a stale sidecar is refused too.
func (s *Store) SyncTokenProject(ctx context.Context, token, projectRef string) (Project, error) {
	token = strings.TrimSpace(token)
	var project Project
	if !strings.HasPrefix(token, SyncTokenPrefix) {
		return project, fmt.Errorf("%w: sync token", ErrNotFound)
	}
	digest := hex.EncodeToString(hashToken(token))
	err := s.pool.QueryRow(ctx,
		`select p.ref, p.organization_id, p.name, p.region, p.status, p.created_at, p.updated_at
		 from project_sync_tokens t join projects p on p.ref = t.project_ref
		 where t.token_sha256 = $1`,
		digest).
		Scan(&project.Ref, &project.OrganizationID, &project.Name, &project.Region,
			&project.Status, &project.CreatedAt, &project.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Project{}, fmt.Errorf("%w: sync token", ErrNotFound)
	}
	if err != nil {
		return Project{}, fmt.Errorf("resolve a sync token: %w", err)
	}
	if project.Ref != projectRef || project.Status == ProjectDeleted {
		return Project{}, fmt.Errorf("%w: project %q", ErrNotFound, projectRef)
	}
	return project, nil
}
