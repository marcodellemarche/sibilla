package backup

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ProtonMail/go-crypto/openpgp"
	"github.com/ProtonMail/go-crypto/openpgp/armor"
	"golang.org/x/sys/unix"
)

// testKeys writes an armored key pair and answers the public key's path, its
// fingerprint and the private keys.
func testKeys(t *testing.T) (string, string, openpgp.EntityList) {
	t.Helper()
	entity, err := openpgp.NewEntity("files test", "", "files@example.test", nil)
	if err != nil {
		t.Fatal(err)
	}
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
	path := filepath.Join(t.TempDir(), "public.asc")
	if err := os.WriteFile(path, public.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	fingerprint, err := Fingerprint(public.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	keys, err := openpgp.ReadArmoredKeyRing(bytes.NewReader(private.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	return path, fingerprint, keys
}

func write(t *testing.T, root, name, content string) string {
	t.Helper()
	path := filepath.Join(root, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

const tenant = "abcdefghijklmnopqrst-supabase-project"

func objectPath(name string) string {
	return tenant + "/" + tenant + "/avatars/" + name + "/0b6c5a3e-8f1d-4c1e-9d55-2f1f3c1a7e10"
}

func paths(files []FileEntry) []string {
	var names []string
	for _, file := range files {
		names = append(names, file.Path)
	}
	return names
}

func TestScanTakesOnlyFinishedFiles(t *testing.T) {
	root := t.TempDir()
	write(t, root, objectPath("done.png"), "a finished object")
	write(t, root, tenant+"/"+tenant+"/avatars/up.png/.4f1c2b9e.tmp", "half an upload")
	write(t, root, "multiparts/9a8b/"+tenant+"/key/part-1", "a part")
	write(t, root, objectPath("resumable.bin"), "123")
	write(t, root, objectPath("resumable.bin")+".json", `{"id":"x","size":10}`)
	write(t, root, objectPath("resumed.bin"), "0123456789")
	write(t, root, objectPath("resumed.bin")+".json", `{"id":"y","size":10}`)

	later := time.Now().Add(time.Minute)
	scanner := &Scanner{Root: root, Settle: filesSettle, now: func() time.Time { return later }}
	result, problems := scanner.Scan()
	if len(problems) > 0 {
		t.Fatal(problems)
	}
	want := []string{objectPath("done.png"), objectPath("resumed.bin")}
	if got := paths(result.Files); strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("took %v, want %v", got, want)
	}
	if result.Pending != 1 {
		t.Fatalf("pending %d, want the unfinished resumable upload", result.Pending)
	}
	if sum := sha256.Sum256([]byte("a finished object")); result.Files[0].SHA256 != hex.EncodeToString(sum[:]) {
		t.Fatalf("digest %q", result.Files[0].SHA256)
	}

	write(t, root, objectPath("young.png"), "just written")
	scanner.now = time.Now
	result, _ = scanner.Scan()
	for _, file := range result.Files {
		if strings.Contains(file.Path, "young.png") {
			t.Fatal("a file written a moment ago was taken")
		}
	}
}

func TestAFileThatChangesWhileReadIsNotTaken(t *testing.T) {
	root := t.TempDir()
	path := write(t, root, objectPath("moving.bin"), "first")
	scanner := &Scanner{Root: root}
	before, err := statFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("second, longer"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := scanner.read(objectPath("moving.bin"), before); !errors.Is(err, ErrChanged) {
		t.Fatalf("read a file that changed: %v", err)
	}
}

func TestManifestKeepsPathsSealed(t *testing.T) {
	public, key, private := testKeys(t)
	tree := FileTree{Ref: "abcdefghijklmnopqrst", Tenant: tenant, Files: []FileEntry{
		{Path: objectPath("secret-name.png"), Size: 3, SHA256: strings.Repeat("a", 64), Mode: 0o644},
		{Path: objectPath("copy.png"), Size: 3, SHA256: strings.Repeat("a", 64), Mode: 0o644},
	}}
	manifest, err := SealManifest(tree, public, key, at("2026-11-30T10:00:00Z"))
	if err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(manifest)
	if bytes.Contains(data, []byte("secret-name")) {
		t.Fatal("a path is in clear in the manifest")
	}
	if len(manifest.Objects) != 1 || manifest.Objects[0] != ObjectName(strings.Repeat("a", 64), key) || manifest.Files != 2 || manifest.Bytes != 6 {
		t.Fatalf("manifest %+v", manifest)
	}
	opened, err := OpenManifest(manifest, private)
	if err != nil {
		t.Fatal(err)
	}
	if opened.Tenant != tenant || len(opened.Files) != 2 || opened.Files[0].Path != objectPath("secret-name.png") {
		t.Fatalf("opened %+v", opened)
	}
}

func TestEncryptStreamGivesBackTheSameBytes(t *testing.T) {
	public, _, private := testKeys(t)
	keys, err := ReadKeyRing(public)
	if err != nil {
		t.Fatal(err)
	}
	data := []byte("\x89PNG\r\n\x1a\n\x00binary\r\n")
	var encrypted, decrypted bytes.Buffer
	if err := EncryptStream(&encrypted, keys, bytes.NewReader(data)); err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(encrypted.Bytes(), []byte("binary")) {
		t.Fatal("the content is in clear")
	}
	if err := DecryptStream(&decrypted, private, &encrypted); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(decrypted.Bytes(), data) {
		t.Fatalf("got %q", decrypted.Bytes())
	}
}

func TestRetentionKeepsWhatAKeptManifestNames(t *testing.T) {
	now := at("2026-11-30T12:00:00Z")
	manifests := []Object{
		{Name: ManifestName(at("2026-11-10T10:00:00Z"), []byte("a"))},
		{Name: ManifestName(at("2026-11-12T10:00:00Z"), []byte("b"))},
		{Name: ManifestName(at("2026-11-20T10:00:00Z"), []byte("c"))},
	}
	expired := expiredBefore(manifests, RetentionCutoff(now))
	if len(expired) != 1 || expired[0] != manifests[0].Name {
		t.Fatalf("expired %v: the newest before the cutoff stays", expired)
	}
	objects := []Object{
		{Name: "kept", Modified: now.Add(-48 * time.Hour)},
		{Name: "old", Modified: now.Add(-48 * time.Hour)},
		{Name: "fresh", Modified: now.Add(-time.Minute)},
	}
	if got := unreferenced(objects, map[string]bool{"kept": true}, now, objectGrace); strings.Join(got, " ") != "old" {
		t.Fatalf("would delete %v", got)
	}
}

func TestRestoreTakesTheNewestManifestNotAfterTheTarget(t *testing.T) {
	manifests := []Object{
		{Name: ManifestName(at("2026-11-29T10:00:00Z"), []byte("a"))},
		{Name: ManifestName(at("2026-11-29T10:05:00Z"), []byte("b"))},
	}
	for target, want := range map[Target]string{
		{Time: at("2026-11-29T10:04:59Z")}: manifests[0].Name,
		{Time: at("2026-11-29T10:05:00Z")}: manifests[1].Name,
		{Latest: true}:                     manifests[1].Name,
		{Time: at("2026-11-28T00:00:00Z")}: manifests[0].Name,
	} {
		if got, _ := chooseByTime(manifests, target); got != want {
			t.Errorf("%s: chose %s, want %s", target, got, want)
		}
	}
	if _, ok := chooseByTime(nil, Target{Latest: true}); ok {
		t.Error("chose a manifest out of none")
	}
}

func TestRewriteTenant(t *testing.T) {
	got := RewriteTenant(objectPath("a.png"), tenant, "zyxwvutsrqponmlkjihg-supabase-project")
	if !strings.HasPrefix(got, "zyxwvutsrqponmlkjihg-supabase-project/zyxwvutsrqponmlkjihg-supabase-project/avatars/a.png/") {
		t.Fatalf("rewrote to %s", got)
	}
	if got := RewriteTenant("other/"+tenant+"/x/"+tenant, tenant, "new"); got != "other/new/x/"+tenant {
		t.Fatalf("rewrote past the bucket and the tenant: %s", got)
	}
}

// fakeWALG is a wal-g that keeps its bucket in a folder: enough of st put, cat,
// ls and rm for the sidecar and the restore.
func fakeWALG(t *testing.T) WALG {
	t.Helper()
	dir := t.TempDir()
	script := filepath.Join(dir, "wal-g")
	body := `#!/bin/sh
set -e
root="$FAKE_BUCKET/${WALG_S3_PREFIX#s3://}"
[ "$1" = st ] || exit 2
shift; command=$1; shift
for last; do :; done
case $command in
put) mkdir -p "$(dirname "$root/$last")"; cat > "$root/$last" ;;
cat) [ -f "$root/$last" ] || { echo "ERROR: $last: no such object" >&2; exit 1; }; cat "$root/$last" ;;
rm) rm "$root/$last" ;;
ls)
	echo "type size    last modified                     name"
	for f in "$root/$last"*; do
		[ -f "$f" ] || continue
		echo "obj $(stat -c %s "$f") $(date -u -r "$f" '+%Y-%m-%d %H:%M:%S.000 +0000') UTC $(basename "$f")"
	done ;;
esac
`
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	return WALG{Binary: script, Env: []string{"FAKE_BUCKET=" + filepath.Join(dir, "bucket"), "WALG_S3_PREFIX=s3://backups/install/projects/abcdefghijklmnopqrst"}}
}

func TestFilesGoToTheBucketAndComeBack(t *testing.T) {
	public, key, private := testKeys(t)
	volume := t.TempDir()
	avatar := write(t, volume, objectPath("avatar.png"), "\x89PNG avatar bytes")
	write(t, volume, objectPath("doomed.txt"), "deleted later")
	xattrs := unix.Setxattr(avatar, "user.supabase.content-type", []byte("image/png"), 0) == nil
	if !xattrs {
		t.Log("the temporary folder takes no user attributes: their restore is not checked")
	}
	if err := os.Chmod(avatar, 0o640); err != nil {
		t.Fatal(err)
	}
	modified := at("2026-11-20T08:00:00Z")
	if err := os.Chtimes(avatar, modified, modified); err != nil {
		t.Fatal(err)
	}

	clock := time.Now().Add(time.Minute)
	walg := fakeWALG(t)
	sidecar := &FilesSidecar{WALG: walg, Ref: "abcdefghijklmnopqrst", Tenant: tenant, Root: volume, KeyFile: public,
		Logger: log.New(io.Discard, "", 0), now: func() time.Time { return clock }}
	sidecar.start()
	ctx := context.Background()
	sidecar.pass(ctx)
	first := sidecar.Status()
	if first.State != StateOK || first.Files != 2 || first.LastError != "" {
		t.Fatalf("after the first pass: %+v", first)
	}
	objects, err := walg.ListObjects(ctx, ObjectsFolder)
	if err != nil || len(objects) != 2 {
		t.Fatalf("objects %+v %v", objects, err)
	}
	for _, object := range objects {
		raw, _ := walg.Run(ctx, time.Minute, nil, nil, "st", "cat", ObjectsFolder+object.Name)
		if bytes.Contains(raw.Stdout, []byte("avatar bytes")) || bytes.Contains(raw.Stdout, []byte("deleted later")) {
			t.Fatal("a file is in clear in the bucket")
		}
	}

	// Nothing changed: no second manifest.
	clock = clock.Add(2 * time.Minute)
	sidecar.pass(ctx)
	if manifests, _ := walg.ListObjects(ctx, ManifestsFolder); len(manifests) != 1 {
		t.Fatalf("an unchanged tree wrote %d manifests", len(manifests))
	}

	if err := os.Remove(filepath.Join(volume, filepath.FromSlash(objectPath("doomed.txt")))); err != nil {
		t.Fatal(err)
	}
	clock = clock.Add(2 * time.Minute)
	sidecar.pass(ctx)
	if manifests, _ := walg.ListObjects(ctx, ManifestsFolder); len(manifests) != 2 {
		t.Fatalf("a changed tree left %d manifests", len(manifests))
	}

	// Past the window, only the newest manifest is needed, and so is only
	// the avatar's object.
	sidecar.nextRetention = time.Time{}
	clock = clock.Add(Retention + 2*time.Hour)
	sidecar.pass(ctx)
	manifests, _ := walg.ListObjects(ctx, ManifestsFolder)
	objects, _ = walg.ListObjects(ctx, ObjectsFolder)
	if len(manifests) != 1 || len(objects) != 1 {
		t.Fatalf("after the retention: %d manifests, %d objects", len(manifests), len(objects))
	}

	restored := filepath.Join(t.TempDir(), "storage-data")
	const newTenant = "zyxwvutsrqponmlkjihg-supabase-project"
	tree, err := RestoreFiles(ctx, walg, private, manifests[0].Name, restored, newTenant, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if tree.Ref != "abcdefghijklmnopqrst" || len(tree.Files) != 1 || ObjectName(tree.Files[0].SHA256, key) != objects[0].Name {
		t.Fatalf("restored %+v", tree)
	}
	path := filepath.Join(restored, filepath.FromSlash(RewriteTenant(objectPath("avatar.png"), tenant, newTenant)))
	content, err := os.ReadFile(path)
	if err != nil || string(content) != "\x89PNG avatar bytes" {
		t.Fatalf("restored %q, %v", content, err)
	}
	info, _ := os.Stat(path)
	if info.Mode().Perm() != 0o640 || !info.ModTime().Equal(modified) {
		t.Fatalf("restored mode %v, time %v", info.Mode(), info.ModTime())
	}
	if xattrs {
		value := make([]byte, 64)
		size, err := unix.Getxattr(path, "user.supabase.content-type", value)
		if err != nil || string(value[:size]) != "image/png" {
			t.Fatalf("restored content type %q, %v", value[:max(size, 0)], err)
		}
	}
	if _, err := RestoreFiles(ctx, walg, private, manifests[0].Name, restored, newTenant, time.Minute); err == nil {
		t.Fatal("a restore wrote over files already there")
	}
}

func TestFilesStatus(t *testing.T) {
	started := at("2026-11-30T10:00:00Z")
	status := FilesStatus{StartedAt: started}
	if got := status.Evaluate(started.Add(time.Minute)); got.State != StateStarting {
		t.Fatalf("a new sidecar is %s", got.State)
	}
	if got := status.Evaluate(started.Add(time.Hour)); got.State != StateFailing || !strings.Contains(got.Problems[0], "no manifest") {
		t.Fatalf("no manifest after an hour: %+v", got)
	}
	manifest := started.Add(time.Minute)
	failing := started.Add(2 * time.Minute)
	status.ManifestAt, status.FailingSince, status.LastError = &manifest, &failing, "wal-g st put: connection refused"
	if got := status.Evaluate(started.Add(3 * time.Minute)); got.State != StateOK {
		t.Fatalf("a failure of a minute is already %s", got.State)
	}
	if got := status.Evaluate(started.Add(10 * time.Minute)); got.State != StateFailing || !strings.Contains(got.Problems[0], "connection refused") {
		t.Fatalf("a lasting failure: %+v", got)
	}
}
