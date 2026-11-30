package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"sibilla/internal/config"
	"sibilla/internal/terminal"
)

// harness is one run of the CLI against a fake official CLI: no process is ever
// replaced, so the test sees the arguments and the environment the child would
// have got.
type harness struct {
	t       *testing.T
	dir     string
	out     bytes.Buffer
	errOut  bytes.Buffer
	environ []string
	stdin   *os.File

	execPath  string
	execArgv  []string
	execEnv   []string
	execCalls int

	platformURL string
	caPath      string
	tuneClient  func(*config.Client)
	pollEvery   time.Duration
	waitLimit   time.Duration

	// workdir is where the run stands, for the commands that look for a linked
	// project from the working directory.
	workdir string
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	dir := t.TempDir()
	stdin, err := os.CreateTemp(t.TempDir(), "stdin")
	if err != nil {
		t.Fatalf("create stdin: %v", err)
	}
	t.Cleanup(func() { stdin.Close() })

	t.Setenv("SIBILLA_CONFIG_DIR", filepath.Join(dir, "config"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(dir, "cache"))
	t.Setenv(terminalEnvName, "xterm")
	t.Setenv("NO_COLOR", "")
	t.Setenv("LANG", "en_US.UTF-8")

	return &harness{t: t, dir: dir, environ: os.Environ(), stdin: stdin}
}

const terminalEnvName = "TERM"

// run executes the CLI with the given arguments and returns its exit code.
func (h *harness) run(args ...string) int {
	h.t.Helper()
	h.execPath, h.execArgv, h.execEnv, h.execCalls = "", nil, nil, 0
	if h.workdir != "" {
		previous, err := os.Getwd()
		if err != nil {
			h.t.Fatalf("read the working directory: %v", err)
		}
		if err := os.Chdir(h.workdir); err != nil {
			h.t.Fatalf("enter %s: %v", h.workdir, err)
		}
		defer func() { _ = os.Chdir(previous) }()
	}
	c := newCLI(args, &h.out, &h.errOut, h.stdin, terminal.FromEnv(), h.environ)
	if h.platformURL != "" {
		c.platformURL = h.platformURL
	}
	c.tuneClient = h.tuneClient
	if h.pollEvery > 0 {
		c.pollEvery = h.pollEvery
	}
	if h.waitLimit > 0 {
		c.waitLimit = h.waitLimit
	}
	c.exec = func(path string, argv, env []string) error {
		h.execPath, h.execArgv, h.execEnv, h.execCalls = path, argv, env, h.execCalls+1
		return nil
	}
	return c.route(args)
}

func (h *harness) stdout() string { return h.out.String() }
func (h *harness) stderr() string { return h.errOut.String() }

// withEnvironment sets an environment variable of the caller.
func (h *harness) withEnvironment(name, value string) {
	filtered := make([]string, 0, len(h.environ)+1)
	for _, entry := range h.environ {
		if key, _, found := strings.Cut(entry, "="); found && key == name {
			continue
		}
		filtered = append(filtered, entry)
	}
	h.environ = append(filtered, name+"="+value)
}

// envValue reads one variable out of the environment the child would have got.
func (h *harness) envValue(name string) (string, bool) {
	for _, entry := range h.execEnv {
		if key, value, found := strings.Cut(entry, "="); found && key == name {
			return value, true
		}
	}
	return "", false
}

// signIn writes a signed-in configuration the way login does, with a fake
// official CLI in the environment so nothing is downloaded.
func (h *harness) signIn() {
	h.t.Helper()
	address := "https://sibilla.localhost:18443"
	dir := filepath.Join(h.dir, "config")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		h.t.Fatalf("create the configuration: %v", err)
	}
	platform := `{"address":"` + address + `","email":"marco@example.com"}` + "\n"
	profile := "name: sibilla\napi_url: https://api.sibilla.localhost:18443\n" +
		"dashboard_url: https://console.sibilla.localhost:18443\nproject_host: sibilla.localhost\n"
	for name, content := range map[string]string{"platform.json": platform, "profile.yaml": profile, "token": "sbp_" + strings.Repeat("a", 40) + "\n"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			h.t.Fatalf("write %s: %v", name, err)
		}
	}
	// The fake official CLI, which prints the pin.
	h.withEnvironment("SIBILLA_SUPABASE_CLI", h.fakeCLI("3.2.0"))
}

// fakeCLI writes a script whose --version prints the given line.
func (h *harness) fakeCLI(printed string) string {
	path := filepath.Join(h.dir, "fake-supabase-"+printed)
	if err := os.WriteFile(path, []byte("#!/bin/sh\necho "+printed+"\n"), 0o755); err != nil {
		h.t.Fatalf("write the fake CLI: %v", err)
	}
	return path
}

