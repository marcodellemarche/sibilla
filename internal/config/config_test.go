package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseAddressAppliesTheRules(t *testing.T) {
	good := []struct {
		given string
		want  string
	}{
		{"https://sibilla.example.com", "https://sibilla.example.com"},
		{"https://sibilla.example.com/", "https://sibilla.example.com"},
		{"sibilla.example.com", "https://sibilla.example.com"},
		{"Sibilla.Example.COM", "https://sibilla.example.com"},
		{"https://sibilla.localhost:18443", "https://sibilla.localhost:18443"},
		{"sibilla.localhost:18443", "https://sibilla.localhost:18443"},
		{"https://sibilla.example.com:8443/", "https://sibilla.example.com:8443"},
	}
	for _, test := range good {
		t.Run(test.given, func(t *testing.T) {
			address, err := ParseAddress(test.given)
			if err != nil {
				t.Fatalf("ParseAddress(%q): %v", test.given, err)
			}
			if address.String() != test.want {
				t.Fatalf("ParseAddress(%q) = %q, want %q", test.given, address.String(), test.want)
			}
		})
	}

	bad := []struct {
		given string
		names string
	}{
		{"", "empty"},
		{"   ", "empty"},
		{"http://sibilla.example.com", "https"},
		{"http://sibilla.example.com/", "https"},
		{"https://sibilla.example.com/console", "path"},
		{"https://sibilla.example.com/?a=b", "query"},
		{"https://sibilla.example.com/#top", "query"},
		{"https://user:pass@sibilla.example.com", "credentials"},
		{"https:///nothing", "host"},
		{"https://", "host"},
	}
	for _, test := range bad {
		t.Run("refused "+test.given, func(t *testing.T) {
			_, err := ParseAddress(test.given)
			if err == nil {
				t.Fatalf("ParseAddress(%q) was accepted", test.given)
			}
			var refused *AddressError
			if !errors.As(err, &refused) {
				t.Fatalf("ParseAddress(%q) = %T, want an AddressError", test.given, err)
			}
			if refused.Hint == "" {
				t.Fatalf("ParseAddress(%q) gives no hint", test.given)
			}
			both := refused.Message + " " + refused.Hint
			if !strings.Contains(both, test.names) {
				t.Fatalf("ParseAddress(%q) says %q, which does not mention %q", test.given, both, test.names)
			}
		})
	}
}

