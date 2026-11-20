package password

import (
	"errors"
	"strings"
	"testing"
)

func TestHashAndVerify(t *testing.T) {
	encoded, err := Hash("correct horse battery staple")
	if err != nil {
		t.Fatalf("hash: %v", err)
	}
	if !strings.HasPrefix(encoded, "$argon2id$v=19$") {
		t.Fatalf("the hash %q is not argon2id in PHC form", encoded)
	}
	if strings.Contains(encoded, "correct horse") {
		t.Fatalf("the hash carries the plaintext")
	}
	if err := Verify(encoded, "correct horse battery staple"); err != nil {
		t.Fatalf("verify the right password: %v", err)
	}
	if err := Verify(encoded, "correct horse battery stapl"); !errors.Is(err, ErrMismatch) {
		t.Fatalf("verify a wrong password = %v, want ErrMismatch", err)
	}
}

func TestHashIsSalted(t *testing.T) {
	first, err := Hash("same password")
	if err != nil {
		t.Fatalf("hash: %v", err)
	}
	second, err := Hash("same password")
	if err != nil {
		t.Fatalf("hash: %v", err)
	}
	if first == second {
		t.Fatalf("two hashes of one password are the same: no salt")
	}
	for _, encoded := range []string{first, second} {
		if err := Verify(encoded, "same password"); err != nil {
			t.Fatalf("verify %q: %v", encoded, err)
		}
	}
}

func TestVerifyRefusesWhatItDidNotWrite(t *testing.T) {
	for _, encoded := range []string{
		"",
		"plain text",
		"$2a$10$abcdefghijklmnopqrstuv",
		"$argon2i$v=19$m=19456,t=2,p=1$c2FsdA$a2V5",
		"$argon2id$v=16$m=19456,t=2,p=1$c2FsdA$a2V5",
		"$argon2id$v=19$m=19456,t=2,p=1$not base64$a2V5",
		"$argon2id$v=19$m=19456,t=2,p=1$c2FsdA$",
	} {
		if err := Verify(encoded, "anything"); !errors.Is(err, ErrMalformed) {
			t.Errorf("verify %q = %v, want ErrMalformed", encoded, err)
		}
	}
}

func TestHashRefusesAnEmptyPassword(t *testing.T) {
	if _, err := Hash(""); err == nil {
		t.Fatalf("an empty password was hashed")
	}
}
