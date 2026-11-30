package backup

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRetentionKeepsWhatARestoreToTheCutoffNeeds(t *testing.T) {
	daily := []BaseBackup{
		{Name: "base_000000010000000000000003", StartTime: at("2026-11-01T03:00:00Z"), FinishTime: at("2026-11-01T03:05:00Z")},
		{Name: "base_000000010000000000000009", StartTime: at("2026-11-08T03:00:00Z"), FinishTime: at("2026-11-08T03:05:00Z")},
		{Name: "base_000000010000000000000010", StartTime: at("2026-11-15T03:00:00Z"), FinishTime: at("2026-11-15T03:05:00Z")},
		{Name: "base_000000010000000000000020", StartTime: at("2026-11-22T03:00:00Z"), FinishTime: at("2026-11-22T03:05:00Z")},
	}
	before, ok := RetentionTarget(daily, RetentionCutoff(at("2026-11-30T12:00:00Z")))
	if !ok || !before.Equal(at("2026-11-15T03:00:00Z")) {
		t.Fatalf("target %s, %v: the backup a restore to 2026-11-16T12:00:00Z starts from stays", before, ok)
	}

	// A sidecar whose backups stopped weeks ago keeps the newest it has.
	stale := daily[:2]
	before, ok = RetentionTarget(stale, RetentionCutoff(at("2026-12-30T12:00:00Z")))
	if !ok || !before.Equal(stale[1].StartTime) {
		t.Fatalf("target %s, %v: the newest base backup stays", before, ok)
	}

	if _, ok := RetentionTarget(daily[3:], RetentionCutoff(at("2026-11-30T12:00:00Z"))); ok {
		t.Fatalf("nothing is older than the cutoff, yet something goes")
	}
	if _, ok := RetentionTarget(nil, at("2026-11-30T12:00:00Z")); ok {
		t.Fatalf("no backups, yet something goes")
	}
	subsecond := []BaseBackup{{StartTime: at("2026-11-01T03:00:00.700Z"), FinishTime: at("2026-11-01T03:05:00Z")}}
	if before, _ := RetentionTarget(subsecond, at("2026-11-20T00:00:00Z")); !before.Equal(at("2026-11-01T03:00:00Z")) {
		t.Fatalf("target %s: wal-g takes whole seconds, and the second rounds down so the backup stays", before)
	}
}

func TestANewTimelineWantsAFullBackup(t *testing.T) {
	if !OnTimeline(backups, 1) {
		t.Fatalf("the newest backup is on timeline 1")
	}
	if OnTimeline(backups, 2) {
		t.Fatalf("a restored database on timeline 2 has no base backup of its own yet")
	}
	if OnTimeline(nil, 1) {
		t.Fatalf("no backup is on no timeline")
	}
}

func TestAStatusWithoutKeysGetsToOK(t *testing.T) {
	now := at("2026-11-28T12:00:00Z")
	platform := Status{
		StartedAt:   at("2026-11-27T00:00:00Z"),
		WithoutKeys: true,
		WAL:         WALStatus{LastPushed: "000000010000000000000008", ClosedAt: timePointer("2026-11-28T11:59:30Z")},
		BaseBackups: BackupStatus{Count: 1, NewestAt: timePointer("2026-11-28T03:00:00Z"), OldestAt: timePointer("2026-11-28T03:00:00Z")},
	}
	if got := platform.Evaluate(now); got.State != StateOK {
		t.Fatalf("the platform's sidecar uploads no keys and is ok: %+v", got)
	}
	platform.WithoutKeys = false
	if got := platform.Evaluate(now); got.State != StateStarting {
		t.Fatalf("a project's sidecar waits for its keys: %+v", got)
	}
}