func TestAddressDerivesEveryHost(t *testing.T) {
	address, err := ParseAddress("https://sibilla.example.com")
	if err != nil {
		t.Fatalf("ParseAddress: %v", err)
	}
	checks := map[string]string{
		address.Host():         "sibilla.example.com",
		address.API():          "https://api.sibilla.example.com",
		address.Console():      "https://console.sibilla.example.com",
		address.Project("abc"): "https://abc.sibilla.example.com",
	}
	for got, want := range checks {
		if got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
	if !strings.HasSuffix(address.AccessTokens(), "/access-tokens") {
		t.Errorf("AccessTokens = %q", address.AccessTokens())
	}

	local, err := ParseAddress("https://sibilla.localhost:18443")
	if err != nil {
		t.Fatalf("ParseAddress: %v", err)
	}
	if got := local.API(); got != "https://api.sibilla.localhost:18443" {
		t.Errorf("API = %q", got)
	}
	if got := local.Project("abc"); got != "https://abc.sibilla.localhost:18443" {
		t.Errorf("Project = %q", got)
	}
}

func TestProfileForIsTheOfficialCLIsFile(t *testing.T) {
	address, err := ParseAddress("https://sibilla.localhost:18443")
	if err != nil {
		t.Fatalf("ParseAddress: %v", err)
	}
	got := string(ProfileFor(address).Bytes())
	want := "name: sibilla\n" +
		"api_url: https://api.sibilla.localhost:18443\n" +
		"dashboard_url: https://console.sibilla.localhost:18443\n" +
		"project_host: sibilla.localhost\n"
	if got != want {
		t.Fatalf("the profile is\n%q\nwant\n%q", got, want)
	}
}

func TestDirFollowsTheEnvironment(t *testing.T) {
	t.Setenv("SIBILLA_CONFIG_DIR", "/tmp/one")
	if got, _ := Dir(); got != "/tmp/one" {
		t.Fatalf("Dir() = %q, want SIBILLA_CONFIG_DIR", got)
	}
	t.Setenv("SIBILLA_CONFIG_DIR", "")
	t.Setenv("XDG_CONFIG_HOME", "/tmp/xdg")
	if got, _ := Dir(); got != filepath.Join("/tmp/xdg", "sibilla") {
		t.Fatalf("Dir() = %q, want XDG_CONFIG_HOME/sibilla", got)
	}
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("HOME", "/tmp/home")
	if got, _ := Dir(); got != filepath.Join("/tmp/home", ".config", "sibilla") {
		t.Fatalf("Dir() = %q, want ~/.config/sibilla", got)
	}
}

func TestSaveWritesPrivateFilesAndKeepsThemPrivate(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "sibilla")
	address, err := ParseAddress("https://sibilla.example.com")
	if err != nil {
		t.Fatalf("ParseAddress: %v", err)
	}
	platform := Platform{Address: address.String(), Email: "marco@example.com"}
	if err := Save(dir, platform, ProfileFor(address), "sbp_"+strings.Repeat("a", 40), testCA(t)); err != nil {
		t.Fatalf("Save: %v", err)
	}

	// A second save into a directory somebody widened puts the modes back.
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{platformFile, profileFile, tokenFile, caFile} {
		if err := os.Chmod(filepath.Join(dir, name), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := Save(dir, platform, ProfileFor(address), "sbp_"+strings.Repeat("a", 40), testCA(t)); err != nil {
		t.Fatalf("Save: %v", err)
	}

	info, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0o700 {
		t.Errorf("the directory is %o, want 700", got)
	}
	for _, name := range []string{platformFile, profileFile, tokenFile, caFile} {
		info, err := os.Stat(filepath.Join(dir, name))
		if err != nil {
			t.Fatalf("stat %s: %v", name, err)
		}
		if got := info.Mode().Perm(); got != 0o600 {
			t.Errorf("%s is %o, want 600", name, got)
		}
	}

	read, err := ReadPlatform(dir)
	if err != nil {
		t.Fatalf("ReadPlatform: %v", err)
	}
	if read != platform {
		t.Fatalf("ReadPlatform = %+v, want %+v", read, platform)
	}
	token, err := ReadToken(dir)
	if err != nil {
		t.Fatalf("ReadToken: %v", err)
	}
	if token != "sbp_"+strings.Repeat("a", 40) {
		t.Fatalf("ReadToken = %q", token)
	}
}

func TestSaveWithoutCAAfterOneRemovesTheCopy(t *testing.T) {
	dir := t.TempDir()
	address, err := ParseAddress("https://sibilla.example.com")
	if err != nil {
		t.Fatalf("ParseAddress: %v", err)
	}
	platform := Platform{Address: address.String(), Email: "marco@example.com"}
	if err := Save(dir, platform, ProfileFor(address), "sbp_x", testCA(t)); err != nil {
		t.Fatalf("Save: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, caFile)); err != nil {
		t.Fatalf("the certificate authority was not written: %v", err)
	}
	if err := Save(dir, platform, ProfileFor(address), "sbp_x", nil); err != nil {
		t.Fatalf("Save: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, caFile)); !os.IsNotExist(err) {
		t.Fatalf("the certificate authority of the earlier login is still there: %v", err)
	}
}

func TestSaveLeavesNoTemporaryFileBehind(t *testing.T) {
	dir := t.TempDir()
	address, err := ParseAddress("https://sibilla.example.com")
	if err != nil {
		t.Fatalf("ParseAddress: %v", err)
	}
	if err := Save(dir, Platform{Address: address.String(), Email: "a@b.c"}, ProfileFor(address), "sbp_x", nil); err != nil {
		t.Fatalf("Save: %v", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".") {
			t.Errorf("Save left %q behind", entry.Name())
		}
	}
	if len(entries) != 3 {
		t.Errorf("the directory holds %d files, want 3", len(entries))
	}
}

func TestClearRemovesTheDirectory(t *testing.T) {
	dir := t.TempDir()
	address, _ := ParseAddress("https://sibilla.example.com")
	if err := Save(dir, Platform{Address: address.String(), Email: "a@b.c"}, ProfileFor(address), "sbp_x", nil); err != nil {
		t.Fatalf("Save: %v", err)
	}
	if err := Clear(dir); err != nil {
		t.Fatalf("Clear: %v", err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("the directory is still there: %v", err)
	}
	if err := Clear(dir); err != nil {
		t.Fatalf("Clear on a directory that is not there: %v", err)
	}
}

func TestReadPlatformSaysNotSignedIn(t *testing.T) {
	if _, err := ReadPlatform(t.TempDir()); err != ErrNotSignedIn {
		t.Fatalf("ReadPlatform = %v, want ErrNotSignedIn", err)
	}
	if _, err := ReadToken(t.TempDir()); err != ErrNotSignedIn {
		t.Fatalf("ReadToken = %v, want ErrNotSignedIn", err)
	}
}

func TestCertificatesIn(t *testing.T) {
	if !CertificatesIn(testCA(t)) {
		t.Error("a real certificate is not recognised")
	}
	if CertificatesIn([]byte("not a certificate\n")) {
		t.Error("a file that holds no certificate is accepted")
	}
	if CertificatesIn(nil) {
		t.Error("an empty file is accepted")
	}
}

// asError is errors.As for the error type the commands print.
func asError(err error, into **Error) bool {
	return errors.As(err, into)
}

func TestClearLeavesAForeignFileAndItsDirectory(t *testing.T) {
	dir := t.TempDir()
	address, _ := ParseAddress("https://sibilla.example.com")
	if err := Save(dir, Platform{Address: address.String(), Email: "a@b.c"}, ProfileFor(address), "sbp_x", nil); err != nil {
		t.Fatalf("Save: %v", err)
	}
	foreign := filepath.Join(dir, "notes.txt")
	if err := os.WriteFile(foreign, []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	// A temporary file of a run that died mid-write.
	leftover := filepath.Join(dir, ".token.123")
	if err := os.WriteFile(leftover, []byte("half"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := Clear(dir); err != nil {
		t.Fatalf("Clear: %v", err)
	}
	if _, err := os.Stat(dir); err != nil {
		t.Fatalf("Clear removed a directory that still holds a foreign file: %v", err)
	}
	if _, err := os.Stat(foreign); err != nil {
		t.Fatalf("Clear removed a file of somebody else: %v", err)
	}
	for _, name := range []string{platformFile, profileFile, tokenFile, caFile} {
		if _, err := os.Stat(filepath.Join(dir, name)); !os.IsNotExist(err) {
			t.Errorf("Clear left %s behind", name)
		}
	}
	if _, err := os.Stat(leftover); !os.IsNotExist(err) {
		t.Error("Clear left our own temporary file behind")
	}

	// A directory only we wrote goes, the way logout wants.
	empty := t.TempDir()
	if err := Save(empty, Platform{Address: address.String(), Email: "a@b.c"}, ProfileFor(address), "sbp_x", nil); err != nil {
		t.Fatalf("Save: %v", err)
	}
	if err := Clear(empty); err != nil {
		t.Fatalf("Clear: %v", err)
	}
	if _, err := os.Stat(empty); !os.IsNotExist(err) {
		t.Fatal("Clear left a directory that only held our files")
	}
}

func TestSaveRemovesTheJoinedCertificateOfAnEarlierLogin(t *testing.T) {
	dir := t.TempDir()
	address, _ := ParseAddress("https://sibilla.example.com")
	platform := Platform{Address: address.String(), Email: "a@b.c"}
	if err := Save(dir, platform, ProfileFor(address), "sbp_x", testCA(t)); err != nil {
		t.Fatalf("Save: %v", err)
	}
	combined, err := SaveCombined(dir, filepath.Join(dir, caFile), filepath.Join(dir, caFile))
	if err != nil {
		t.Fatalf("SaveCombined: %v", err)
	}
	if _, err := os.Stat(combined); err != nil {
		t.Fatalf("SaveCombined wrote no file: %v", err)
	}
	if err := Save(dir, platform, ProfileFor(address), "sbp_x", testCA(t)); err != nil {
		t.Fatalf("Save: %v", err)
	}
	if _, err := os.Stat(combined); !os.IsNotExist(err) {
		t.Fatal("a login left the joined certificate of the login before it")
	}
}

func TestSaveLeavesNoTokenWhenItDiesHalfway(t *testing.T) {
	dir := t.TempDir()
	address, _ := ParseAddress("https://sibilla.example.com")
	platform := Platform{Address: address.String(), Email: "a@b.c"}
	if err := Save(dir, platform, ProfileFor(address), "sbp_old", nil); err != nil {
		t.Fatalf("Save: %v", err)
	}
	// A directory where the profile belongs makes the rename fail, after the
	// token of the earlier login is already gone.
	if err := os.Remove(filepath.Join(dir, profileFile)); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, profileFile), 0o700); err != nil {
		t.Fatal(err)
	}

	if err := Save(dir, Platform{Address: "https://other.example.com", Email: "b@c.d"}, ProfileFor(address), "sbp_new", nil); err == nil {
		t.Fatal("Save wrote where the profile cannot go")
	}
	if _, err := os.Stat(filepath.Join(dir, tokenFile)); !os.IsNotExist(err) {
		t.Fatal("a login that failed left the token of the login before it")
	}
}

func TestParseAddressRefusesAnythingButADNSName(t *testing.T) {
	bad := []struct {
		given string
		names string
	}{
		{"https://*x", "letters, digits and hyphens"},
		{"https://'x", "letters, digits and hyphens"},
		{"https://%41b", "not a valid address"},
		{"https://[::1]", "IP address"},
		{"https://127.0.0.1", "IP address"},
		{"https://10.0.0.1:8443", "IP address"},
		{"https://si_billa.example.com", "letters, digits and hyphens"},
		{"https://sibilla..example.com", "empty label"},
		{"https://-sibilla.example.com", "starts or ends with a hyphen"},
		{"https://sibilla-.example.com", "starts or ends with a hyphen"},
		{"https://sibilla.example.com:0", "port between 1 and 65535"},
		{"https://sibilla.example.com:70000", "port between 1 and 65535"},
		{"https://" + strings.Repeat("a", 64) + ".example.com", "63 characters"},
		{"https://" + strings.Repeat(strings.Repeat("a", 63)+".", 5) + "com", "253 characters"},
	}
	for _, test := range bad {
		t.Run("refused "+test.given, func(t *testing.T) {
			_, err := ParseAddress(test.given)
			if err == nil {
				t.Fatalf("ParseAddress(%q) was accepted", test.given)
			}
			var refused *AddressError
			if !errors.As(err, &refused) {
				t.Fatalf("ParseAddress(%q) = %T, want an AddressError", test.given, err)
			}
			if refused.Hint == "" {
				t.Fatalf("ParseAddress(%q) gives no hint", test.given)
			}
			both := refused.Message + " " + refused.Hint
			if !strings.Contains(both, test.names) {
				t.Fatalf("ParseAddress(%q) says %q, which does not mention %q", test.given, both, test.names)
			}
		})
	}

	good := []string{
		"https://sibilla.example.com",
		"https://api.sibilla.example.com",
		"https://sibilla-2.example.com",
		"https://sibilla.localhost:18443",
		"https://sibilla.example.com:1",
		"https://sibilla.example.com:65535",
		"https://x.y",
	}
	for _, given := range good {
		if _, err := ParseAddress(given); err != nil {
			t.Errorf("ParseAddress(%q): %v", given, err)
		}
	}
}

func TestErrorsNameTheHostThatWasAsked(t *testing.T) {
	address, _ := ParseAddress("https://sibilla.localhost:18443")
	if got := address.APIHost(); got != "api.sibilla.localhost:18443" {
		t.Fatalf("APIHost = %q", got)
	}
}
