package backup

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ProtonMail/go-crypto/openpgp"
	"github.com/ProtonMail/go-crypto/openpgp/armor"
)

func at(value string) time.Time {
	parsed, err := time.Parse(time.RFC3339, value)
	if err != nil {
		panic(err)
	}
	return parsed
}

func TestSegmentNamesAndLSNs(t *testing.T) {
	segment, ok := ParseSegment("0000000100000002000000FF")
	if !ok || segment.Timeline != 1 || segment.Number != 2*256+255 {
		t.Fatalf("parsed %+v %v", segment, ok)
	}
	if segment.Name() != "0000000100000002000000FF" {
		t.Fatalf("name %s", segment.Name())
	}
	if got := segment.StartLSN(); got != "2/FF000000" {
		t.Fatalf("start %s", got)
	}
	// wal-verify checks up to the segment before the one holding lsn-1: two
	// segments on makes it check this one.
	if got := segment.VerifyLSN(); got != "3/1000000" {
		t.Fatalf("verify lsn %s", got)
	}
	for _, name := range []string{"00000002.history", "000000010000000000000003.00000028.backup", "0000000100000000000001000"} {
		if _, ok := ParseSegment(name); ok {
			t.Fatalf("%s is not a segment", name)
		}
	}
}

func TestParseListing(t *testing.T) {
	text := `type size    last modified                     name
obj  1435644 2026-11-27 22:58:18.612 +0000 UTC 000000010000000000000001.zst
dir  0       0001-01-01 00:00:00 +0000 UTC basebackups_005/
obj  356     2026-11-27 22:58:19.705 +0000 UTC 000000010000000000000003.00000028.backup.zst
`
	objects, err := ParseListing([]byte(text))
	if err != nil {
		t.Fatal(err)
	}
	if len(objects) != 2 || objects[0].Size != 1435644 || !objects[0].Modified.Equal(at("2026-11-27T22:58:18.612Z")) {
		t.Fatalf("objects %+v", objects)
	}
	segments := WALSegments(objects)
	if len(segments) != 1 {
		t.Fatalf("segments %+v", segments)
	}
}

func listing(names map[string]string) map[Segment]Object {
	segments := map[Segment]Object{}
	for name, modified := range names {
		segment, _ := ParseSegment(name)
		segments[segment] = Object{Name: name + ".zst", Modified: at(modified)}
	}
	return segments
}

var backups = []BaseBackup{
	{Name: "base_000000010000000000000003", WALFileName: "000000010000000000000003", FinishTime: at("2026-11-27T10:00:00Z")},
	{Name: "base_000000010000000000000006_D_000000010000000000000003", WALFileName: "000000010000000000000006", FinishTime: at("2026-11-28T10:00:00Z")},
}

var archive = listing(map[string]string{
	"000000010000000000000003": "2026-11-27T10:00:01Z",
	"000000010000000000000004": "2026-11-27T12:00:00Z",
	"000000010000000000000006": "2026-11-28T10:00:01Z",
	"000000010000000000000007": "2026-11-28T10:30:00Z",
	"000000010000000000000008": "2026-11-28T11:00:00Z",
})

func TestChoosePicksTheNewestBackupBeforeTheTarget(t *testing.T) {
	backup, through, refusal := choose(backups, archive, Target{Time: at("2026-11-28T10:45:00Z")})
	if refusal != "" || backup.Name != backups[1].Name || through.Name() != "000000010000000000000008" {
		t.Fatalf("%s %s %q", backup.Name, through.Name(), refusal)
	}
	backup, through, refusal = choose(backups, archive, Target{Time: at("2026-11-27T11:00:00Z")})
	if refusal != "" || backup.Name != backups[0].Name || through.Name() != "000000010000000000000004" {
		t.Fatalf("%s %s %q", backup.Name, through.Name(), refusal)
	}
	backup, through, refusal = choose(backups, archive, Target{Latest: true})
	if refusal != "" || backup.Name != backups[1].Name || through.Name() != "000000010000000000000008" {
		t.Fatalf("%s %s %q", backup.Name, through.Name(), refusal)
	}
}

func TestChooseRefusals(t *testing.T) {
	for name, test := range map[string]struct {
		backups []BaseBackup
		target  Target
		want    string
	}{
		"no backup":                    {nil, Target{Latest: true}, "there is no base backup"},
		"before the oldest backup":     {backups, Target{Time: at("2026-11-26T00:00:00Z")}, "the oldest base backup finished at 2026-11-27T10:00:00Z"},
		"after the end of the archive": {backups, Target{Time: at("2026-11-28T12:00:00Z")}, "the archive ends at 000000010000000000000008"},
	} {
		_, _, refusal := choose(test.backups, archive, test.target)
		if !strings.Contains(refusal, test.want) {
			t.Fatalf("%s: refusal %q, want %q", name, refusal, test.want)
		}
	}
}