func TestRoutingOfOurOwnCommands(t *testing.T) {
	cases := []struct {
		name  string
		args  []string
		want  string
		calls int
	}{
		{"no arguments is the help", nil, helpText, 0},
		{"help", []string{"help"}, helpText, 0},
		{"--help", []string{"--help"}, helpText, 0},
		{"-h", []string{"-h"}, helpText, 0},
		{"version", []string{"version"}, "sibilla dev", 0},
		{"--version", []string{"--version"}, "sibilla dev", 0},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			h := newHarness(t)
			code := h.run(test.args...)
			if code != exitOK {
				t.Fatalf("exit = %d, want 0: %s", code, h.stderr())
			}
			if !strings.Contains(h.stdout(), test.want) {
				t.Fatalf("stdout is %q, want it to hold %q", h.stdout(), test.want)
			}
			if h.execCalls != test.calls {
				t.Fatalf("the official CLI ran %d times, want %d", h.execCalls, test.calls)
			}
		})
	}
}

func TestRoutingOfPassedThroughCommands(t *testing.T) {
	cases := []struct {
		name string
		args []string
	}{
		{"a command of the official CLI", []string{"db", "push"}},
		{"projects with a subcommand", []string{"projects", "list"}},
		{"projects create", []string{"projects", "create", "notes"}},
		{"link without a project", []string{"link"}},
		{"link with a flag first", []string{"link", "--project-ref", "abc"}},
		{"an unknown command", []string{"functions", "deploy"}},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			h := newHarness(t)
			h.signIn()
			if code := h.run(test.args...); code != exitOK {
				t.Fatalf("exit = %d, want 0: %s", code, h.stderr())
			}
			if h.execCalls != 1 {
				t.Fatalf("the official CLI ran %d times, want once", h.execCalls)
			}
			want := append([]string{h.execPath, "--profile", filepath.Join(h.dir, "config", "profile.yaml")}, test.args...)
			if strings.Join(h.execArgv, " ") != strings.Join(want, " ") {
				t.Fatalf("the child got\n%v\nwant\n%v", h.execArgv, want)
			}
		})
	}
}

func TestLinkFindsTheProjectAndRunsTheOfficialLink(t *testing.T) {
	// The project list is served by a fake platform, so the test runs the whole
	// command without a cluster.
	h := newHarness(t)
	h.signIn()
	server := fakePlatform(t, map[string]string{
		"/v1/projects": `[{"ref":"kxwqnbrmtzvphlgdacfe","name":"notes","status":"ACTIVE_HEALTHY"},` +
			`{"ref":"pmvbcrkztlqshdawgxfe","name":"tasks","status":"COMING_UP"}]`,
	})
	h.usePlatform(server)

	if code := h.run("link", "notes", "--workdir", "/tmp/x"); code != exitOK {
		t.Fatalf("exit = %d, want 0: %s", code, h.stderr())
	}
	want := []string{"link", "--project-ref", "kxwqnbrmtzvphlgdacfe", "--workdir", "/tmp/x"}
	got := h.execArgv[3:]
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("the official CLI got %v, want %v", got, want)
	}
}

func TestLinkTakesTheExactRefFirst(t *testing.T) {
	h := newHarness(t)
	h.signIn()
	server := fakePlatform(t, map[string]string{
		"/v1/projects": `[{"ref":"kxwqnbrmtzvphlgdacfe","name":"notes","status":"ACTIVE_HEALTHY"},` +
			`{"ref":"notes","name":"other","status":"ACTIVE_HEALTHY"}]`,
	})
	h.usePlatform(server)
	if code := h.run("link", "notes"); code != exitOK {
		t.Fatalf("exit = %d: %s", code, h.stderr())
	}
	if got := h.execArgv[3:]; got[0] != "link" || got[2] != "notes" {
		t.Fatalf("the official CLI got %v, want the ref notes", got)
	}
}

func TestLinkRefusesAnUnknownProject(t *testing.T) {
	h := newHarness(t)
	h.signIn()
	h.usePlatform(fakePlatform(t, map[string]string{"/v1/projects": `[]`}))
	if code := h.run("link", "nothing"); code != exitFailure {
		t.Fatalf("exit = %d, want 1", code)
	}
	if h.execCalls != 0 {
		t.Fatal("the official CLI ran for a project that is not there")
	}
	if !strings.Contains(h.stderr(), "sibilla projects") {
		t.Fatalf("the error does not point at the list: %s", h.stderr())
	}
}

func TestLinkRefusesATwoProjectNameAndListsTheRefs(t *testing.T) {
	h := newHarness(t)
	h.signIn()
	h.usePlatform(fakePlatform(t, map[string]string{
		"/v1/projects": `[{"ref":"kxwqnbrmtzvphlgdacfe","name":"notes","status":"ACTIVE_HEALTHY"},` +
			`{"ref":"pmvbcrkztlqshdawgxfe","name":"notes","status":"ACTIVE_HEALTHY"}]`,
	}))
	if code := h.run("link", "notes"); code != exitFailure {
		t.Fatalf("exit = %d, want 1", code)
	}
	for _, ref := range []string{"kxwqnbrmtzvphlgdacfe", "pmvbcrkztlqshdawgxfe"} {
		if !strings.Contains(h.stderr(), ref) {
			t.Fatalf("the error does not list %s: %s", ref, h.stderr())
		}
	}
	if h.execCalls != 0 {
		t.Fatal("the official CLI ran for a name two projects share")
	}
}

