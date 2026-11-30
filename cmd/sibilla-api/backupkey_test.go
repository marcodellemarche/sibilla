package main

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"github.com/ProtonMail/go-crypto/openpgp"
	"github.com/ProtonMail/go-crypto/openpgp/armor"

	"sibilla/internal/backup"
	"sibilla/internal/engine"
)

const newKey = "AAAAAAAAAAAAAAAAAAAAAAAA1111111111111111"

func onKey(key, newest, bundle string) engine.BackupStatus {
	status := &backup.Status{Key: key}
	status.BaseBackups.Newest, status.BaseBackups.NewestKey = "base_000000010000000000000009", newest
	status.Bundle.Uploaded, status.Bundle.Key = "20261128T120000Z-abc.json", bundle
	return engine.BackupStatus{Enabled: true, Reachable: true, Status: status}
}

func TestRekeyed(t *testing.T) {
	for name, test := range map[string]struct {
		answer engine.BackupStatus
		done   bool
		reason string
	}{
		"done":           {onKey(newKey, newKey, newKey), true, ""},
		"off":            {engine.BackupStatus{}, false, "backups are off"},
		"unreachable":    {engine.BackupStatus{Enabled: true, Problem: "the backup sidecar does not answer"}, false, "does not answer"},
		"old key":        {onKey("BBBB", "BBBB", "BBBB"), false, "still encrypts with the key BBBB"},
		"no full yet":    {onKey(newKey, "BBBB", newKey), false, "has not started yet"},
		"keys not there": {onKey(newKey, newKey, "BBBB"), false, "copy of the keys is not uploaded yet"},
	} {
		done, reason := rekeyed(test.answer, newKey)
		if done != test.done || !strings.Contains(reason, test.reason) {
			t.Errorf("%s: %v %q", name, done, reason)
		}
	}
	failed := onKey(newKey, "BBBB", newKey)
	failed.Status.BaseBackups.LastError = "S3 is away"
	if _, reason := rekeyed(failed, newKey); !strings.Contains(reason, "failed: S3 is away") {
		t.Errorf("failed: %q", reason)
	}
}

func TestWaitRekeyed(t *testing.T) {
	asked := map[string]int{}
	status := func(_ context.Context, ref string) (engine.BackupStatus, error) {
		asked[ref]++
		if ref == "slow" && asked[ref] < 3 {
			return onKey(newKey, "BBBB", "BBBB"), nil
		}
		if ref == "stuck" {
			return onKey("BBBB", "BBBB", "BBBB"), nil
		}
		return onKey(newKey, newKey, newKey), nil
	}
	var out bytes.Buffer
	left := waitRekeyed(context.Background(), []string{"fast", "slow", "stuck"}, newKey, 50*time.Millisecond, 10*time.Millisecond, status, &out)
	if len(left) != 1 || !strings.Contains(left["stuck"], "still encrypts") {
		t.Fatalf("left %v", left)
	}
	for _, ref := range []string{"fast", "slow"} {
		if !strings.Contains(out.String(), ref+": base backup base_000000010000000000000009, keys 20261128T120000Z-abc.json") {
			t.Fatalf("%s not printed:\n%s", ref, out.String())
		}
	}
	if asked["fast"] != 1 {
		t.Fatalf("a done project was asked %d times", asked["fast"])
	}
}

func TestKeyRefusal(t *testing.T) {
	entity, err := openpgp.NewEntity("Sibilla test", "", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	var private bytes.Buffer
	writer, _ := armor.Encode(&private, openpgp.PrivateKeyType, nil)
	if err := entity.SerializePrivate(writer, nil); err != nil {
		t.Fatal(err)
	}
	_ = writer.Close()
	own, err := backup.Fingerprint(private.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	if refusal := keyRefusal(backup.Plan{Backup: "b", BackupKey: own}, private.Bytes()); refusal != "" {
		t.Fatalf("its own backup: %q", refusal)
	}
	if refusal := keyRefusal(backup.Plan{Backup: "b"}, private.Bytes()); refusal != "" {
		t.Fatalf("a backup with no recorded key: %q", refusal)
	}
	refusal := keyRefusal(backup.Plan{Backup: "base_0001", BackupKey: newKey}, private.Bytes())
	if !strings.Contains(refusal, "base_0001 is encrypted with the key 1111111111111111") || !strings.Contains(refusal, backup.ShortKey(own)) {
		t.Fatalf("another key: %q", refusal)
	}
	files := &backup.FilesPlan{Manifest: "20261130T100000Z-0123456789ab.json", Key: newKey}
	refusal = keyRefusal(backup.Plan{Backup: "b", BackupKey: own, Files: files}, private.Bytes())
	if !strings.Contains(refusal, "Storage files of 20261130T100000Z-0123456789ab.json are encrypted with the key 1111111111111111") {
		t.Fatalf("files on another key: %q", refusal)
	}
	files.Key = own
	if refusal := keyRefusal(backup.Plan{Backup: "b", BackupKey: own, Files: files}, private.Bytes()); refusal != "" {
		t.Fatalf("files on its own key: %q", refusal)
	}
}

func TestFilesLine(t *testing.T) {
	if line := filesLine(backup.Plan{}, "", backup.Target{Latest: true}); !strings.Contains(line, "without them") {
		t.Fatalf("no files: %q", line)
	}
	plan := backup.Plan{Files: &backup.FilesPlan{Manifest: "m.json", TakenAt: time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC)}}
	if line := filesLine(plan, "3 files, 42 bytes, from m.json", backup.Target{Time: time.Date(2026, 11, 30, 11, 0, 0, 0, time.UTC)}); strings.Contains(line, "later time") {
		t.Fatalf("a manifest before the target: %q", line)
	}
	if line := filesLine(plan, "3 files", backup.Target{Time: time.Date(2026, 11, 30, 9, 0, 0, 0, time.UTC)}); !strings.Contains(line, "later time") {
		t.Fatalf("a manifest after the target: %q", line)
	}
}

func TestBackupKeyFingerprint(t *testing.T) {
	var out, errs bytes.Buffer
	if code := runBackupKey(context.Background(), []string{"fingerprint"}, strings.NewReader("nope"), &out, &errs); code != 1 {
		t.Fatalf("a non-key: %d %s", code, errs.String())
	}
	if code := runBackupKey(context.Background(), nil, nil, &out, &errs); code != 2 {
		t.Fatalf("no subcommand: %d", code)
	}
}
