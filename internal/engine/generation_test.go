package engine

// The digest of what the engine renders a project from: each of its four
// inputs changes it, and none of them changes what it renders on its own.

import (
	"strings"
	"testing"

	"sibilla/deploy"
)

func digestOf(t *testing.T, config Config, versions deploy.Versions) string {
	t.Helper()
	return (&Engine{config: config, versions: versions}).PlatformDigest()
}

func TestPlatformDigestFollowsItsFourInputs(t *testing.T) {
	versions, err := deploy.Load()
	if err != nil {
		t.Fatalf("deploy.Load: %v", err)
	}
	base := digestOf(t, Config{}, versions)

	cases := []struct {
		name     string
		versions func(deploy.Versions) deploy.Versions
	}{
		{"the chart checksum", func(v deploy.Versions) deploy.Versions {
			v.ProjectChartSHA256 = strings.Repeat("a", 64)
			return v
		}},
		{"the edge runtime pin", func(v deploy.Versions) deploy.Versions {
			v.EdgeRuntimeImage = "supabase/edge-runtime:v9.9.9"
			return v
		}},
	}
	for _, c := range cases {
		if got := digestOf(t, Config{}, c.versions(versions)); got == base {
			t.Errorf("the digest did not change with %s", c.name)
		}
	}

	// The values template and the functions main service are compiled into the
	// binary, so the test changes the file the digest reads.
	original := valuesTemplate
	valuesTemplate = original + "\n# a change\n"
	changed := digestOf(t, Config{}, versions)
	valuesTemplate = original
	if changed == base {
		t.Error("the digest did not change with the values template")
	}

	originalService := functionsMainService
	functionsMainService = originalService + "\n// a change\n"
	changed = digestOf(t, Config{}, versions)
	functionsMainService = originalService
	if changed == base {
		t.Error("the digest did not change with the functions main service")
	}

	// And it is stable: the same parts give the same digest, so an API that
	// restarts with the same image moves nothing.
	if again := digestOf(t, Config{}, versions); again != base {
		t.Errorf("the same inputs gave %q and then %q", base, again)
	}
}

// The digest is of what is rendered, not of the project: a project's domain,
// its mail settings or its address do not move every project's functions.
func TestPlatformDigestIgnoresTheProject(t *testing.T) {
	versions, err := deploy.Load()
	if err != nil {
		t.Fatalf("deploy.Load: %v", err)
	}
	one := digestOf(t, Config{ProjectDomain: "one.example", SMTPHost: "smtp.one.example"}, versions)
	other := digestOf(t, Config{ProjectDomain: "two.example", SMTPHost: "smtp.two.example"}, versions)
	if one != other {
		t.Errorf("the digest follows the platform's own settings: %q and %q", one, other)
	}
}

// The generation is the API image plus the digest, so two APIs of the same
// image that render projects differently are two generations.
func TestPlatformGenerationCarriesTheImage(t *testing.T) {
	versions, err := deploy.Load()
	if err != nil {
		t.Fatalf("deploy.Load: %v", err)
	}
	one := (&Engine{config: Config{APIImage: "sibilla.local/sibilla-api:one"}, versions: versions}).PlatformGeneration()
	other := (&Engine{config: Config{APIImage: "sibilla.local/sibilla-api:two"}, versions: versions}).PlatformGeneration()
	if one == other {
		t.Errorf("two images gave the same generation %q", one)
	}
	if !strings.HasPrefix(one, "sibilla.local/sibilla-api:one@sha256:") {
		t.Errorf("the generation %q does not start with the image", one)
	}
}
