package engine

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// LoginRoleTTL is how long a minted login role can log in. It only has to
// cover the moment the CLI connects; a session that is already open is not cut
// off when the role expires.
const LoginRoleTTL = 5 * time.Minute

// loginRolePrefix marks the roles the platform mints. Nothing else in the
// project's database is ever dropped.
const loginRolePrefix = "cli_login_"

// loginRoleName is the name of the one role the platform mints per project.
// The CLI's db diff excludes it by exact name (the pg-delta policy it ships
// names cli_login_postgres), so a name of our own invention, random or fixed,
// would land in every pulled migration as a CREATE ROLE statement.
const loginRoleName = loginRolePrefix + "postgres"

// SecretsName is the Secret in a project's namespace that holds the secrets a
// project's Edge Runtime reads as its environment: one key per name.
const SecretsName = "sibilla-secrets"

// secretsUpdatedAnnotation holds the write time of each key, as a JSON object
// of name to RFC 3339 timestamp.
const secretsUpdatedAnnotation = "sibilla.dev/updated-at"

// metaPort is the port the operator gives the postgres-meta Service.
const metaPort = 8080

// ErrProjectNotReady is a project whose stack does not answer yet.
var ErrProjectNotReady = errors.New("engine: the project's stack is not ready")

// LoginRole is a temporary database role the CLI logs in with. The password is
// in plain text: it is what the CLI authenticates with.
type LoginRole struct {
	Role     string
	Password string
	TTL      time.Duration
}

// Secret is one of a project's secrets. Value is what the API digests before
// it answers: the value itself never leaves the platform.
type Secret struct {
	Name      string
	Value     string
	UpdatedAt time.Time
}

// CreateLoginRole mints the role in the project's database that can log in
// for ttl and is a member of postgres, which is what the CLI switches to. A
// role from an earlier mint is reused with its password and expiry rotated,
// so a session that is already open keeps running. Roles minted earlier under
// random names are dropped once their expiry has passed.
func (e *Engine) CreateLoginRole(ctx context.Context, ref string, ttl time.Duration) (LoginRole, error) {
	if err := ValidateRef(ref); err != nil {
		return LoginRole{}, err
	}
	if ttl <= 0 {
		return LoginRole{}, fmt.Errorf("engine: a login role needs a positive ttl, not %s", ttl)
	}

	password, err := e.databasePassword(ctx, ref)
	if err != nil {
		return LoginRole{}, err
	}
	conn, err := pgx.Connect(ctx, e.databaseURL(ref, password))
	if err != nil {
		return LoginRole{}, fmt.Errorf("engine: connect to the database of %s: %w", ref, describeSecretError(err))
	}
	defer func() { _ = conn.Close(context.WithoutCancel(ctx)) }()

	if err := dropExpiredLoginRoles(ctx, conn); err != nil {
		return LoginRole{}, fmt.Errorf("engine: drop the expired login roles of %s: %w", ref, err)
	}

	secret, err := mintLoginRole(ctx, conn, ttl)
	if err != nil {
		return LoginRole{}, fmt.Errorf("engine: mint the login role in %s: %w", ref, err)
	}
	return LoginRole{Role: loginRoleName, Password: secret, TTL: ttl}, nil
}

// mintLoginRole creates the project's login role with a fresh password, valid
// for ttl, or rotates the password and the expiry of the one already there. It
// returns the password: the role's name is fixed, so the caller already knows
// it.
func mintLoginRole(ctx context.Context, conn *pgx.Conn, ttl time.Duration) (string, error) {
	secret, err := randomHex(32)
	if err != nil {
		return "", err
	}
	expires := time.Now().Add(ttl).UTC()

	// Dropping the existing role and creating it again would leave the open
	// session of a back-to-back invocation on a dead role oid, so rotate
	// instead when the role is still there.
	create := fmt.Sprintf("create role %s login password %s valid until %s in role postgres",
		quoteIdentifier(loginRoleName), quoteLiteral(secret), quoteLiteral(expires.Format(time.RFC3339)))
	if _, err := conn.Exec(ctx, create); err != nil {
		if !isRoleAlreadyExists(err) {
			return "", err
		}
		refresh := fmt.Sprintf("alter role %s login password %s valid until %s",
			quoteIdentifier(loginRoleName), quoteLiteral(secret), quoteLiteral(expires.Format(time.RFC3339)))
		if _, err := conn.Exec(ctx, refresh); err != nil {
			return "", err
		}
	}
	return secret, nil
}

