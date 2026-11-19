package engine

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"net/url"

	"sibilla/internal/pgtest"
)

// The mint talks to a real Postgres: the name, the membership, the expiry and
// the reuse are all the database's to enforce. The container is the pinned
// platform image, so the tests need a running Docker.
func TestMain(m *testing.M) {
	os.Exit(pgtest.Main(m))
}

func connect(t *testing.T, url string) *pgx.Conn {
	t.Helper()
	conn, err := pgx.Connect(context.Background(), url)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close(context.Background()) })
	return conn
}

// oneRole is what a fresh database holds after a mint, as the CLI's diff would
// see it: one role, the fixed name, a member of postgres, able to log in.
func oneRole(t *testing.T, conn *pgx.Conn) (name string, canLogin bool, member bool) {
	t.Helper()
	err := conn.QueryRow(context.Background(), `
		select r.rolname, r.rolcanlogin,
		       exists (select 1 from pg_auth_members m where m.member = r.oid
		                                           and m.roleid = (select oid from pg_roles where rolname = 'postgres'))
		from pg_roles r
		where starts_with(r.rolname, $1)`,
		loginRolePrefix).Scan(&name, &canLogin, &member)
	if err != nil {
		t.Fatalf("read the roles: %v", err)
	}
	return name, canLogin, member
}

func TestMintLoginRole(t *testing.T) {
	url := pgtest.New(t)
	conn := connect(t, url)
	ctx := context.Background()
	ttl := 5 * time.Minute

	first, err := mintLoginRole(ctx, conn, ttl)
	if err != nil {
		t.Fatalf("the first mint: %v", err)
	}

	// The name is not random: the CLI's default diff engine skips the role by
	// exact name, and any other spelling lands in a pulled migration.
	name, canLogin, member := oneRole(t, conn)
	if want := "cli_login_postgres"; name != want {
		t.Errorf("the role is %q, want %q", name, want)
	}
	if !canLogin || !member {
		t.Errorf("the role cannot log in (%t) or is not a member of postgres (%t)", canLogin, member)
	}

	// A second mint reuses the role and rotates its password, instead of
	// leaving a second role behind.
	second, err := mintLoginRole(ctx, conn, ttl)
	if err != nil {
		t.Fatalf("the second mint: %v", err)
	}
	if second == first {
		t.Errorf("the second mint kept the password of the first one")
	}
	var extra int
	if err := conn.QueryRow(ctx,
		"select count(*) from pg_roles where starts_with(rolname, $1) and rolname <> $2",
		loginRolePrefix, loginRoleName).Scan(&extra); err != nil {
		t.Fatalf("count the roles: %v", err)
	}
	if extra != 0 {
		t.Errorf("a second mint left %d roles besides %s", extra, loginRoleName)
	}
	var validUntil time.Time
	if err := conn.QueryRow(ctx,
		"select rolvaliduntil from pg_roles where rolname = $1", loginRoleName).Scan(&validUntil); err != nil {
		t.Fatalf("read the expiry: %v", err)
	}
	if remaining := time.Until(validUntil); remaining <= 0 {
		t.Errorf("the role's validity is %s, in the past", remaining)
	}

	// The rotated password authenticates on a fresh connection as the role; the
	// one it replaced does not. The URL is rebuilt from the container's, so the
	// scheme, the host and the passwordless user never matter.
	login := func(password string) error {
		session, err := pgx.Connect(ctx, asRoleURL(url, password))
		if err != nil {
			return err
		}
		return session.Close(ctx)
	}
	if err := login(second); err != nil {
		t.Errorf("the rotated password does not authenticate as the role: %v", err)
	}
	if err := login(first); err == nil {
		t.Error("the rotated-out password still authenticates as the role")
	}
}

// asRoleURL is the container's URL with the login role and a password in it.
func asRoleURL(base, password string) string {
	parsed, err := url.Parse(base)
	if err != nil {
		panic(err)
	}
	session := *parsed
	session.User = url.UserPassword(loginRoleName, password)
	return session.String()
}

// A role minted before the fixed name existed stays until its expiry passes,
// then goes away on the next mint.
func TestDropExpiredLoginRoles(t *testing.T) {
	conn := connect(t, pgtest.New(t))
	ctx := context.Background()

	// The random-named roles of earlier platform versions, one expired and
	// one still valid.
	for name, until := range map[string]time.Time{
		"cli_login_1234567890abcdef": time.Now().Add(-time.Hour).UTC(),
		"cli_login_fedcba0987654321": time.Now().Add(time.Hour).UTC(),
	} {
		if _, err := conn.Exec(ctx, "create role "+quoteIdentifier(name)+
			" login password 'x' valid until "+quoteLiteral(until.Format(time.RFC3339))); err != nil {
			t.Fatalf("create %s: %v", name, err)
		}
	}

	if err := dropExpiredLoginRoles(ctx, conn); err != nil {
		t.Fatalf("drop the expired roles: %v", err)
	}
	var gone bool
	if err := conn.QueryRow(ctx,
		"select exists (select 1 from pg_roles where rolname = 'cli_login_1234567890abcdef')").Scan(&gone); err != nil {
		t.Fatalf("read the roles: %v", err)
	}
	if gone {
		t.Error("the expired role survived the sweep")
	}
	var valid bool
	if err := conn.QueryRow(ctx,
		"select exists (select 1 from pg_roles where rolname = 'cli_login_fedcba0987654321')").Scan(&valid); err != nil {
		t.Fatalf("read the roles: %v", err)
	}
	if !valid {
		t.Error("the sweep dropped a role that had not expired")
	}
}