func TestPlatformArchives(t *testing.T) {
	listed := []byte("type size last modified name\n" +
		"dir 0 0001-01-01 00:00:00 +0000 UTC 7713986244622254123/\n" +
		"obj 12 2026-11-30 10:00:00.000 +0000 UTC stray\n" +
		"dir 0 0001-01-01 00:00:00 +0000 UTC 7400000000000000001/\n")
	archives := ParseFolders(listed)
	if len(archives) != 2 || archives[0] != "7400000000000000001" || archives[1] != "7713986244622254123" {
		t.Fatalf("folders %v", archives)
	}
	if path := PlatformArchivePath("/example.com/", archives[0]); path != "example.com/platform/archive/7400000000000000001" {
		t.Fatalf("path %s", path)
	}

	if source, refusal := ChooseArchive(archives[:1], "", archives[0]); source != archives[0] || refusal != "" {
		t.Fatalf("the only archive: %q, %q", source, refusal)
	}
	if source, refusal := ChooseArchive(archives, archives[1], archives[0]); source != archives[1] || refusal != "" {
		t.Fatalf("the archive named: %q, %q", source, refusal)
	}
	_, refusal := ChooseArchive(archives, "", archives[0])
	if !strings.Contains(refusal, "7400000000000000001 (the database running now), 7713986244622254123") || !strings.Contains(refusal, "--restore-from") {
		t.Fatalf("two archives and no choice: %q", refusal)
	}
	if _, refusal := ChooseArchive(archives, "1", ""); !strings.Contains(refusal, "no archive of the database 1") {
		t.Fatalf("an archive that is not there: %q", refusal)
	}
	if _, refusal := ChooseArchive(nil, "", ""); refusal == "" {
		t.Fatalf("no archive at all is a refusal")
	}
}

func TestThePlatformEnvironmentConnectsAsItsSuperuser(t *testing.T) {
	env := Settings{Bucket: "b", Endpoint: "https://s3.example.test"}.PlatformEnv("p/platform/archive/1")
	var user string
	for _, value := range env {
		if name, set, ok := strings.Cut(value, "="); ok && name == "PGUSER" {
			user = set
		}
	}
	if user != PlatformUser {
		t.Fatalf("the last PGUSER is %q", user)
	}
}

func TestTheClaimOnAPrefix(t *testing.T) {
	cases := []struct {
		name                   string
		recorded               string
		dumps, fresh, takeOver bool
		write                  bool
		refused                bool
	}{
		{name: "an empty prefix", fresh: true, write: true},
		{name: "its own id", recorded: "mine", dumps: true, fresh: true},
		{name: "another id", recorded: "other", dumps: true, refused: true},
		{name: "another id on a new install", recorded: "other", dumps: true, fresh: true, refused: true},
		{name: "another id, taken over", recorded: "other", dumps: true, fresh: true, takeOver: true, write: true},
		{name: "dumps of an install without an id, on a new install", dumps: true, fresh: true, refused: true},
		{name: "dumps of an install without an id, taken over", dumps: true, fresh: true, takeOver: true, write: true},
		{name: "its own dumps from before ids, on an upgrade", dumps: true, write: true},
	}
	for _, c := range cases {
		claim := DecideClaim("mine", c.recorded, c.dumps, c.fresh, c.takeOver)
		if claim.Write != c.write || (claim.Refusal != "") != c.refused {
			t.Errorf("%s: %+v", c.name, claim)
		}
		if c.refused && !strings.Contains(claim.Refusal, "--backup-take-over") {
			t.Errorf("%s: the refusal does not say the way out: %q", c.name, claim.Refusal)
		}
	}
}