func TestReadVerify(t *testing.T) {
	ok := `{"integrity":{"status":"OK","details":[{"timeline_id":1,"start_segment":"000000010000000000000003","end_segment":"000000010000000000000004","segments_count":2,"status":"FOUND"}]}}`
	if problem := readVerify([]byte(ok)); problem != "" {
		t.Fatalf("OK read as %q", problem)
	}
	hole := `{"integrity":{"status":"WARNING","details":[{"start_segment":"000000010000000000000003","end_segment":"000000010000000000000004","segments_count":2,"status":"FOUND"},{"start_segment":"000000010000000000000005","end_segment":"000000010000000000000005","segments_count":1,"status":"MISSING_UPLOADING"},{"start_segment":"000000010000000000000006","end_segment":"000000010000000000000008","segments_count":3,"status":"FOUND"}]}}`
	if problem := readVerify([]byte(hole)); problem != "missing from the archive: 000000010000000000000005 (MISSING_UPLOADING)" {
		t.Fatalf("hole read as %q", problem)
	}
	if problem := readVerify([]byte("not json")); !strings.Contains(problem, "no report") {
		t.Fatalf("garbage read as %q", problem)
	}
}

func TestChooseBundle(t *testing.T) {
	objects := []Object{{Name: BundleName(at("2026-11-27T09:00:00Z"), "aaaaaaaaaaaaaaaa")}, {Name: BundleName(at("2026-11-28T09:00:00Z"), "bbbbbbbbbbbbbbbb")}}
	if name, _ := chooseByTime(objects, Target{Time: at("2026-11-27T12:00:00Z")}); !strings.HasPrefix(name, "20261127T090000Z-aaaa") {
		t.Fatalf("chose %s", name)
	}
	if name, _ := chooseByTime(objects, Target{Latest: true}); !strings.HasPrefix(name, "20261128T090000Z-bbbb") {
		t.Fatalf("chose %s", name)
	}
	if name, _ := chooseByTime(objects, Target{Time: at("2026-11-01T00:00:00Z")}); !strings.HasPrefix(name, "20261127T090000Z") {
		t.Fatalf("a target before every bundle takes the oldest, chose %s", name)
	}
	if deleted := expiredBefore(objects, at("2026-11-28T12:00:00Z")); len(deleted) != 1 || !strings.HasPrefix(deleted[0], "20261127") {
		t.Fatalf("deleted %v: the newest before the cutoff stays", deleted)
	}
}

func TestDumpRetention(t *testing.T) {
	now := at("2026-11-30T12:00:00Z")
	var objects []Object
	for day := 10; day <= 30; day++ {
		objects = append(objects, Object{Name: fmt.Sprintf("platform-202611%02dT033000Z.dump", day)})
	}
	deleted := dumpsToDelete(objects, now)
	if len(deleted) != 7 || deleted[0] != "platform-20261110T033000Z.dump" || deleted[6] != "platform-20261116T033000Z.dump" {
		t.Fatalf("deleted %v: the dumps from before 2026-11-16T12:00:00Z go, and only those", deleted)
	}

	// Another install's dumps on the same prefix push nothing out: age alone decides.
	crowded := append([]Object(nil), objects...)
	for hour := 0; hour < 24; hour++ {
		crowded = append(crowded, Object{Name: fmt.Sprintf("platform-20261130T%02d0000Z.dump", hour)})
	}
	if again := dumpsToDelete(crowded, now); len(again) != 7 {
		t.Fatalf("with many recent dumps, deleted %v", again)
	}

	// The newest dump stays however old it is: a server whose dumps stopped
	// keeps its last one.
	old := []Object{{Name: "platform-20260101T033000Z.dump"}, {Name: "platform-20260102T033000Z.dump"}, {Name: "install.env"}}
	if stale := dumpsToDelete(old, now); len(stale) != 1 || stale[0] != "platform-20260101T033000Z.dump" {
		t.Fatalf("deleted %v: the newest dump stays", stale)
	}
}