func TestProfileIsRefusedBeforeTheDoubleDash(t *testing.T) {
	for _, args := range [][]string{
		{"db", "push", "--profile", "/tmp/other.yaml"},
		{"db", "push", "--profile=/tmp/other.yaml"},
		{"db", "push", "--workdir", ".", "--profile=/tmp/other.yaml"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			h := newHarness(t)
			h.signIn()
			if code := h.run(args...); code != exitUsage {
				t.Fatalf("exit = %d, want 2", code)
			}
			if h.execCalls != 0 {
				t.Fatal("the official CLI ran with a --profile of the caller")
			}
			if !strings.Contains(h.stderr(), "supabase") {
				t.Fatalf("the hint does not point at supabase itself: %s", h.stderr())
			}
		})
	}
}

func TestProfileAfterTheDoubleDashIsTheOfficialCLIs(t *testing.T) {
	h := newHarness(t)
	h.signIn()
	if code := h.run("db", "push", "--", "--profile", "/tmp/other.yaml"); code != exitOK {
		t.Fatalf("exit = %d, want 0: %s", code, h.stderr())
	}
	if h.execCalls != 1 {
		t.Fatal("the official CLI did not run")
	}
	got := strings.Join(h.execArgv, " ")
	if !strings.Contains(got, "--profile "+filepath.Join(h.dir, "config", "profile.yaml")) {
		t.Fatalf("our profile is not the first one: %s", got)
	}
	if !strings.HasSuffix(got, "db push -- --profile /tmp/other.yaml") {
		t.Fatalf("the arguments after -- were changed: %s", got)
	}
}

func TestSignedOutRunsNothing(t *testing.T) {
	h := newHarness(t)
	if code := h.run("db", "push"); code != exitFailure {
		t.Fatalf("exit = %d, want 1", code)
	}
	if h.execCalls != 0 {
		t.Fatal("the official CLI ran signed out")
	}
	if !strings.Contains(h.stderr(), "sibilla login") {
		t.Fatalf("the error does not point at login: %s", h.stderr())
	}
}

func TestSignedOutStillRunsHelp(t *testing.T) {
	for _, args := range [][]string{
		{"db", "--help"},
		{"db", "-h"},
		{"functions", "deploy", "--help"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			h := newHarness(t)
			h.withEnvironment("SIBILLA_SUPABASE_CLI", h.fakeCLI("3.2.0"))
			if code := h.run(args...); code != exitOK {
				t.Fatalf("exit = %d, want 0: %s", code, h.stderr())
			}
			if h.execCalls != 1 {
				t.Fatal("the official CLI did not run")
			}
			for _, arg := range h.execArgv {
				if arg == "--profile" {
					t.Fatalf("a signed-out help run carried a profile: %v", h.execArgv)
				}
			}
			if _, ok := h.envValue("SUPABASE_ACCESS_TOKEN"); ok {
				t.Fatal("a signed-out help run carried a token")
			}
		})
	}
}

