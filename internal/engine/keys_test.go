package engine

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

// operatorJWTKeys builds a jwt-keys value the way the operator's helper does:
// the EC private JWK first, the HS256 secret as an oct JWK second.
func operatorJWTKeys(t *testing.T, jwtSecret, kid string) string {
	t.Helper()
	private, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate a P-256 key: %v", err)
	}
	x := base64.RawURLEncoding.EncodeToString(private.X.FillBytes(make([]byte, 32)))
	y := base64.RawURLEncoding.EncodeToString(private.Y.FillBytes(make([]byte, 32)))
	raw, err := private.Bytes()
	if err != nil {
		t.Fatalf("encode the private key: %v", err)
	}
	d := base64.RawURLEncoding.EncodeToString(raw)
	return fmt.Sprintf(
		`[{"kty":"EC","kid":%q,"use":"sig","key_ops":["sign","verify"],"alg":"ES256","ext":true,"crv":"P-256","x":%q,"y":%q,"d":%q},{"kty":"oct","k":%q,"alg":"HS256"}]`,
		kid, x, y, d, base64.RawURLEncoding.EncodeToString([]byte(jwtSecret)))
}

func TestParseSigningKeys(t *testing.T) {
	jwtSecret := "an HS256 secret nobody may see"
	kid := strings.Repeat("ab", 16)
	value := operatorJWTKeys(t, jwtSecret, kid)
	keys, err := parseSigningKeys(value)
	if err != nil {
		t.Fatalf("parseSigningKeys: %v", err)
	}
	if len(keys) != 2 {
		t.Fatalf("got %d keys, want 2: %+v", len(keys), keys)
	}

	ec, oct := keys[0], keys[1]
	if ec.KeyID != kid || ec.Algorithm != "ES256" {
		t.Fatalf("the EC key is %q/%q, want %q/ES256", ec.KeyID, ec.Algorithm, kid)
	}
	if oct.KeyID != "legacy" || oct.Algorithm != "HS256" || oct.PublicJWK != nil {
		t.Fatalf("the oct key is %+v, want legacy/HS256 with no JWK", oct)
	}

	// Nothing of the answer may leak a private or symmetric value: not
	// the private key, not the HS256 secret, not even a member named "d"
	// or "k".
	whole, err := json.Marshal(keys)
	if err != nil {
		t.Fatalf("marshal the parsed keys: %v", err)
	}
	for bad, name := range map[string]string{
		jwtSecret: "the HS256 secret",
		`"k":`:    "a k member",
		`"d":`:    "a d member",
		`"ext":`:  "the ext member",
		`"sign":`: "the sign key_op",
	} {
		if strings.Contains(string(whole), bad) {
			t.Errorf("the parsed keys contain %s: %s", name, whole)
		}
	}

	var public map[string]any
	if err := json.Unmarshal(ec.PublicJWK, &public); err != nil {
		t.Fatalf("the EC public JWK is not JSON: %v (%s)", err, ec.PublicJWK)
	}
	// The public part the answer keeps: kty, crv, x, y, kid, alg, use and
	// key_ops verify only. Every member of the input that is not one of
	// them was dropped on purpose.
	want := map[string]any{
		"kty": "EC",
		"crv": "P-256",
		"kid": kid,
		"alg": "ES256",
		"use": "sig",
	}
	for name, value := range want {
		if public[name] != value {
			t.Errorf("the EC public JWK has %s = %v, want %v", name, public[name], value)
		}
	}
	if ops, ok := public["key_ops"].([]any); !ok || len(ops) != 1 || ops[0] != "verify" {
		t.Errorf("the EC public JWK has key_ops %v, want [verify]", public["key_ops"])
	}
	// The kept coordinates are the input's own x and y.
	var input []map[string]json.RawMessage
	if err := json.Unmarshal([]byte(value), &input); err != nil {
		t.Fatalf("unmarshal the input: %v", err)
	}
	if rawString(input[0]["x"]) != public["x"] || rawString(input[0]["y"]) != public["y"] {
		t.Errorf("the public JWK keeps coordinates %v/%v, want the input's x and y",
			public["x"], public["y"])
	}
}

func TestParseSigningKeysRefusesBrokenInput(t *testing.T) {
	for name, value := range map[string]string{
		"empty":           ``,
		"not JSON":        `nonsense`,
		"not an array":    `{"keys": []}`,
		"an empty array":  `[]`,
		"unsupported kty": `[{"kty": "RSA"}]`,
		"no kid":          fmt.Sprintf(`[{"kty":"EC","crv":"P-256","x":%q,"y":%q}]`, strings.Repeat("A", 43), strings.Repeat("A", 43)),
		"a wrong curve": fmt.Sprintf(
			`[{"kty":"EC","kid":"k","crv":"P-384","x":%q,"y":%q}]`,
			base64.RawURLEncoding.EncodeToString(make([]byte, 48)),
			base64.RawURLEncoding.EncodeToString(make([]byte, 48))),
		"a point off the curve": fmt.Sprintf(
			`[{"kty":"EC","kid":"k","crv":"P-256","x":%q,"y":%q}]`,
			base64.RawURLEncoding.EncodeToString(make([]byte, 32)),
			base64.RawURLEncoding.EncodeToString(make([]byte, 32))),
		"short coordinates": fmt.Sprintf(
			`[{"kty":"EC","kid":"k","crv":"P-256","x":%q,"y":%q}]`,
			base64.RawURLEncoding.EncodeToString(make([]byte, 8)),
			base64.RawURLEncoding.EncodeToString(make([]byte, 8))),
	} {
		if _, err := parseSigningKeys(value); err == nil {
			t.Errorf("%s: parseSigningKeys accepted %s", name, value)
		}
	}
}
