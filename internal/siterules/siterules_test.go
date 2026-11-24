package siterules

import (
	"errors"
	"strings"
	"testing"
)

func TestClean(t *testing.T) {
	cases := []struct {
		name    string
		path    string
		want    string
		refused bool
	}{
		{name: "a plain file", path: "index.html", want: "index.html"},
		{name: "a leading ./ is dropped", path: "./index.html", want: "index.html"},
		{name: "a nested file", path: "assets/app.js", want: "assets/app.js"},
		{name: "a directory entry", path: "assets/", want: "assets"},
		{name: ".well-known at the root", path: ".well-known/security.txt", want: ".well-known/security.txt"},
		{name: "a space", path: "my page.html", want: "my page.html"},
		{name: "non-ASCII letters", path: "città.html", want: "città.html"},
		{name: "absolute", path: "/index.html", refused: true},
		{name: "climbing out", path: "../x", refused: true},
		{name: "a dot segment", path: "a/./b", refused: true},
		{name: "an empty segment", path: "a//b", refused: true},
		{name: "a backslash", path: `a\b`, refused: true},
		{name: "a hidden file below the root", path: "assets/.env", refused: true},
		{name: "the reserved folder", path: "_sibilla/enter", refused: true},
		{name: "a control character", path: "a\x00b", refused: true},
		{name: "the root itself", path: "./", refused: true},
		{name: "a path over the limit", path: strings.Repeat("a", MaxPath+1), refused: true},
		{name: "a path at the limit", path: strings.Repeat("a", MaxPath), want: strings.Repeat("a", MaxPath)},
		{name: "a segment of dots", path: ".", refused: true},
		{name: "two dots", path: "..", refused: true},
		{name: "no name at all", path: "", refused: true},
		{name: "not UTF-8", path: "a\xffb", refused: true},
	}
	for _, one := range cases {
		t.Run(one.name, func(t *testing.T) {
			got, err := Clean(one.path)
			if one.refused {
				if err == nil {
					t.Fatalf("%q was accepted as %q", one.path, got)
				}
				var refusal *Refused
				if !errors.As(err, &refusal) {
					t.Fatalf("%q failed with %T, want a *Refused", one.path, err)
				}
				if refusal.Reason == "" {
					t.Errorf("%q was refused with no reason", one.path)
				}
				return
			}
			if err != nil {
				t.Fatalf("%q: %v", one.path, err)
			}
			if got != one.want {
				t.Errorf("%q became %q, want %q", one.path, got, one.want)
			}
		})
	}
}

// The messages the API answers with are the ones clients print, so a refusal
// names the path it is about.
func TestRefusedNamesThePath(t *testing.T) {
	_, err := Clean("assets/.env")
	if err == nil {
		t.Fatal("a dot file was accepted")
	}
	if !strings.Contains(err.Error(), "assets/.env") {
		t.Errorf("the message %q does not name the path", err.Error())
	}
}

// The API's messages talk about the archive it walks, and they do not change.
// The CLI's talk about the folder a person built, which is all they have.
func TestForPersonSaysTheSameRuleWithoutTheArchive(t *testing.T) {
	_, err := Clean("assets/.env")
	if err == nil {
		t.Fatal("a dot file was accepted")
	}
	var refusal *Refused
	if !errors.As(err, &refusal) {
		t.Fatalf("the refusal is %T", err)
	}
	if !strings.Contains(refusal.Error(), "the archive") {
		t.Errorf("the API's message is %q, which is not about an archive", refusal.Error())
	}
	if strings.Contains(refusal.ForPerson(), "archive") {
		t.Errorf("the CLI's message is %q, which talks about an archive", refusal.ForPerson())
	}
	if !strings.HasPrefix(refusal.ForPerson(), "assets/.env: ") {
		t.Errorf("the CLI's message is %q, which does not name the path first", refusal.ForPerson())
	}
}

// Every refusal has a message for a person, and none of them mentions the
// archive the person never made.
func TestEveryRefusalHasAWordingForAPerson(t *testing.T) {
	for _, path := range []string{
		"", "/index.html", `a\b`, "a\x00b", "a//b", "../x", "assets/.env",
		"_sibilla/enter", "a/./b", strings.Repeat("a", MaxPath+1), "a\xffb", "./",
	} {
		_, err := Clean(path)
		if err == nil {
			t.Errorf("%q was accepted", path)
			continue
		}
		var refusal *Refused
		if !errors.As(err, &refusal) {
			t.Errorf("%q failed with %T", path, err)
			continue
		}
		if refusal.Person == "" {
			t.Errorf("%q has no wording for a person", path)
		}
		if strings.Contains(refusal.ForPerson(), "archive") {
			t.Errorf("%q reads %q to a person, which talks about an archive", path, refusal.ForPerson())
		}
	}
}
