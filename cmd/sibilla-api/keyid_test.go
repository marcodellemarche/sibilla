package main

import (
	"regexp"
	"testing"

	"github.com/google/uuid"
)

// The Management API's SigningKey pattern: a UUID whose version nibble is
// 1 to 8 and whose variant nibble is 8, 9, a or b.
var uuidPattern = regexp.MustCompile(
	`^[0-9a-f]{8}-[0-9a-f]{4}-[1-8][0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

func TestKeyIDs(t *testing.T) {
	publishable := apiKeyID("abcdefghijklmnopqrst", "publishable")
	secret := apiKeyID("abcdefghijklmnopqrst", "secret")
	ecKey := signingKeyID("abcdefghijklmnopqrst", "0123456789abcdef")
	legacy := signingKeyID("abcdefghijklmnopqrst", "legacy")

	ids := map[string]uuid.UUID{
		"publishable": publishable,
		"secret":      secret,
		"es256":       ecKey,
		"legacy":      legacy,
	}
	// Every id is distinct, and so is the same identity of another project.
	for name, id := range ids {
		if !uuidPattern.MatchString(id.String()) {
			t.Errorf("the %s id %s does not match the spec's UUID pattern", name, id)
		}
		for other, another := range ids {
			if other != name && id == another {
				t.Errorf("the %s and %s ids are both %s", name, other, id)
			}
		}
	}
	if publishable == apiKeyID("tsrqponmlkjihgfe", "publishable") {
		t.Error("two projects share a publishable key id")
	}
	if ecKey == signingKeyID("tsrqponmlkjihgfe", "0123456789abcdef") {
		t.Error("two projects share a signing key id")
	}
	if legacy == signingKeyID("tsrqponmlkjihgfe", "legacy") {
		t.Error("two projects share the legacy signing key id")
	}

	// The version nibble is 8 and the variant nibble one of 8, 9, a, b, as
	// the derivation sets them.
	for name, id := range ids {
		version := (id[6] >> 4) & 0x0f
		if version != 8 {
			t.Errorf("the %s id %s has version %d, want 8", name, id, version)
		}
		variant := id[8] >> 6
		if variant != 2 {
			t.Errorf("the %s id %s has variant bits %d, want 10 (2)", name, id, variant)
		}
	}

	// The same project always answers the same ids.
	if publishable != apiKeyID("abcdefghijklmnopqrst", "publishable") ||
		secret != apiKeyID("abcdefghijklmnopqrst", "secret") ||
		ecKey != signingKeyID("abcdefghijklmnopqrst", "0123456789abcdef") ||
		legacy != signingKeyID("abcdefghijklmnopqrst", "legacy") {
		t.Error("the same ref and identity derived two different ids")
	}
}
