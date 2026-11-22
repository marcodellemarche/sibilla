package main

import (
	"crypto/sha256"
	"fmt"

	"github.com/google/uuid"
)

// The stable ids of a project's keys: UUIDv8 (RFC 9562) built from 16 bytes
// of SHA-256 over a fixed label, the project's ref and the key's own identity.
// The same project always answers the same ids, two projects never share one.

// keyIDs are the identities the fixed label is combined with.
const keyIDLabel = "sibilla/key-id/v1"

// apiKeyID is a publishable or secret key's identity: its type.
func apiKeyID(ref, keyType string) uuid.UUID {
	return derivedUUID(keyIDLabel, ref, keyType)
}

// signingKeyID is a signing key's identity: the ES256 key's kid, or the word
// "legacy" for the HS256 one.
func signingKeyID(ref, identity string) uuid.UUID {
	return derivedUUID(keyIDLabel, ref, identity)
}

// derivedUUID builds the id: the first 16 bytes of the SHA-256 over the
// label, the ref and the identity, with the version bits set to 8 and the
// variant bits to 10.
func derivedUUID(label, ref, identity string) uuid.UUID {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s\x00%s\x00%s", label, ref, identity)))
	var id uuid.UUID
	copy(id[:], sum[:16])
	id[6] = (id[6] & 0x0f) | 0x80 // version 8, RFC 9562
	id[8] = (id[8] & 0x3f) | 0x80 // variant 10
	return id
}