// isRoleAlreadyExists is Postgres error 42710, duplicate_object, which a
// create of a role that is already there answers with.
func isRoleAlreadyExists(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "42710"
}

// dropExpiredLoginRoles removes the roles this platform minted whose validity
// ran out. They own nothing, so the drop only fails on a real problem.
func dropExpiredLoginRoles(ctx context.Context, conn *pgx.Conn) error {
	rows, err := conn.Query(ctx,
		`select rolname from pg_roles where starts_with(rolname, $1) and rolvaliduntil < now()`,
		loginRolePrefix)
	if err != nil {
		return err
	}
	var expired []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			rows.Close()
			return err
		}
		expired = append(expired, name)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}

	for _, name := range expired {
		if _, err := conn.Exec(ctx, "drop role if exists "+quoteIdentifier(name)); err == nil {
			continue
		}
		// A role that owns something cannot be dropped; it must not keep a
		// working password either.
		if _, err := conn.Exec(ctx, "alter role "+quoteIdentifier(name)+" nologin"); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
	}
	return nil
}

// databaseURL is where a project's Postgres answers from inside the cluster.
// The connection is made as supabase_admin: postgres has no admin option on
// itself, so it cannot grant postgres to a new role. Both share the password.
func (e *Engine) databaseURL(ref, password string) string {
	return e.databaseURLAs("supabase_admin", ref, password)
}

// ownerURL connects as postgres, the role a project owner gets. A login as
// postgres, not a set role on a superuser connection, so the SQL cannot reset
// its way back to supabase_admin.
func (e *Engine) ownerURL(ref, password string) string {
	return e.databaseURLAs("postgres", ref, password)
}

func (e *Engine) databaseURLAs(role, ref, password string) string {
	user := url.UserPassword(role, password)
	return fmt.Sprintf("postgres://%s@%s-postgres.%s.svc.cluster.local:5432/postgres?sslmode=prefer",
		user.String(), e.fullname(ref), ref)
}

// databasePassword reads the password the operator generated for the
// project's postgres and supabase_admin roles.
func (e *Engine) databasePassword(ctx context.Context, ref string) (string, error) {
	secret, err := e.clientset.CoreV1().Secrets(ref).Get(ctx, e.authSecretName(ref), metav1.GetOptions{})
	if err != nil {
		return "", fmt.Errorf("engine: read the database password of %s: %w", ref, describeSecretError(err))
	}
	password := secretString(secret.Data["password"])
	if password == "" {
		return "", fmt.Errorf("engine: project %s has an empty password", ref)
	}
	return password, nil
}

// Secrets reads a project's secrets, sorted by name. A project with no secrets
// yet has none, which is not an error.
func (e *Engine) Secrets(ctx context.Context, ref string) ([]Secret, error) {
	if err := ValidateRef(ref); err != nil {
		return nil, err
	}
	secret, err := e.clientset.CoreV1().Secrets(ref).Get(ctx, SecretsName, metav1.GetOptions{})
	if err != nil {
		if apierrors.IsNotFound(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("engine: read the secrets of %s: %w", ref, err)
	}

	written := updatedTimes(secret)
	secrets := make([]Secret, 0, len(secret.Data))
	for name, value := range secret.Data {
		secrets = append(secrets, Secret{
			Name:      name,
			Value:     string(value),
			UpdatedAt: written[name],
		})
	}
	sort.Slice(secrets, func(i, j int) bool { return secrets[i].Name < secrets[j].Name })
	return secrets, nil
}

// SetSecrets writes secrets into the project's Secret, creating it the first
// time. A name that is already there is overwritten.
func (e *Engine) SetSecrets(ctx context.Context, ref string, values map[string]string) error {
	if err := ValidateRef(ref); err != nil {
		return err
	}
	if len(values) == 0 {
		return nil
	}

	secret, err := e.clientset.CoreV1().Secrets(ref).Get(ctx, SecretsName, metav1.GetOptions{})
	switch {
	case apierrors.IsNotFound(err):
		secret = &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: SecretsName, Namespace: ref}}
	case err != nil:
		return fmt.Errorf("engine: read the secrets of %s: %w", ref, err)
	}
	if secret.Data == nil {
		secret.Data = map[string][]byte{}
	}
	written := updatedTimes(secret)
	now := time.Now().UTC()
	for name, value := range values {
		secret.Data[name] = []byte(value)
		written[name] = now
	}
	encodeUpdatedTimes(secret, written)

	if secret.ResourceVersion == "" {
		if _, err := e.clientset.CoreV1().Secrets(ref).Create(ctx, secret, metav1.CreateOptions{}); err != nil {
			return fmt.Errorf("engine: create the secrets of %s: %w", ref, err)
		}
		return nil
	}
	if _, err := e.clientset.CoreV1().Secrets(ref).Update(ctx, secret, metav1.UpdateOptions{}); err != nil {
		return fmt.Errorf("engine: write the secrets of %s: %w", ref, err)
	}
	return nil
}