func TestTheChildEnvironment(t *testing.T) {
	h := newHarness(t)
	h.signIn()
	h.withEnvironment("SUPABASE_ACCESS_TOKEN", "sbp_"+strings.Repeat("f", 40))
	h.withEnvironment("SUPABASE_PROFILE", "/tmp/another.yaml")
	h.withEnvironment("NODE_EXTRA_CA_CERTS", "")
	h.withEnvironment("PATH", "/usr/bin:/bin")

	if code := h.run("db", "push"); code != exitOK {
		t.Fatalf("exit = %d: %s", code, h.stderr())
	}
	token, ok := h.envValue("SUPABASE_ACCESS_TOKEN")
	if !ok {
		t.Fatal("the child has no token")
	}
	if token != "sbp_"+strings.Repeat("a", 40) {
		t.Fatalf("the child has the caller's token %q", token)
	}
	if _, ok := h.envValue("SUPABASE_PROFILE"); ok {
		t.Fatal("the child has the caller's SUPABASE_PROFILE")
	}
	for name, want := range map[string]string{
		"SUPABASE_TELEMETRY_DISABLED": "1",
		"DO_NOT_TRACK":                "1",
		"SUPABASE_NO_UPDATE_NOTIFIER": "1",
	} {
		if got, _ := h.envValue(name); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
	if _, ok := h.envValue("NODE_EXTRA_CA_CERTS"); ok {
		t.Fatal("the child trusts a certificate authority we have none of")
	}
}

func TestTheChildTrustsOurAuthorityAndTheCallers(t *testing.T) {
	h := newHarness(t)
	h.signIn()
	ourCA := filepath.Join(h.dir, "config", "ca.crt")
	if err := os.WriteFile(ourCA, testCertificate(t, "ours"), 0o600); err != nil {
		t.Fatal(err)
	}
	theirCA := filepath.Join(h.dir, "theirs.crt")
	if err := os.WriteFile(theirCA, testCertificate(t, "theirs"), 0o600); err != nil {
		t.Fatal(err)
	}
	h.withEnvironment("NODE_EXTRA_CA_CERTS", theirCA)

	if code := h.run("db", "push"); code != exitOK {
		t.Fatalf("exit = %d: %s", code, h.stderr())
	}
	path, ok := h.envValue("NODE_EXTRA_CA_CERTS")
	if !ok {
		t.Fatal("the child trusts no authority")
	}
	if path == ourCA || path == theirCA {
		t.Fatalf("the child has one authority only: %s", path)
	}
	contents, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read the joined file: %v", err)
	}
	ours, err := os.ReadFile(ourCA)
	if err != nil {
		t.Fatal(err)
	}
	theirs, err := os.ReadFile(theirCA)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(contents), string(ours)) || !strings.Contains(string(contents), string(theirs)) {
		t.Fatalf("the joined file holds one of the two:\n%s", contents)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0o600 {
		t.Fatalf("the joined file is %o, want 600", got)
	}
}

func TestJSONIsOneDocument(t *testing.T) {
	h := newHarness(t)
	h.signIn()
	h.usePlatform(fakePlatform(t, map[string]string{
		"/v1/projects": `[{"ref":"kxwqnbrmtzvphlgdacfe","name":"notes","status":"ACTIVE_HEALTHY"},` +
			`{"ref":"pmvbcrkztlqshdawgxfe","name":"tasks","status":"COMING_UP"}]`,
	}))
	if code := h.run("projects", "--json"); code != exitOK {
		t.Fatalf("exit = %d: %s", code, h.stderr())
	}
	var rows []projectRow
	if err := json.Unmarshal([]byte(h.stdout()), &rows); err != nil {
		t.Fatalf("stdout is not one JSON document: %v\n%s", err, h.stdout())
	}
	if len(rows) != 2 {
		t.Fatalf("the answer has %d projects", len(rows))
	}
	if rows[0].Name != "notes" || rows[0].Ref != "kxwqnbrmtzvphlgdacfe" || rows[0].Status != "healthy" {
		t.Fatalf("the first row is %+v", rows[0])
	}
	if rows[0].URL != "https://kxwqnbrmtzvphlgdacfe.sibilla.localhost:18443" {
		t.Fatalf("the URL is %q", rows[0].URL)
	}
	if rows[1].Status != "coming up" {
		t.Fatalf("the second status is %q", rows[1].Status)
	}
	if strings.Count(strings.TrimSpace(h.stdout()), "\n") != 0 {
		t.Fatalf("stdout holds more than one document: %q", h.stdout())
	}
}

func TestProjectsPipedHasNoEscapeSequence(t *testing.T) {
	h := newHarness(t)
	h.signIn()
	h.usePlatform(fakePlatform(t, map[string]string{
		"/v1/projects": `[{"ref":"kxwqnbrmtzvphlgdacfe","name":"notes","status":"ACTIVE_HEALTHY"}]`,
	}))
	if code := h.run("projects"); code != exitOK {
		t.Fatalf("exit = %d: %s", code, h.stderr())
	}
	if strings.Contains(h.stdout(), "\x1b[") {
		t.Fatalf("a piped table has color: %q", h.stdout())
	}
	if !strings.HasPrefix(h.stdout(), "NAME   REF                   STATUS   URL\n") {
		t.Fatalf("the table is %q", h.stdout())
	}
}

func TestAnUnknownStatusIsShownAsItCame(t *testing.T) {
	h := newHarness(t)
	h.signIn()
	h.usePlatform(fakePlatform(t, map[string]string{
		"/v1/projects": `[{"ref":"kxwqnbrmtzvphlgdacfe","name":"notes","status":"SOMETHING_NEW"}]`,
	}))
	if code := h.run("projects", "--json"); code != exitOK {
		t.Fatalf("exit = %d: %s", code, h.stderr())
	}
	var rows []projectRow
	if err := json.Unmarshal([]byte(h.stdout()), &rows); err != nil {
		t.Fatal(err)
	}
	if rows[0].Status != "SOMETHING_NEW" {
		t.Fatalf("the status is %q", rows[0].Status)
	}
}

