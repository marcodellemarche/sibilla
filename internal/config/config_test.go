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
			if !strings.Contains(err.Error(), test.names) {
				t.Fatalf("ParseAddress(%q) says %q, which does not mention %q", test.given, err, test.names)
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
