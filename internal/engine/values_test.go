package engine

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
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
		PublicURLScheme: "https",
		PublicURLPort:   18443,
		IngressClass:    "traefik",
		TLSIssuer:       "sibilla-local-ca",
		SMTPHost:        "mailpit.sibilla-system.svc.cluster.local",
		SMTPPort:        25,
		SMTPSender:      "Sibilla dev",
		APIImage:        "k3d-sibilla-dev-registry:12345/sibilla-api:dev",
		APIURL:          "http://sibilla-api.sibilla-system.svc",
	}
}

func testEngine(t *testing.T, config Config) *Engine {
	t.Helper()
	// The engine contacts no cluster for values, so the clients can be nil.
	// The versions are the real pins, because the dev values file names the
	// runtime image the way versions.env does.
	versions, err := deploy.Load()
	if err != nil {
		t.Fatalf("load the pinned versions: %v", err)
	}
	return &Engine{config: config, versions: versions}
}

// testAuthSettings are the settings a project created without any gets: its
// own URL for both.
func testAuthSettings(ref string) AuthSettings {
	url := "https://" + ref + ".sibilla.localhost:18443"
	return AuthSettings{SiteURL: url, URIAllowList: url}
}

// ownURLSettings are the settings of a project whose owner set nothing: its
// public URL, which is what a project created today gets.
func ownURLSettings(t *testing.T, config Config, ref string) AuthSettings {
	t.Helper()
	url := testEngine(t, config).PublicURL(ref)
	return AuthSettings{SiteURL: url, URIAllowList: url}
}