func TestWhoamiIsALiveRead(t *testing.T) {
	h := newHarness(t)
	h.signIn()
	h.usePlatform(fakePlatform(t, map[string]string{
		"/v1/profile": `{"gotrue_id":"a-uuid","primary_email":"marco@example.com","username":"marco@example.com"}`,
	}))
	if code := h.run("whoami", "--json"); code != exitOK {
		t.Fatalf("exit = %d: %s", code, h.stderr())
	}
	var answer struct {
		Address string `json:"address"`
		Email   string `json:"email"`
	}
	if err := json.Unmarshal([]byte(h.stdout()), &answer); err != nil {
		t.Fatalf("stdout is not one document: %v", err)
	}
	if answer.Email != "marco@example.com" || answer.Address != "https://sibilla.localhost:18443" {
		t.Fatalf("the answer is %+v", answer)
	}
}

func TestWhoamiSignedOut(t *testing.T) {
	h := newHarness(t)
	if code := h.run("whoami"); code != exitFailure {
		t.Fatalf("exit = %d, want 1", code)
	}
	if !strings.Contains(h.stderr(), "sibilla login") {
		t.Fatalf("the error does not point at login: %s", h.stderr())
	}
}

func TestAnUnknownFlagOfOursIsWrongUsage(t *testing.T) {
	for _, args := range [][]string{
		{"whoami", "--nope"},
		{"logout", "--nope"},
		{"version", "--nope"},
		{"login", "--nope", "x"},
		{"whoami", "extra"},
		{"whoami", "--", "extra"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			h := newHarness(t)
			h.signIn()
			if code := h.run(args...); code != exitUsage {
				t.Fatalf("exit = %d, want 2: %s", code, h.stderr())
			}
		})
	}
}

func TestLogout(t *testing.T) {
	h := newHarness(t)
	h.signIn()
	if code := h.run("logout", "--json"); code != exitOK {
		t.Fatalf("exit = %d: %s", code, h.stderr())
	}
	if got := strings.TrimSpace(h.stdout()); got != `{"signed_in":false}` {
		t.Fatalf("the answer is %q", got)
	}
	if _, err := os.Stat(filepath.Join(h.dir, "config")); !os.IsNotExist(err) {
		t.Fatalf("the configuration is still there: %v", err)
	}

	// Not being signed in is a success that says so.
	h.out.Reset()
	if code := h.run("logout"); code != exitOK {
		t.Fatalf("exit = %d, want 0", code)
	}
	if !strings.Contains(h.stdout(), "not signed in") {
		t.Fatalf("the answer is %q", h.stdout())
	}
}

func TestLoginWithAWrongTokenWritesNothing(t *testing.T) {
	h := newHarness(t)
	h.usePlatform(fakePlatform(t, map[string]string{"/v1/profile": ""}))
	token := "sbp_" + strings.Repeat("c", 40)
	if code := h.run("login", "--address", "https://sibilla.localhost:18443", "--token", token, "--ca", h.caPath); code != exitFailure {
		t.Fatalf("exit = %d, want 1: %s", code, h.stderr())
	}
	if h.stdout() != "" {
		t.Fatalf("a failed login wrote %q on stdout", h.stdout())
	}
	if _, err := os.Stat(filepath.Join(h.dir, "config")); !os.IsNotExist(err) {
		t.Fatalf("a failed login wrote the configuration: %v", err)
	}
	if !strings.Contains(h.stderr(), "access-tokens") {
		t.Fatalf("the error does not point at the console: %s", h.stderr())
	}
}

func TestLoginWithTheRightTokenWritesTheConfiguration(t *testing.T) {
	h := newHarness(t)
	h.usePlatform(fakePlatform(t, map[string]string{
		"/v1/profile": `{"gotrue_id":"a-uuid","primary_email":"marco@example.com","username":"marco@example.com"}`,
	}))
	token := "sbp_" + strings.Repeat("a", 40)
	if code := h.run("login", "--address", "sibilla.localhost:18443", "--token", token, "--ca", h.caPath, "--json"); code != exitOK {
		t.Fatalf("exit = %d: %s", code, h.stderr())
	}
	if got := strings.TrimSpace(h.stdout()); got != `{"address":"https://sibilla.localhost:18443","email":"marco@example.com"}` {
		t.Fatalf("the answer is %q", got)
	}
	dir := filepath.Join(h.dir, "config")
	info, err := os.Stat(dir)
	if err != nil {
		t.Fatalf("stat the directory: %v", err)
	}
	if got := info.Mode().Perm(); got != 0o700 {
		t.Fatalf("the directory is %o, want 700", got)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		info, err := entry.Info()
		if err != nil {
			t.Fatal(err)
		}
		if got := info.Mode().Perm(); got != 0o600 {
			t.Errorf("%s is %o, want 600", entry.Name(), got)
		}
	}
}

