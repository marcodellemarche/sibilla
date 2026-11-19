package engine

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"

	"sibilla/deploy"
)

// devConfig is the Config of the local environment: what scripts/env.sh does
// with deploy/dev/values-project.yaml.
func devConfig() Config {
	return Config{
		ProjectDomain:   "sibilla.localhost",
		PublicURLScheme: "http",
		PublicURLPort:   18000,
		IngressClass:    "traefik",
		SMTPHost:        "mailpit.sibilla-system.svc.cluster.local",
		SMTPPort:        25,
		SMTPSender:      "Sibilla dev",
	}
}

func testEngine(t *testing.T, config Config) *Engine {
	t.Helper()
	// The engine contacts no cluster for values, so the clients can be nil.
	return &Engine{config: config}
}

func TestValuesAreWhatTheChartExpects(t *testing.T) {
	const ref = "abcdefghijklmnopqrst"
	engine := testEngine(t, devConfig())

	got, err := engine.values(ref)
	if err != nil {
		t.Fatalf("values: %v", err)
	}

	// The dev values file is the same values with the ref substituted in, so
	// the two must be equal: that is what keeps the engine and the env scripts
	// from drifting apart.
	path := filepath.Join("..", "..", "deploy", "dev", "values-project.yaml")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	var want map[string]any
	if err := yaml.Unmarshal([]byte(strings.ReplaceAll(string(raw), "__NAME__", ref)), &want); err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}

	if !reflect.DeepEqual(got, want) {
		t.Errorf("rendered values differ from %s\ngot:  %#v\nwant: %#v", path, got, want)
	}
}

func TestValuesFollowTheRefAndTheConfig(t *testing.T) {
	const ref = "zyxwvutsrqponmlkjihg"
	config := Config{
		ProjectDomain:   "example.test",
		PublicURLScheme: "https",
		IngressClass:    "nginx",
		SMTPHost:        "smtp.example.test",
		SMTPPort:        2525,
		SMTPSender:      "Example",
	}

	values, err := testEngine(t, config).values(ref)
	if err != nil {
		t.Fatalf("values: %v", err)
	}

	checks := []struct {
		path string
		want any
	}{
		{"project.publicUrl", "https://" + ref + ".example.test"},
		{"ingress.className", "nginx"},
		{"ingress.host", ref + ".example.test"},
	}
	for _, check := range checks {
		if got := lookup(t, values, check.path); got != check.want {
			t.Errorf("%s = %v, want %v", check.path, got, check.want)
		}
	}

	auth := authConfig(t, values)
	for name, want := range map[string]string{
		"GOTRUE_SITE_URL":           "https://" + ref + ".example.test",
		"GOTRUE_URI_ALLOW_LIST":     "https://" + ref + ".example.test",
		"GOTRUE_SMTP_HOST":          "smtp.example.test",
		"GOTRUE_SMTP_PORT":          "2525",
		"GOTRUE_SMTP_SENDER_NAME":   "Example",
		"GOTRUE_SMTP_ADMIN_EMAIL":   "admin@example.test",
		"GOTRUE_MAILER_AUTOCONFIRM": "false",
	} {
		if got := auth[name]; got != want {
			t.Errorf("auth %s = %q, want %q", name, got, want)
		}
	}
}

func TestNamesFollowThePinnedChart(t *testing.T) {
	engine := &Engine{versions: deploy.Versions{ProjectChart: "supabase-project"}}
	const ref = "abcdefghijklmnopqrst"

	checks := []struct{ name, got, want string }{
		{"fullname", engine.fullname(ref), ref + "-supabase-project"},
		{"key secret", engine.keySecretName(ref), ref + "-supabase-project-jwt"},
		{"auth secret", engine.authSecretName(ref), ref + "-supabase-project-postgres-auth"},
		{"Project resource", engine.projectName(ref), ref + "-supabase-project"},
	}
	for _, check := range checks {
		if check.got != check.want {
			t.Errorf("%s = %q, want %q", check.name, check.got, check.want)
		}
	}
}

func TestPublicURLLeavesThePortOutWhenItIsZero(t *testing.T) {
	config := devConfig()
	config.PublicURLPort = 0
	if got := testEngine(t, config).PublicURL("abcdefghijklmnopqrst"); got != "http://abcdefghijklmnopqrst.sibilla.localhost" {
		t.Errorf("PublicURL = %q", got)
	}
}

func TestValidateRef(t *testing.T) {
	tests := []struct {
		ref  string
		ok   bool
		note string
	}{
		{"abcdefghijklmnopqrst", true, "20 lowercase letters"},
		{"aaaaaaaaaaaaaaaaaaaa", true, "repeats are fine"},
		{"abcdefghijklmnopqrs", false, "19 characters"},
		{"abcdefghijklmnopqrstu", false, "21 characters"},
		{"abcdefghijklmnopqrsT", false, "an uppercase letter"},
		{"abcdefghijklmnopqrs1", false, "a digit"},
		{"abcdefghijklmnopqr-t", false, "a hyphen"},
		{"", false, "empty"},
	}
	for _, test := range tests {
		err := ValidateRef(test.ref)
		switch {
		case test.ok && err != nil:
			t.Errorf("%s (%s): refused: %v", test.ref, test.note, err)
		case !test.ok && err == nil:
			t.Errorf("%s (%s): accepted", test.ref, test.note)
		}
	}
}

func TestNewRefIsValid(t *testing.T) {
	seen := make(map[string]bool)
	for range 50 {
		ref, err := NewRef()
		if err != nil {
			t.Fatalf("NewRef: %v", err)
		}
		if err := ValidateRef(ref); err != nil {
			t.Fatalf("NewRef returned %q: %v", ref, err)
		}
		seen[ref] = true
	}
	if len(seen) < 45 {
		t.Errorf("50 draws gave %d distinct refs", len(seen))
	}
}

// lookup reads a dotted path out of the parsed values.
func lookup(t *testing.T, values map[string]any, path string) any {
	t.Helper()
	var current any = values
	for _, part := range strings.Split(path, ".") {
		object, ok := current.(map[string]any)
		if !ok {
			t.Fatalf("%s: %q is not an object", path, part)
		}
		current, ok = object[part]
		if !ok {
			t.Fatalf("%s: %q is missing", path, part)
		}
	}
	return current
}

// authConfig turns auth.config, a list of name and value, into a map.
func authConfig(t *testing.T, values map[string]any) map[string]string {
	t.Helper()
	list, ok := lookup(t, values, "auth.config").([]any)
	if !ok {
		t.Fatal("auth.config is not a list")
	}
	config := make(map[string]string, len(list))
	for _, entry := range list {
		item, ok := entry.(map[string]any)
		if !ok {
			t.Fatalf("auth.config entry is %T, not an object", entry)
		}
		name, _ := item["name"].(string)
		value, _ := item["value"].(string)
		config[name] = value
	}
	return config
}