func TestClaimPrefixWritesTheIDNextToTheDumps(t *testing.T) {
	ctx := context.Background()
	walg := fakeWALG(t)
	claim, err := ClaimPrefix(ctx, walg, "first", true, false)
	if err != nil || !claim.Write || claim.Refusal != "" {
		t.Fatalf("an empty prefix: %+v, %v", claim, err)
	}
	stored, err := walg.Run(ctx, time.Minute, nil, nil, "st", "cat", InstallIDObject)
	if err != nil || strings.TrimSpace(string(stored.Stdout)) != "first" {
		t.Fatalf("the bucket holds %q, %v", stored.Stdout, err)
	}
	if claim, err := ClaimPrefix(ctx, walg, "first", false, false); err != nil || claim.Write || claim.Refusal != "" {
		t.Fatalf("its own prefix again: %+v, %v", claim, err)
	}
	if claim, err := ClaimPrefix(ctx, walg, "second", true, false); err != nil || claim.Refusal == "" || claim.Recorded != "first" {
		t.Fatalf("another install's prefix: %+v, %v", claim, err)
	}
	if claim, err := ClaimPrefix(ctx, walg, "second", true, true); err != nil || !claim.Write {
		t.Fatalf("taken over: %+v, %v", claim, err)
	}
	if stored, _ := walg.Run(ctx, time.Minute, nil, nil, "st", "cat", InstallIDObject); strings.TrimSpace(string(stored.Stdout)) != "second" {
		t.Fatalf("after the take-over the bucket holds %q", stored.Stdout)
	}
}

func TestSwapRestored(t *testing.T) {
	root := t.TempDir()
	write := func(path, content string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(filepath.Join(root, path)), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, path), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	read := func(path string) string {
		data, err := os.ReadFile(filepath.Join(root, path))
		if err != nil {
			return ""
		}
		return string(data)
	}
	write("data/PG_VERSION", "running")
	write("wal-spool/000000010000000000000009", "the running database's")
	write("data.before-restore/PG_VERSION", "an older restore's")
	write("restoring-data/PG_VERSION", "restored")
	write("restoring-wal-spool/00000002.history", "the new timeline")

	if swapped, err := SwapRestored(root); err != nil || swapped {
		t.Fatalf("no marker, no swap: %v, %v", swapped, err)
	}
	if read("data/PG_VERSION") != "running" {
		t.Fatalf("an unfinished restore moved the data")
	}

	if err := MarkRestored(root); err != nil {
		t.Fatal(err)
	}
	if swapped, err := SwapRestored(root); err != nil || !swapped {
		t.Fatalf("swap: %v, %v", swapped, err)
	}
	if read("data/PG_VERSION") != "restored" || read("data.before-restore/PG_VERSION") != "running" {
		t.Fatalf("data %q, kept %q", read("data/PG_VERSION"), read("data.before-restore/PG_VERSION"))
	}
	if read("wal-spool/00000002.history") != "the new timeline" ||
		read("wal-spool.before-restore/000000010000000000000009") != "the running database's" {
		t.Fatalf("the spools did not swap")
	}
	if _, err := os.Stat(filepath.Join(root, RestoredMarker)); !os.IsNotExist(err) {
		t.Fatalf("the marker is still there: %v", err)
	}
	if swapped, err := SwapRestored(root); err != nil || swapped || read("data/PG_VERSION") != "restored" {
		t.Fatalf("a second start swapped again: %v, %v", swapped, err)
	}
}

// A start cut after the data moved finishes with the spool, and leaves the data.
func TestSwapRestoredFinishesACutSwap(t *testing.T) {
	root := t.TempDir()
	for path, content := range map[string]string{
		"data/PG_VERSION":                      "restored",
		"data.before-restore/PG_VERSION":       "running",
		"wal-spool/000000010000000000000009":   "the running database's",
		"restoring-wal-spool/00000002.history": "the new timeline",
	} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(root, path)), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, path), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := MarkRestored(root); err != nil {
		t.Fatal(err)
	}
	if swapped, err := SwapRestored(root); err != nil || !swapped {
		t.Fatalf("swap: %v, %v", swapped, err)
	}
	data, _ := os.ReadFile(filepath.Join(root, "data/PG_VERSION"))
	kept, _ := os.ReadFile(filepath.Join(root, "data.before-restore/PG_VERSION"))
	history, _ := os.ReadFile(filepath.Join(root, "wal-spool/00000002.history"))
	if string(data) != "restored" || string(kept) != "running" || string(history) != "the new timeline" {
		t.Fatalf("data %q, kept %q, spool %q", data, kept, history)
	}
}