func TestValuesAreWhatTheChartExpects(t *testing.T) {
	const ref = "abcdefghijklmnopqrst"
	engine := testEngine(t, devConfig())

	got, err := engine.values(ref, 1, testAuthSettings(ref))
	if err != nil {
		t.Fatalf("values: %v", err)
	}

	// The dev values file is the same values with the ref substituted in, so
	// the two must be equal: that is what keeps the engine and the env scripts
	// from drifting apart. testVersions is the real pin set, so a change to
	// this test follows a change to versions.env.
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

	values, err := testEngine(t, config).values(ref, 1, ownURLSettings(t, config, ref))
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
	// No issuer: the ingress's default certificate serves the project, so the
	// Ingress asks cert-manager for nothing.
	ingress := values["ingress"].(map[string]any)
	for _, key := range []string{"annotations", "tls"} {
		if _, ok := ingress[key]; ok {
			t.Errorf("ingress.%s is set without a TLS issuer: %v", key, ingress[key])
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

// The auth URL settings come from a project's owner, so a quote, a newline, a
// template's own braces or a YAML tag in one must not change the document.
func TestValuesSurviveHostileAuthSettings(t *testing.T) {
	const ref = "abcdefghijklmnopqrst"
	hostile := []string{
		`https://app.example.test/"quoted"`,
		"https://app.example.test/\n  injected: true",
		"{{ .PublicURL }}",
		"https://app.example.test/{{- if .TLSIssuer}}x{{- end}}",
		"!!python/object:os.system",
		"https://app.example.test/\ttab",
		"https://app.example.test/\\backslash",
		"https://app.example.test/#fragment,https://other.example.test/**",
		"line one\nline two",
	}
	for _, value := range hostile {
		t.Run(value, func(t *testing.T) {
			engine := testEngine(t, devConfig())
			values, err := engine.values(ref, 1, AuthSettings{SiteURL: value, URIAllowList: value})
			if err != nil {
				t.Fatalf("values of %q: %v", value, err)
			}

			// The value arrives whole and the document keeps its shape.
			auth := authConfig(t, values)
			if got := auth["GOTRUE_SITE_URL"]; got != value {
				t.Errorf("GOTRUE_SITE_URL = %q, want %q", got, value)
			}
			if got := auth["GOTRUE_URI_ALLOW_LIST"]; got != value {
				t.Errorf("GOTRUE_URI_ALLOW_LIST = %q, want %q", got, value)
			}
			if got := lookup(t, values, "project.publicUrl"); got != engine.PublicURL(ref) {
				t.Errorf("project.publicUrl = %v, want %q: a setting changed another value", got, engine.PublicURL(ref))
			}
			if got := lookup(t, values, "ingress.host"); got != ref+".sibilla.localhost" {
				t.Errorf("ingress.host = %v: a setting changed another value", got)
			}
			if _, ok := values["injected"]; ok {
				t.Errorf("a setting added a top-level key: %#v", values["injected"])
			}
		})
	}
}

// An empty value renders as one, rather than a panic: the API is what refuses
// an empty site_url.
func TestValuesRenderAnEmptySiteURL(t *testing.T) {
	const ref = "abcdefghijklmnopqrst"
	values, err := testEngine(t, devConfig()).values(ref, 1, AuthSettings{SiteURL: "", URIAllowList: ""})
	if err != nil {
		t.Fatalf("values: %v", err)
	}
	if got := authConfig(t, values)["GOTRUE_SITE_URL"]; got != "" {
		t.Errorf("GOTRUE_SITE_URL = %q, want the empty value the caller passed", got)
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
	if got := testEngine(t, config).PublicURL("abcdefghijklmnopqrst"); got != "https://abcdefghijklmnopqrst.sibilla.localhost" {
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

// The singleDatabase overlay is what turns TLS on: without it the router has
// nothing to route by, so the keys it relies on are checked by name.
func TestValuesTurnOnPostgresTls(t *testing.T) {
	const ref = "abcdefghijklmnopqrst"
	values, err := testEngine(t, devConfig()).values(ref, 1, testAuthSettings(ref))
	if err != nil {
		t.Fatalf("values: %v", err)
	}

	if got := lookup(t, values, "singleDatabase.pod.spec.securityContext.fsGroup"); got != float64(101) && got != 101 {
		t.Errorf("fsGroup = %v, want 101 (the postgres group of the pinned image)", got)
	}

	containers, ok := lookup(t, values, "singleDatabase.pod.spec.containers").([]any)
	if !ok || len(containers) != 1 {
		t.Fatalf("containers = %#v, want one entry for postgres", containers)
	}
	postgres, ok := containers[0].(map[string]any)
	if !ok || postgres["name"] != "postgres" {
		t.Fatalf("the container is %#v, want name postgres", containers[0])
	}

	// args has no merge key in the Pod spec, so this list replaces the
	// operator's: everything it sets has to be repeated here.
	args, ok := postgres["args"].([]any)
	if !ok {
		t.Fatalf("args = %#v, want a list", postgres["args"])
	}
	joined := make([]string, 0, len(args))
	for _, arg := range args {
		joined = append(joined, fmt.Sprint(arg))
	}
	for _, want := range []string{
		"config_file=/etc/postgresql/postgresql.conf",
		"log_min_messages=fatal",
		"ssl=on",
		"ssl_cert_file=/etc/postgresql-tls/tls.crt",
		"ssl_key_file=/etc/postgresql-tls/tls.key",
	} {
		if !slices.Contains(joined, want) {
			t.Errorf("args %v has no %q", joined, want)
		}
	}

	mounts, ok := postgres["volumeMounts"].([]any)
	if !ok || len(mounts) != 1 {
		t.Fatalf("volumeMounts = %#v, want the one certificate mount", postgres["volumeMounts"])
	}
	mount := mounts[0].(map[string]any)
	if mount["name"] != "postgres-tls" || mount["mountPath"] != "/etc/postgresql-tls" {
		t.Errorf("the mount is %#v, want postgres-tls at /etc/postgresql-tls", mount)
	}

	volumes, ok := lookup(t, values, "singleDatabase.pod.spec.volumes").([]any)
	if !ok || len(volumes) != 1 {
		t.Fatalf("volumes = %#v, want the one certificate volume", volumes)
	}
	volume := volumes[0].(map[string]any)
	if volume["name"] != "postgres-tls" {
		t.Errorf("the volume is %#v, want postgres-tls", volume)
	}
	secret, ok := volume["secret"].(map[string]any)
	if !ok {
		t.Fatalf("the volume source is %#v, want a secret", volume["secret"])
	}
	if want := ref + "-supabase-project-postgres-tls"; secret["secretName"] != want {
		t.Errorf("secretName = %v, want %q", secret["secretName"], want)
	}
	// Postgres loads a root-owned key only at 0640 or less; a Secret volume is
	// owned by root.
	if secret["defaultMode"] != float64(0o640) && secret["defaultMode"] != 0o640 {
		t.Errorf("defaultMode = %v, want 0640", secret["defaultMode"])
	}
}

// TestValuesServeDeployedFunctions checks what the Edge Runtime overlay has to
// carry: the pinned image, the flags the operator's arg list replaces, and the
// two containers the design asks for.
func TestValuesServeDeployedFunctions(t *testing.T) {
	const ref = "abcdefghijklmnopqrst"
	values, err := testEngine(t, devConfig()).values(ref, 1, testAuthSettings(ref))
	if err != nil {
		t.Fatalf("values: %v", err)
	}

	if got := lookup(t, values, "edgeRuntime.enable"); got != true {
		t.Errorf("edgeRuntime.enable = %v, want true", got)
	}

	versions, err := deploy.Load()
	if err != nil {
		t.Fatalf("load the pinned versions: %v", err)
	}

	containers := lookup(t, values, "edgeRuntime.pod.spec.containers").([]any)
	if len(containers) != 2 {
		t.Fatalf("edgeRuntime containers = %#v, want the runtime and the sidecar", containers)
	}
	runtime, _ := containers[0].(map[string]any)
	if runtime["name"] != "edge-runtime" {
		t.Fatalf("the first container is %#v, want edge-runtime", containers[0])
	}
	if runtime["image"] != versions.EdgeRuntimeImage {
		t.Errorf("the runtime image is %v, want the pin %s", runtime["image"], versions.EdgeRuntimeImage)
	}
	// The args list replaces the operator's, so the flags the runtime needs
	// are repeated with only --main-service pointing at our ConfigMap.
	args := strings.Join(toStrings(t, runtime["args"]), " ")
	for _, want := range []string{
		"start",
		"--user-worker-request-idle-timeout",
		"150000",
		"--main-service",
		"/home/deno/functions/main",
	} {
		if !strings.Contains(args, want) {
			t.Errorf("the runtime args %q has no %q", args, want)
		}
	}

	sidecar, _ := containers[1].(map[string]any)
	if sidecar["name"] != "functions-sync" {
		t.Fatalf("the second container is %#v, want functions-sync", containers[1])
	}
	if sidecar["image"] != "k3d-sibilla-dev-registry:12345/sibilla-api:dev" {
		t.Errorf("the sidecar image is %v, want the API's own", sidecar["image"])
	}

	volumes := lookup(t, values, "edgeRuntime.pod.spec.volumes").([]any)
	names := make([]string, 0, len(volumes))
	for _, volume := range volumes {
		names = append(names, volume.(map[string]any)["name"].(string))
	}
	for _, want := range []string{"functions-data", "functions-main"} {
		if !slices.Contains(names, want) {
			t.Errorf("the volumes %v have no %q", names, want)
		}
	}
}

// toStrings flattens a list of scalars.
func toStrings(t *testing.T, list any) []string {
	t.Helper()
	items, ok := list.([]any)
	if !ok {
		t.Fatalf("%v is not a list", list)
	}
	out := make([]string, 0, len(items))
	for _, item := range items {
		out = append(out, fmt.Sprint(item))
	}
	return out
}