// DeleteSecrets removes secrets by name. A name that is not there is not an
// error: the caller asked for it to be gone.
func (e *Engine) DeleteSecrets(ctx context.Context, ref string, names []string) error {
	if err := ValidateRef(ref); err != nil {
		return err
	}
	if len(names) == 0 {
		return nil
	}

	secret, err := e.clientset.CoreV1().Secrets(ref).Get(ctx, SecretsName, metav1.GetOptions{})
	if err != nil {
		if apierrors.IsNotFound(err) {
			return nil
		}
		return fmt.Errorf("engine: read the secrets of %s: %w", ref, err)
	}
	written := updatedTimes(secret)
	for _, name := range names {
		delete(secret.Data, name)
		delete(written, name)
	}
	encodeUpdatedTimes(secret, written)

	if _, err := e.clientset.CoreV1().Secrets(ref).Update(ctx, secret, metav1.UpdateOptions{}); err != nil {
		return fmt.Errorf("engine: write the secrets of %s: %w", ref, err)
	}
	return nil
}

// updatedTimes reads the write time of each secret key.
func updatedTimes(secret *corev1.Secret) map[string]time.Time {
	written := map[string]time.Time{}
	raw := secret.Annotations[secretsUpdatedAnnotation]
	if raw == "" {
		return written
	}
	var parsed map[string]string
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		return written
	}
	for name, value := range parsed {
		if at, err := time.Parse(time.RFC3339, value); err == nil {
			written[name] = at
		}
	}
	return written
}

func encodeUpdatedTimes(secret *corev1.Secret, written map[string]time.Time) {
	encoded := make(map[string]string, len(written))
	for name, at := range written {
		encoded[name] = at.UTC().Format(time.RFC3339)
	}
	raw, err := json.Marshal(encoded)
	if err != nil {
		return
	}
	if secret.Annotations == nil {
		secret.Annotations = map[string]string{}
	}
	secret.Annotations[secretsUpdatedAnnotation] = string(raw)
}

// TypeScriptTypes asks the project's own postgres-meta for the TypeScript
// types of its schema. includedSchemas narrows the generation to those
// schemas, the way the Management API's included_schemas query parameter does.
func (e *Engine) TypeScriptTypes(ctx context.Context, ref string, includedSchemas []string) (string, error) {
	if err := ValidateRef(ref); err != nil {
		return "", err
	}

	endpoint := fmt.Sprintf("http://%s-meta.%s.svc.cluster.local:%d/generators/typescript", e.fullname(ref), ref, metaPort)
	if len(includedSchemas) > 0 {
		endpoint += "?included_schemas=" + url.QueryEscape(strings.Join(includedSchemas, ","))
	}

	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return "", fmt.Errorf("engine: build the types request for %s: %w", ref, err)
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return "", fmt.Errorf("engine: ask postgres-meta of %s for the types: %w", ref, err)
	}
	defer func() { _ = response.Body.Close() }()

	body, err := io.ReadAll(io.LimitReader(response.Body, 8<<20))
	if err != nil {
		return "", fmt.Errorf("engine: read the types of %s: %w", ref, err)
	}
	if response.StatusCode != http.StatusOK {
		return "", fmt.Errorf("engine: postgres-meta of %s answered %d: %s",
			ref, response.StatusCode, strings.TrimSpace(string(body)))
	}
	return string(body), nil
}

// randomHex draws n bytes from the system source and writes them as hex.
func randomHex(n int) (string, error) {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("engine: draw a random value: %w", err)
	}
	return hex.EncodeToString(buf), nil
}

// quoteIdentifier and quoteLiteral are the SQL quoting Postgres itself does.
func quoteIdentifier(name string) string {
	return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
}

func quoteLiteral(value string) string {
	return `'` + strings.ReplaceAll(value, `'`, `''`) + `'`
}
