package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"os/signal"
	"slices"
	"syscall"
	"time"

	"sibilla/internal/backup"
	"sibilla/internal/engine"
	"sibilla/internal/store"
)

// adminBackupKey is what the install runs when the backup key changes: the
// fingerprint of a key, and the wait for every project's backups to be on the
// install's key.
func adminBackupKey(args []string) {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	os.Exit(runBackupKey(ctx, args, os.Stdin, os.Stdout, os.Stderr))
}

func runBackupKey(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	usage := "usage: sibilla-api admin backup-key fingerprint < key.asc | wait [--key <fingerprint>] [--timeout 30m]"
	if len(args) == 0 {
		fmt.Fprintln(stderr, usage)
		return 2
	}
	switch args[0] {
	case "fingerprint":
		armored, err := io.ReadAll(io.LimitReader(stdin, 1<<20))
		if err == nil {
			var fingerprint string
			if fingerprint, err = backup.Fingerprint(armored); err == nil {
				fmt.Fprintln(stdout, fingerprint)
				return 0
			}
		}
		fmt.Fprintf(stderr, "admin backup-key fingerprint: %v\n", err)
		return 1
	case "wait":
		return runBackupKeyWait(ctx, args[1:], stdout, stderr)
	}
	fmt.Fprintln(stderr, usage)
	return 2
}

// exitOtherKey is the wait's exit when the API pod it ran in has another key:
// the caller tries again once the old pod is gone.
const exitOtherKey = 3

func runBackupKeyWait(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("sibilla-api admin backup-key wait", flag.ContinueOnError)
	flags.SetOutput(stderr)
	timeout := flags.Duration("timeout", 30*time.Minute, "how long to wait for every project")
	expected := flags.String("key", "", "the fingerprint the install expects; refused when this API runs with another key")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	config, err := FromEnv()
	if err != nil {
		fmt.Fprintf(stderr, "admin backup-key wait: %v\n", err)
		return 2
	}
	armored, ok := config.BackupSettings[backup.FilePublicKey]
	if !ok {
		fmt.Fprintln(stderr, "admin backup-key wait: this install has no backup settings")
		return 2
	}
	key, err := backup.Fingerprint(armored)
	if err != nil {
		fmt.Fprintf(stderr, "admin backup-key wait: the install's public key: %v\n", err)
		return 1
	}
	// A pod of the API from before the change still runs with the old key, and
	// every project would look done to it.
	if *expected != "" && *expected != key {
		fmt.Fprintf(stderr, "admin backup-key wait: this API runs with the key %s, not %s\n", backup.ShortKey(key), backup.ShortKey(*expected))
		return exitOtherKey
	}
	s, err := store.Open(ctx, config.DatabaseURL)
	if err != nil {
		fmt.Fprintf(stderr, "admin backup-key wait: %v\n", err)
		return 1
	}
	defer s.Close()
	eng, err := engine.New(engineConfig(config))
	if err != nil {
		fmt.Fprintf(stderr, "admin backup-key wait: %v\n", err)
		return 1
	}
	projects, err := s.ProjectsByStatus(ctx, store.ProjectHealthy, store.ProjectUpgrading)
	if err != nil {
		fmt.Fprintf(stderr, "admin backup-key wait: %v\n", err)
		return 1
	}
	refs := make([]string, 0, len(projects))
	for _, project := range projects {
		refs = append(refs, project.Ref)
	}
	fmt.Fprintf(stdout, "waiting for %d project(s) to have a full base backup and a copy of their keys with the key %s\n",
		len(refs), backup.ShortKey(key))
	left := waitRekeyed(ctx, refs, key, *timeout, 5*time.Second, eng.BackupStatus, stdout)
	if len(left) == 0 {
		return 0
	}
	for _, ref := range slices.Sorted(maps.Keys(left)) {
		fmt.Fprintf(stdout, "  %s: not done after %s: %s\n", ref, *timeout, left[ref])
	}
	return 1
}

// waitRekeyed asks each project's backups until they are on key or timeout
// passes, printing each project as it is done. It answers the ones that are
// not, with why.
func waitRekeyed(ctx context.Context, refs []string, key string, timeout, poll time.Duration,
	status func(context.Context, string) (engine.BackupStatus, error), out io.Writer) map[string]string {
	left := map[string]string{}
	for _, ref := range refs {
		left[ref] = "not asked yet"
	}
	deadline := time.Now().Add(timeout)
	for len(left) > 0 {
		for _, ref := range slices.Sorted(maps.Keys(left)) {
			answer, err := status(ctx, ref)
			if err != nil {
				left[ref] = err.Error()
				continue
			}
			done, reason := rekeyed(answer, key)
			if !done {
				left[ref] = reason
				continue
			}
			fmt.Fprintf(out, "  %s: base backup %s, keys %s\n", ref, answer.Status.BaseBackups.Newest, answer.Status.Bundle.Uploaded)
			delete(left, ref)
		}
		if len(left) == 0 || !time.Now().Add(poll).Before(deadline) {
			break
		}
		select {
		case <-ctx.Done():
			return left
		case <-time.After(poll):
		}
	}
	return left
}

// rekeyed says whether a project's newest base backup and copy of its keys are
// encrypted with key, and why not.
func rekeyed(answer engine.BackupStatus, key string) (bool, string) {
	switch {
	case !answer.Enabled:
		return false, "backups are off"
	case !answer.Reachable || answer.Status == nil:
		return false, answer.Problem
	}
	status := answer.Status
	switch {
	case status.Key != key:
		return false, fmt.Sprintf("the sidecar still encrypts with the key %s", backup.ShortKey(status.Key))
	case status.BaseBackups.Running:
		return false, "the full base backup is running"
	case status.BaseBackups.NewestKey != key:
		if status.BaseBackups.LastError != "" {
			return false, "the full base backup failed: " + status.BaseBackups.LastError
		}
		return false, "the full base backup has not started yet"
	case status.Bundle.Key != key:
		if status.Bundle.Problem != "" {
			return false, "the copy of the keys failed: " + status.Bundle.Problem
		}
		return false, "the copy of the keys is not uploaded yet"
	}
	return true, ""
}