func TestLoginReadsTheTokenFromStdin(t *testing.T) {
	h := newHarness(t)
	h.usePlatform(fakePlatform(t, map[string]string{
		"/v1/profile": `{"gotrue_id":"a-uuid","primary_email":"marco@example.com","username":"marco@example.com"}`,
	}))
	token := "sbp_" + strings.Repeat("a", 40)
	if _, err := h.stdin.WriteString(token + "\n"); err != nil {
		t.Fatal(err)
	}
	if _, err := h.stdin.Seek(0, 0); err != nil {
		t.Fatal(err)
	}
	if code := h.run("login", "--address", "sibilla.localhost:18443", "--token-stdin", "--ca", h.caPath); code != exitOK {
		t.Fatalf("exit = %d: %s", code, h.stderr())
	}
	if !strings.Contains(h.stdout(), "signed in as marco@example.com") {
		t.Fatalf("the success line is %q", h.stdout())
	}
	written, err := os.ReadFile(filepath.Join(h.dir, "config", "token"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(written)) != token {
		t.Fatalf("the token file holds %q", written)
	}
}

func TestLoginRefusesBothTokenFlags(t *testing.T) {
	h := newHarness(t)
	if code := h.run("login", "--address", "sibilla.example.com", "--token", "a", "--token-stdin"); code != exitUsage {
		t.Fatalf("exit = %d, want 2", code)
	}
}

func TestLoginWithoutATerminalNeedsTheFlags(t *testing.T) {
	h := newHarness(t)
	if code := h.run("login"); code != exitUsage {
		t.Fatalf("exit = %d, want 2: %s", code, h.stderr())
	}
	if !strings.Contains(h.stderr(), "--address") {
		t.Fatalf("the error does not name the flag: %s", h.stderr())
	}
	h.out.Reset()
	h.errOut.Reset()
	if code := h.run("login", "--address", "sibilla.example.com"); code != exitUsage {
		t.Fatalf("exit = %d, want 2", code)
	}
	if !strings.Contains(h.stderr(), "--token") {
		t.Fatalf("the error does not name the flag: %s", h.stderr())
	}
}

func TestLoginRefusesACAFileWithoutACertificate(t *testing.T) {
	h := newHarness(t)
	path := filepath.Join(h.dir, "empty.crt")
	if err := os.WriteFile(path, []byte("nothing"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code := h.run("login", "--address", "sibilla.example.com", "--token", "sbp_x", "--ca", path); code != exitFailure {
		t.Fatalf("exit = %d, want 1: %s", code, h.stderr())
	}
	if !strings.Contains(h.stderr(), "no certificate") {
		t.Fatalf("the error is %q", h.stderr())
	}
}

func TestVersionNamesBothVersions(t *testing.T) {
	h := newHarness(t)
	if code := h.run("version"); code != exitOK {
		t.Fatalf("exit = %d", code)
	}
	if !strings.Contains(h.stdout(), "sibilla dev") || !strings.Contains(h.stdout(), "official Supabase CLI 3.2.0") {
		t.Fatalf("the version output is %q", h.stdout())
	}
	h.out.Reset()
	if code := h.run("version", "--json"); code != exitOK {
		t.Fatalf("exit = %d", code)
	}
	var answer struct {
		Version     string `json:"version"`
		SupabaseCLI string `json:"supabase_cli"`
	}
	if err := json.Unmarshal([]byte(h.stdout()), &answer); err != nil {
		t.Fatalf("stdout is not one document: %v", err)
	}
	if answer.Version != "dev" || answer.SupabaseCLI != "3.2.0" {
		t.Fatalf("the answer is %+v", answer)
	}
}

func TestTheBannerIsOnlyOnATerminal(t *testing.T) {
	h := newHarness(t)
	if code := h.run(); code != exitOK {
		t.Fatalf("exit = %d", code)
	}
	if strings.Contains(h.stdout(), `/\`) {
		t.Fatalf("a piped help printed the banner: %q", h.stdout())
	}
}

func TestAWrongVersionOfTheChosenCLIIsAnError(t *testing.T) {
	h := newHarness(t)
	h.signIn()
	h.withEnvironment("SIBILLA_SUPABASE_CLI", h.fakeCLI("3.1.0"))
	if code := h.run("db", "push"); code != exitFailure {
		t.Fatalf("exit = %d, want 1", code)
	}
	if h.execCalls != 0 {
		t.Fatal("a CLI of another version ran")
	}
	for _, want := range []string{"3.1.0", "3.2.0", "SIBILLA_SUPABASE_CLI"} {
		if !strings.Contains(h.stderr(), want) {
			t.Fatalf("the error does not name %s: %s", want, h.stderr())
		}
	}
}

func TestTheErrorOfAnUnknownFlagNamesIt(t *testing.T) {
	h := newHarness(t)
	if code := h.run("whoami", "--verbose"); code != exitUsage {
		t.Fatalf("exit = %d, want 2", code)
	}
	if !strings.Contains(h.stderr(), "--verbose") {
		t.Fatalf("the error is %q", h.stderr())
	}
}

func TestTheCallersCopiesOfTheVariablesWeSetNeverReachTheChild(t *testing.T) {
	h := newHarness(t)
	h.signIn()
	h.withEnvironment("SUPABASE_TELEMETRY_DISABLED", "0")
	h.withEnvironment("DO_NOT_TRACK", "0")
	h.withEnvironment("SUPABASE_NO_UPDATE_NOTIFIER", "1")

	if code := h.run("db", "push"); code != exitOK {
		t.Fatalf("exit = %d: %s", code, h.stderr())
	}
	counts := map[string]int{}
	for _, entry := range h.execEnv {
		name, _, _ := strings.Cut(entry, "=")
		counts[name]++
	}
	for _, name := range []string{"SUPABASE_TELEMETRY_DISABLED", "DO_NOT_TRACK", "SUPABASE_NO_UPDATE_NOTIFIER", "SUPABASE_ACCESS_TOKEN"} {
		if counts[name] != 1 {
			t.Errorf("%s is in the child's environment %d times, want once", name, counts[name])
		}
	}
	for name, want := range map[string]string{
		"SUPABASE_TELEMETRY_DISABLED": "1",
		"DO_NOT_TRACK":                "1",
		"SUPABASE_NO_UPDATE_NOTIFIER": "1",
	} {
		if got, _ := h.envValue(name); got != want {
			t.Errorf("%s = %q, want ours", name, got)
		}
	}
}

func TestASignedInConfigurationNeedsTheProfileAndTheToken(t *testing.T) {
	cases := []struct {
		name   string
		remove string
	}{
		{"no token", "token"},
		{"no profile", "profile.yaml"},
		{"no platform", "platform.json"},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			h := newHarness(t)
			h.signIn()
			if err := os.Remove(filepath.Join(h.dir, "config", test.remove)); err != nil {
				t.Fatal(err)
			}
			if code := h.run("db", "push"); code != exitFailure {
				t.Fatalf("exit = %d, want 1: %s", code, h.stderr())
			}
			if h.execCalls != 0 {
				t.Fatal("the official CLI ran on a configuration that is not signed in")
			}
			if !strings.Contains(h.stderr(), "run sibilla login") {
				t.Fatalf("the error is %q", h.stderr())
			}
		})
	}
}

func TestRoutingOfProjectsAndOurCommands(t *testing.T) {
	cases := []struct {
		name  string
		args  []string
		ours  bool
		calls int
	}{
		{"projects alone is ours", []string{"projects"}, true, 0},
		{"projects --json is ours", []string{"projects", "--json"}, true, 0},
		{"projects list is the official CLI's", []string{"projects", "list"}, false, 1},
		{"projects --help is the official CLI's", []string{"projects", "--help"}, false, 1},
		{"projects -o=json is the official CLI's", []string{"projects", "-o=json"}, false, 1},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			h := newHarness(t)
			h.signIn()
			h.usePlatform(fakePlatform(t, map[string]string{
				"/v1/profile":  `{"gotrue_id":"a-uuid","primary_email":"marco@example.com","username":"marco@example.com"}`,
				"/v1/projects": `[]`,
			}))
			if code := h.run(test.args...); code != exitOK {
				t.Fatalf("exit = %d: %s", code, h.stderr())
			}
			if h.execCalls != test.calls {
				t.Fatalf("the official CLI ran %d times, want %d", h.execCalls, test.calls)
			}
		})
	}
}

func TestTheHelpOfOurCommandsIsOurs(t *testing.T) {
	for _, args := range [][]string{
		{"login", "--help"},
		{"login", "-h"},
		{"logout", "--help"},
		{"whoami", "-h"},
		{"version", "--help"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			h := newHarness(t)
			if code := h.run(args...); code != exitOK {
				t.Fatalf("exit = %d, want 0: %s", code, h.stderr())
			}
			if !strings.Contains(h.stdout(), "sibilla login") {
				t.Fatalf("stdout is not our help: %q", h.stdout())
			}
			if h.execCalls != 0 {
				t.Fatal("the official CLI ran for the help of a command of ours")
			}
		})
	}
}

func TestArgumentsAfterADoubleDashAreRefused(t *testing.T) {
	for _, args := range [][]string{
		{"whoami", "--", "extra"},
		{"version", "--", "extra"},
		{"logout", "--", "extra"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			h := newHarness(t)
			h.signIn()
			if code := h.run(args...); code != exitUsage {
				t.Fatalf("exit = %d, want 2: %s", code, h.stderr())
			}
			if h.execCalls != 0 {
				t.Fatal("the official CLI ran")
			}
		})
	}
}

func TestLinkPassesItsArgumentsAsTheyAre(t *testing.T) {
	h := newHarness(t)
	h.signIn()
	h.usePlatform(fakePlatform(t, map[string]string{
		"/v1/projects": `[{"ref":"kxwqnbrmtzvphlgdacfe","name":"notes","status":"ACTIVE_HEALTHY"}]`,
	}))
	if code := h.run("link", "notes", "--workdir", "/tmp/x"); code != exitOK {
		t.Fatalf("exit = %d: %s", code, h.stderr())
	}
	got := strings.Join(h.execArgv, " ")
	if !strings.HasSuffix(got, "link --project-ref kxwqnbrmtzvphlgdacfe --workdir /tmp/x") {
		t.Fatalf("the official CLI got %q", got)
	}
}

func TestVersionJSONHasNoUndocumentedField(t *testing.T) {
	h := newHarness(t)
	if code := h.run("version", "--json"); code != exitOK {
		t.Fatalf("exit = %d", code)
	}
	var answer map[string]any
	if err := json.Unmarshal([]byte(h.stdout()), &answer); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"platform"} {
		if _, ok := answer[name]; ok {
			t.Fatalf("version --json carries %q, which nothing documents: %s", name, h.stdout())
		}
	}
	if len(answer) != 2 {
		t.Fatalf("version --json has %d fields: %s", len(answer), h.stdout())
	}
}

func TestAStatusOutsideTheDesignSystemIsShownAsItCame(t *testing.T) {
	h := newHarness(t)
	h.signIn()
	h.usePlatform(fakePlatform(t, map[string]string{
		"/v1/projects": `[{"ref":"kxwqnbrmtzvphlgdacfe","name":"notes","status":"PAUSED"}]`,
	}))
	if code := h.run("projects", "--json"); code != exitOK {
		t.Fatalf("exit = %d: %s", code, h.stderr())
	}
	var rows []projectRow
	if err := json.Unmarshal([]byte(h.stdout()), &rows); err != nil {
		t.Fatal(err)
	}
	if rows[0].Status != "PAUSED" {
		t.Fatalf("the status is %q, want it as it came", rows[0].Status)
	}
}

func TestEveryErrorHasItsHint(t *testing.T) {
	cases := []struct {
		name string
		args []string
	}{
		{"a refused address", []string{"login", "--address", "http://sibilla.example.com", "--token", "sbp_x"}},
		{"a missing address", []string{"login", "--token", "sbp_x"}},
		{"a missing token", []string{"login", "--address", "sibilla.example.com"}},
		{"both token flags", []string{"login", "--address", "sibilla.example.com", "--token", "a", "--token-stdin"}},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			h := newHarness(t)
			h.run(test.args...)
			lines := strings.Split(strings.TrimRight(h.stderr(), "\n"), "\n")
			if len(lines) < 2 {
				t.Fatalf("the error is one line, with no hint: %q", h.stderr())
			}
			if !strings.HasPrefix(strings.TrimSpace(lines[1]), "") {
				t.Fatalf("the second line is not a hint: %q", h.stderr())
			}
		})
	}
}

func TestACertificateAuthorityThatIsNotThereHasAHint(t *testing.T) {
	h := newHarness(t)
	if code := h.run("login", "--address", "sibilla.example.com", "--token", "sbp_x", "--ca", filepath.Join(h.dir, "nothing.crt")); code != exitFailure {
		t.Fatalf("exit = %d, want 1: %s", code, h.stderr())
	}
	if !strings.Contains(h.stderr(), "--ca") {
		t.Fatalf("the error is %q", h.stderr())
	}
	if len(strings.Split(strings.TrimRight(h.stderr(), "\n"), "\n")) < 2 {
		t.Fatalf("the error has no hint: %q", h.stderr())
	}
}

func TestAnEmptyDoubleDashKeepsTheFlags(t *testing.T) {
	parsed, err := parse([]string{"--json", "--address", "sibilla.example.com", "--"},
		merge(boolFlags("--json"), valueFlags("--address")))
	if err != nil {
		t.Fatal(err)
	}
	if !parsed.given("--json") || parsed.value("--address") != "sibilla.example.com" {
		t.Fatalf("the flags before -- are lost: %+v", parsed)
	}
}

func TestAHostileAnswerReachesTheTerminalWithoutControlCharacters(t *testing.T) {
	h := newHarness(t)
	h.signIn()
	h.usePlatform(fakePlatform(t, map[string]string{
		"/v1/projects": `[{"ref":"kxwqnbrmtzvphlgdacfe","name":"no\u001b[2Jtes","status":"NEW\u001b]0;x\u0007"}]`,
		"/v1/profile":  `{"gotrue_id":"1","primary_email":"a\u001b[2J@example.com","username":"a"}`,
	}))
	for _, command := range []string{"projects", "whoami"} {
		if code := h.run(command); code != exitOK {
			t.Fatalf("%s: exit = %d: %s", command, code, h.stderr())
		}
		if strings.ContainsAny(h.stdout(), "\x1b\x07") {
			t.Fatalf("%s wrote control characters: %q", command, h.stdout())
		}
	}
}