// The install's record lands next to the dumps in clear, and the dumps'
// retention never takes it.
func TestTheInstallRecordGoesNextToTheDumps(t *testing.T) {
	walg := fakeWALG(t)
	record := filepath.Join(t.TempDir(), "install.env")
	if err := os.WriteFile(record, []byte("DOMAIN=example.com\nBACKUP_PREFIX=example.com\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	name, err := UploadInstallRecord(context.Background(), walg, record)
	if err != nil || name != "dumps/install.env" {
		t.Fatalf("UploadInstallRecord = %q, %v", name, err)
	}
	stored, err := walg.Run(context.Background(), time.Minute, nil, nil, "st", "cat", name)
	if err != nil || string(stored.Stdout) != "DOMAIN=example.com\nBACKUP_PREFIX=example.com\n" {
		t.Fatalf("the bucket holds %q, %v", stored.Stdout, err)
	}
	objects := []Object{{Name: "install.env"}}
	for day := 1; day <= 30; day++ {
		objects = append(objects, Object{Name: fmt.Sprintf("platform-202611%02dT033000Z.dump", day)})
	}
	for _, deleted := range dumpsToDelete(objects, at("2026-11-30T12:00:00Z")) {
		if deleted == "install.env" {
			t.Fatalf("the retention deletes the install's record")
		}
	}
}

func TestSchedule(t *testing.T) {
	now := at("2026-11-28T12:00:00Z")
	if next, full := NextBackup(nil, "", now); !next.Equal(now) || !full {
		t.Fatalf("no backup is a full one due now, got %s, full %v", next, full)
	}
	if next, full := NextBackup(backups, "", now); !next.Equal(at("2026-11-29T10:00:00Z")) || full {
		t.Fatalf("next %s, full %v", next, full)
	}
	keyed := append([]BaseBackup(nil), backups...)
	keyed[1].UserData = json.RawMessage(UserData("AAAA"))
	if next, full := NextBackup(keyed, "AAAA", now); !next.Equal(at("2026-11-29T10:00:00Z")) || full {
		t.Fatalf("same key: next %s, full %v", next, full)
	}
	if next, full := NextBackup(keyed, "BBBB", now); !next.Equal(now) || !full {
		t.Fatalf("a new key is a full backup now, got %s, full %v", next, full)
	}
	if next, full := NextBackup(backups, "BBBB", now); !next.Equal(now) || !full {
		t.Fatalf("a newest backup with no recorded key is a full backup now, got %s, full %v", next, full)
	}
	if cutoff := RetentionCutoff(now); !cutoff.Equal(at("2026-11-14T12:00:00Z")) {
		t.Fatalf("cutoff %s", cutoff)
	}
}

func timePointer(value string) *time.Time {
	parsed := at(value)
	return &parsed
}

func TestEvaluate(t *testing.T) {
	now := at("2026-11-28T12:00:00Z")
	healthy := Status{
		StartedAt:   at("2026-11-27T00:00:00Z"),
		WAL:         WALStatus{LastPushed: "000000010000000000000008", ClosedAt: timePointer("2026-11-28T11:59:30Z")},
		BaseBackups: BackupStatus{Count: 2, NewestAt: timePointer("2026-11-28T03:00:00Z"), OldestAt: timePointer("2026-11-20T03:00:00Z")},
		Bundle:      BundleStatus{CheckedAt: timePointer("2026-11-28T11:59:00Z")},
	}
	if got := healthy.Evaluate(now); got.State != StateOK || !got.WindowTo.Equal(at("2026-11-28T11:59:30Z")) {
		t.Fatalf("healthy: %+v", got)
	}

	failing := healthy
	failing.WAL.FailingSince, failing.WAL.LastError = timePointer("2026-11-28T11:50:00Z"), "connection refused"
	failing.WAL.Spooled, failing.WAL.OldestSpool = 10, timePointer("2026-11-28T11:50:00Z")
	got := failing.Evaluate(now)
	if got.State != StateFailing || len(got.Problems) != 2 || !strings.Contains(got.Problems[0], "connection refused") ||
		!strings.Contains(got.Problems[1], "10 WAL segments wait in the spool") {
		t.Fatalf("failing: %+v", got)
	}

	brief := healthy
	brief.WAL.FailingSince = timePointer("2026-11-28T11:59:00Z")
	if got := brief.Evaluate(now); got.State != StateOK {
		t.Fatalf("a push failing for a minute is not yet a failure: %+v", got)
	}

	stale := healthy
	stale.BaseBackups.NewestAt = timePointer("2026-11-26T03:00:00Z")
	if got := stale.Evaluate(now); got.State != StateFailing || !strings.Contains(got.Problems[0], "newest base backup is from") {
		t.Fatalf("stale: %+v", got)
	}

	hole := healthy
	hole.Integrity.Problem = "missing from the archive: 000000010000000000000005 (MISSING_LOST)"
	if got := hole.Evaluate(now); got.State != StateFailing || !strings.Contains(got.Problems[0], "hole") {
		t.Fatalf("hole: %+v", got)
	}

	fresh := Status{StartedAt: at("2026-11-28T11:55:00Z")}
	if got := fresh.Evaluate(now); got.State != StateStarting {
		t.Fatalf("fresh: %+v", got)
	}

	rekeyed := healthy
	rekeyed.Key, rekeyed.BaseBackups.NewestKey = "00000000000000000000000011112222BBBBCCCC", "AAAA"
	rekeyed.KeySince = timePointer("2026-11-28T11:50:00Z")
	if got := rekeyed.Evaluate(now); got.State != StateOK {
		t.Fatalf("a key seen ten minutes ago is not yet a failure: %+v", got)
	}
	rekeyed.KeySince = timePointer("2026-11-28T11:00:00Z")
	if got := rekeyed.Evaluate(now); got.State != StateFailing || !strings.Contains(got.Problems[0], "not encrypted with the key 11112222BBBBCCCC") {
		t.Fatalf("a key an hour old with no base backup: %+v", got)
	}
	rekeyed.BaseBackups.NewestKey = rekeyed.Key
	if got := rekeyed.Evaluate(now); got.State != StateOK {
		t.Fatalf("a base backup with the new key: %+v", got)
	}

	idle := healthy
	idle.WAL.ClosedAt = timePointer("2026-11-28T01:00:00Z")
	if got := idle.Evaluate(now); !got.WindowTo.Equal(at("2026-11-28T03:00:00Z")) {
		t.Fatalf("an idle database reaches its newest base backup: %+v", got.WindowTo)
	}
}

func TestParseTarget(t *testing.T) {
	if target, err := ParseTarget("latest"); err != nil || !target.Latest {
		t.Fatalf("%+v %v", target, err)
	}
	target, err := ParseTarget("2026-11-27T10:00:05+01:00")
	if err != nil || target.PostgresTime() != "2026-11-27 09:00:05+00" {
		t.Fatalf("%+v %v", target.PostgresTime(), err)
	}
	if _, err := ParseTarget("yesterday"); err == nil {
		t.Fatal("yesterday is not a time")
	}
}

func TestDumpEncryptionGivesBackTheSameBytes(t *testing.T) {
	entity, err := openpgp.NewEntity("test", "", "test@example.test", nil)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	var public, private bytes.Buffer
	writer, _ := armor.Encode(&public, openpgp.PublicKeyType, nil)
	if err := entity.Serialize(writer); err != nil {
		t.Fatal(err)
	}
	writer.Close()
	writer, _ = armor.Encode(&private, openpgp.PrivateKeyType, nil)
	if err := entity.SerializePrivate(writer, nil); err != nil {
		t.Fatal(err)
	}
	writer.Close()
	path := filepath.Join(dir, "public.asc")
	if err := os.WriteFile(path, public.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	// Bytes a text-mode message would rewrite.
	data := []byte("PGDMP\r\n\x00\x01binary\r\nrest")
	encrypted, err := encryptBinary(path, data)
	if err != nil {
		t.Fatal(err)
	}
	keys, _ := openpgp.ReadArmoredKeyRing(bytes.NewReader(private.Bytes()))
	message, err := openpgp.ReadMessage(bytes.NewReader(encrypted), keys, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(message.UnverifiedBody)
	if !bytes.Equal(got, data) || !message.LiteralData.IsBinary {
		t.Fatalf("got %q, binary %v", got, message.LiteralData.IsBinary)
	}
	if err := CheckPrivateKey(private.Bytes()); err != nil {
		t.Fatalf("a private key without a passphrase: %v", err)
	}
	if err := CheckPrivateKey(public.Bytes()); err == nil {
		t.Fatal("a public key passed as a private one")
	}
}

func TestFingerprint(t *testing.T) {
	entity, err := openpgp.NewEntity("Sibilla test", "", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	armored := func(write func(io.Writer) error) []byte {
		var out bytes.Buffer
		w, err := armor.Encode(&out, openpgp.PublicKeyType, nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := write(w); err != nil {
			t.Fatal(err)
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		return out.Bytes()
	}
	public := armored(entity.Serialize)
	private := armored(func(w io.Writer) error { return entity.SerializePrivate(w, nil) })
	want := strings.ToUpper(hex.EncodeToString(entity.PrimaryKey.Fingerprint))
	for name, key := range map[string][]byte{"public": public, "private": private} {
		got, err := Fingerprint(key)
		if err != nil || got != want {
			t.Fatalf("%s: %q, %v; want %q", name, got, err, want)
		}
	}
	if _, err := Fingerprint([]byte("not a key")); err == nil {
		t.Fatal("a non-key has a fingerprint")
	}
	if got := ShortKey(want); got != want[24:] {
		t.Fatalf("short %q", got)
	}
}

func TestBackupKey(t *testing.T) {
	var listed []BaseBackup
	if err := json.Unmarshal([]byte(`[{"backup_name":"a"},{"backup_name":"b","user_data":{"key":"ABCD"}},{"backup_name":"c","user_data":"other"}]`), &listed); err != nil {
		t.Fatal(err)
	}
	if listed[0].Key() != "" || listed[1].Key() != "ABCD" || listed[2].Key() != "" {
		t.Fatalf("keys %q %q %q", listed[0].Key(), listed[1].Key(), listed[2].Key())
	}
}

// A later backend of a project never shares the first one's archive, whose
// path stays the project's own.
func TestEachBackendHasAnArchiveOfItsOwn(t *testing.T) {
	const ref = "abcdefghijklmnopqrst"
	for generation, want := range map[int]string{
		0: "install/projects/" + ref,
		1: "install/projects/" + ref,
		2: "install/projects/" + ref + "-2",
		7: "install/projects/" + ref + "-7",
	} {
		if got := ArchivePath("/install/", ref, generation); got != want {
			t.Errorf("generation %d: %s, want %s", generation, got, want)
		}
	}
}

func TestParseGeneration(t *testing.T) {
	for value, want := range map[string]int{"": 1, "1": 1, " 3 ": 3} {
		if got, err := ParseGeneration(value); err != nil || got != want {
			t.Errorf("ParseGeneration(%q) = %d, %v, want %d", value, got, err, want)
		}
	}
	for _, value := range []string{"0", "-1", "two"} {
		if _, err := ParseGeneration(value); err == nil {
			t.Errorf("ParseGeneration(%q) took it", value)
		}
	}
}

func TestSegmentReaches(t *testing.T) {
	segment := func(name string) Segment {
		t.Helper()
		parsed, ok := ParseSegment(name)
		if !ok {
			t.Fatalf("%s is not a segment", name)
		}
		return parsed
	}
	closed := segment("000000010000000000000005")
	for name, want := range map[string]bool{
		"000000010000000000000005": true,
		"000000010000000100000000": true,
		"000000020000000000000001": true,
		"000000010000000000000004": false,
	} {
		if got := segment(name).Reaches(closed); got != want {
			t.Errorf("%s reaches %s = %v, want %v", name, closed.Name(), got, want)
		}
	}
}

// The fence of a backend being removed lives in the custom folder; a bundle
// taken while it is up must not carry it, and a restore must not write it
// from a bundle that does.
func TestTheFenceFileIsNeverBundledNorRestored(t *testing.T) {
	root := t.TempDir()
	secretDirs := map[string]string{}
	for _, name := range RequiredSecrets {
		dir := filepath.Join(root, "secrets", name)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "value"), []byte(name), 0o600); err != nil {
			t.Fatal(err)
		}
		secretDirs[name] = dir
	}
	custom := filepath.Join(root, "custom")
	for name, data := range map[string]string{
		"pgsodium_root.key":   "key",
		"conf.d/pg_cron.conf": "cron.database_name = 'postgres'\n",
		FenceFile:             "default_transaction_read_only = on\n",
	} {
		path := filepath.Join(custom, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	bundle, err := CollectBundle("abcdefghijklmnopqrst", secretDirs, custom)
	if err != nil {
		t.Fatalf("collect: %v", err)
	}
	if _, ok := bundle.Custom[FenceFile]; ok {
		t.Errorf("the bundle carries %s", FenceFile)
	}
	if _, ok := bundle.Custom["conf.d/pg_cron.conf"]; !ok {
		t.Errorf("the bundle lost conf.d/pg_cron.conf: %v", bundle.Custom)
	}

	bundle.Custom[FenceFile] = CustomFile{Mode: 0o600, Data: []byte("default_transaction_read_only = on\n")}
	restored := filepath.Join(root, "restored")
	if err := bundle.WriteCustom(restored, os.Getuid(), os.Getgid()); err != nil {
		t.Fatalf("write: %v", err)
	}
	if _, err := os.Stat(filepath.Join(restored, FenceFile)); !os.IsNotExist(err) {
		t.Errorf("the restore wrote %s: %v", FenceFile, err)
	}
	if _, err := os.Stat(filepath.Join(restored, "conf.d/pg_cron.conf")); err != nil {
		t.Errorf("the restore did not write conf.d/pg_cron.conf: %v", err)
	}
}
