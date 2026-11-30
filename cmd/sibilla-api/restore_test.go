package main

import (
	"bytes"
	"io"
	"strings"
	"testing"

	"github.com/ProtonMail/go-crypto/openpgp"
	"github.com/ProtonMail/go-crypto/openpgp/armor"

	"sibilla/internal/store"
)

const intoRef = "abcdefghijklmnopqrst"

func armoredPrivateKey(t *testing.T) string {
	t.Helper()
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
	return private.String()
}

func TestParseRestoreInto(t *testing.T) {
	key := armoredPrivateKey(t)
	parse := func(args ...string) (restoreOptions, error) {
		return parseRestore(append(args, "--to", "latest", "--key", "-"), strings.NewReader(key), io.Discard)
	}

	options, err := parse("--into", intoRef)
	if err != nil || !options.into || options.source != intoRef {
		t.Fatalf("--into = %+v, %v, want the ref as its own source", options, err)
	}
	if options, err := parse("--into", intoRef, "--project", intoRef); err != nil || !options.into {
		t.Fatalf("--into with the same --project = %v", err)
	}
	for _, args := range [][]string{
		{"--into", intoRef, "--project", "zyxwvutsrqponmlkjihg"},
		{"--into", intoRef, "--org", "acme"},
		{"--into", intoRef, "--name", "other"},
		{"--into", "NotARef"},
	} {
		if _, err := parse(args...); err == nil {
			t.Errorf("%v was accepted", args)
		}
	}
	if options, err := parse("--project", intoRef); err != nil || options.into {
		t.Fatalf("--project alone = %+v, %v, want a restore into a new project", options, err)
	}
}

func TestIntoRefusal(t *testing.T) {
	project := func(status store.ProjectStatus, generation int) store.Project {
		return store.Project{Ref: intoRef, Status: status, BackendGeneration: generation}
	}
	for _, ok := range []store.Project{project(store.ProjectAwaitingRestore, 1), project(store.ProjectNoBackend, 2)} {
		if refusal := intoRefusal(ok, false); refusal != "" {
			t.Errorf("%s refused: %s", ok.Status, refusal)
		}
	}
	cases := []struct {
		project store.Project
		present bool
		want    string
	}{
		{project(store.ProjectHealthy, 1), true, "is healthy: a restore goes into the ref of a project awaiting one"},
		{project(store.ProjectDeleting, 1), false, "is deleting"},
		{project(store.ProjectNoBackend, 0), false, "never had a backend"},
		{project(store.ProjectAwaitingRestore, 1), true, "has a stack in the cluster"},
	}
	for _, c := range cases {
		if refusal := intoRefusal(c.project, c.present); !strings.Contains(refusal, c.want) {
			t.Errorf("%s with a stack %v: %q, want %q", c.project.Status, c.present, refusal, c.want)
		}
	}
}
