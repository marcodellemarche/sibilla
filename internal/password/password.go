// Package password hashes a password with argon2id and checks one against a
// stored hash. The stored form is the PHC string, so the parameters travel
// with the hash and can be raised later without a migration.
package password

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"

	"golang.org/x/crypto/argon2"
)

// Params are the argon2id cost parameters. The default is the minimum OWASP
// recommends for a password a person types: 19 MiB of memory, two passes, one
// lane.
type Params struct {
	Memory  uint32 // KiB
	Time    uint32
	Threads uint8
	SaltLen uint32
	KeyLen  uint32
}

// DefaultParams is what Hash uses.
var DefaultParams = Params{Memory: 19456, Time: 2, Threads: 1, SaltLen: 16, KeyLen: 32}

// ErrMismatch is a plaintext that does not match the hash.
var ErrMismatch = errors.New("password: the password does not match")

// ErrMalformed is an encoded hash this package did not write.
var ErrMalformed = errors.New("password: the encoded hash is not argon2id in PHC form")

// Hash encodes the password with DefaultParams.
func Hash(plaintext string) (string, error) {
	return hashWith(DefaultParams, plaintext)
}

func hashWith(params Params, plaintext string) (string, error) {
	if plaintext == "" {
		return "", errors.New("password: the password is empty")
	}
	salt := make([]byte, params.SaltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", fmt.Errorf("password: draw a salt: %w", err)
	}
	key := argon2.IDKey([]byte(plaintext), salt, params.Time, params.Memory, params.Threads, params.KeyLen)
	encode := base64.RawStdEncoding
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s",
		argon2.Version, params.Memory, params.Time, params.Threads,
		encode.EncodeToString(salt), encode.EncodeToString(key)), nil
}

// Verify reports whether the plaintext matches the encoded hash. A wrong
// password is ErrMismatch; a hash this package cannot read is ErrMalformed.
func Verify(encoded, plaintext string) error {
	params, salt, want, err := decode(encoded)
	if err != nil {
		return err
	}
	got := argon2.IDKey([]byte(plaintext), salt, params.Time, params.Memory, params.Threads, uint32(len(want)))
	if subtle.ConstantTimeCompare(got, want) != 1 {
		return ErrMismatch
	}
	return nil
}

func decode(encoded string) (Params, []byte, []byte, error) {
	// $argon2id$v=19$m=19456,t=2,p=1$<salt>$<key>
	parts := strings.Split(encoded, "$")
	if len(parts) != 6 || parts[0] != "" || parts[1] != "argon2id" {
		return Params{}, nil, nil, ErrMalformed
	}
	var version int
	if _, err := fmt.Sscanf(parts[2], "v=%d", &version); err != nil || version != argon2.Version {
		return Params{}, nil, nil, ErrMalformed
	}
	var params Params
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &params.Memory, &params.Time, &params.Threads); err != nil {
		return Params{}, nil, nil, ErrMalformed
	}
	encode := base64.RawStdEncoding
	salt, err := encode.DecodeString(parts[4])
	if err != nil {
		return Params{}, nil, nil, ErrMalformed
	}
	key, err := encode.DecodeString(parts[5])
	if err != nil || len(key) == 0 {
		return Params{}, nil, nil, ErrMalformed
	}
	params.SaltLen = uint32(len(salt))
	params.KeyLen = uint32(len(key))
	return params, salt, key, nil
}
