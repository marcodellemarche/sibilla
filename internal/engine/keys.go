package engine

import (
	"context"
	"crypto/ecdh"
	"encoding/base64"
	"encoding/json"
	"fmt"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// Keys is what a project's clients and its database need.
type Keys struct {
	PublishableKey string
	SecretKey      string
	// AnonKey and ServiceKey are the legacy HS256 JWTs, which the CLI's link
	// reads and older clients send as the apikey header.
	AnonKey    string
	ServiceKey string
	JWTSecret  string
	DBPassword string
	// CreatedAt is when the operator wrote the jwt secret, which is when the
	// project's keys started to exist.
	CreatedAt metav1.Time
	// SigningKeys are the project's signing keys, the ES256 one and the HS256
	// one, in that order. Never a private value: the parser strips "d" and
	// keeps nothing of the symmetric key.
	SigningKeys []SigningKey
}

// SigningKey is one of the keys the project's tokens are signed with. The HS256
// secret never reaches this type: it is represented by its existence only.
type SigningKey struct {
	// KeyID is the JWK's kid. The symmetric key has none, so it keeps the
	// fixed word "legacy", which is also what identifies it on the API.
	KeyID string
	// Algorithm is the JWK's alg, "ES256" or "HS256".
	Algorithm string
	// PublicJWK is the public part of an asymmetric key, or nil for a
	// symmetric one. It carries kty, crv, x, y, kid, alg, use and key_ops and
	// never "d".
	PublicJWK json.RawMessage
}

// Keys reads a project's keys from the secrets the operator generates. It is
// an error when the project is not ready enough for them to be there.
func (e *Engine) Keys(ctx context.Context, ref string) (Keys, error) {
	if err := ValidateRef(ref); err != nil {
		return Keys{}, err
	}

	keySecret, err := e.clientset.CoreV1().Secrets(ref).Get(ctx, e.keySecretName(ref), metav1.GetOptions{})
	if err != nil {
		return Keys{}, fmt.Errorf("engine: read the keys of %s: %w", ref, describeSecretError(err))
	}
	authSecret, err := e.clientset.CoreV1().Secrets(ref).Get(ctx, e.authSecretName(ref), metav1.GetOptions{})
	if err != nil {
		return Keys{}, fmt.Errorf("engine: read the database password of %s: %w", ref, describeSecretError(err))
	}

	signingKeys, err := parseSigningKeys(secretString(keySecret.Data["jwt-keys"]))
	if err != nil {
		return Keys{}, fmt.Errorf("engine: read the signing keys of %s: %w", ref, err)
	}

	keys := Keys{
		PublishableKey: secretString(keySecret.Data["publishable-key"]),
		SecretKey:      secretString(keySecret.Data["secret-key"]),
		AnonKey:        secretString(keySecret.Data["anon-key"]),
		ServiceKey:     secretString(keySecret.Data["service-key"]),
		JWTSecret:      secretString(keySecret.Data["jwt-secret"]),
		DBPassword:     secretString(authSecret.Data["password"]),
		CreatedAt:      keySecret.CreationTimestamp,
		SigningKeys:    signingKeys,
	}
	for name, value := range map[string]string{
		"publishable-key": keys.PublishableKey,
		"secret-key":      keys.SecretKey,
		"anon-key":        keys.AnonKey,
		"service-key":     keys.ServiceKey,
		"jwt-secret":      keys.JWTSecret,
		"password":        keys.DBPassword,
	} {
		if value == "" {
			return Keys{}, fmt.Errorf("engine: project %s has an empty %s", ref, name)
		}
	}
	if len(signingKeys) == 0 {
		return Keys{}, fmt.Errorf("engine: project %s has no signing keys", ref)
	}
	return keys, nil
}

// describeSecretError turns "the secret is not there yet" into something a
// caller can act on.
func describeSecretError(err error) error {
	if apierrors.IsNotFound(err) {
		return fmt.Errorf("not generated yet: %w", err)
	}
	return err
}

// parseSigningKeys reads the jwt-keys Secret entry the operator writes: the
// ES256 private key and the HS256 secret as an oct key. Only the public part
// of the EC key survives; of the oct key, nothing but its existence.
func parseSigningKeys(value string) ([]SigningKey, error) {
	if value == "" {
		return nil, fmt.Errorf("the secret carries no jwt-keys")
	}
	var jwks []map[string]json.RawMessage
	if err := json.Unmarshal([]byte(value), &jwks); err != nil {
		return nil, fmt.Errorf("the jwt-keys entry is not a JSON array of JWKs: %w", err)
	}
	if len(jwks) == 0 {
		return nil, fmt.Errorf("the jwt-keys entry holds no key")
	}
	keys := make([]SigningKey, 0, len(jwks))
	for _, jwk := range jwks {
		key, err := parseSigningKey(jwk)
		if err != nil {
			return nil, err
		}
		keys = append(keys, key)
	}
	return keys, nil
}

// parseSigningKey keeps what one JWK of the jwt-keys array is allowed to say.
func parseSigningKey(jwk map[string]json.RawMessage) (SigningKey, error) {
	kty := rawString(jwk["kty"])
	switch kty {
	case "EC":
		return parseECKey(jwk)
	case "oct":
		// The symmetric key's k is the HS256 secret itself: it stays in the
		// Secret and goes nowhere else.
		return SigningKey{KeyID: "legacy", Algorithm: rawString(jwk["alg"])}, nil
	default:
		return SigningKey{}, fmt.Errorf("a JWK of an unsupported type %q", kty)
	}
}

// parseECKey keeps the public part of the EC key and refuses one whose x, y
// or crv does not name a P-256 point, so a broken entry cannot be published
// as a verification key.
func parseECKey(jwk map[string]json.RawMessage) (SigningKey, error) {
	kid := rawString(jwk["kid"])
	if kid == "" {
		return SigningKey{}, fmt.Errorf("the EC JWK carries no kid")
	}
	crv := rawString(jwk["crv"])
	if crv != "P-256" {
		return SigningKey{}, fmt.Errorf("the EC JWK of %s is on %q, not P-256", kid, crv)
	}
	x, err := decodeCoordinate(jwk["x"], "x")
	if err != nil {
		return SigningKey{}, err
	}
	y, err := decodeCoordinate(jwk["y"], "y")
	if err != nil {
		return SigningKey{}, err
	}
	// A point that is not on the curve is not a key anyone can verify with;
	// the ecdh constructor takes the uncompressed-point form and answers the
	// same error for a wrong length and for a point off the curve.
	point := append([]byte{0x04}, append(x, y...)...)
	if _, err := ecdh.P256().NewPublicKey(point); err != nil {
		return SigningKey{}, fmt.Errorf("the EC JWK of %s does not name a P-256 point: %w", kid, err)
	}

	// Built member by member, so a field of the input we do not know (such
	// as "d", "ext" or anything a newer operator may add) never reaches the
	// answer.
	public := map[string]any{
		"kty":     "EC",
		"crv":     "P-256",
		"x":       rawString(jwk["x"]),
		"y":       rawString(jwk["y"]),
		"kid":     kid,
		"alg":     rawString(jwk["alg"]),
		"use":     "sig",
		"key_ops": []string{"verify"},
	}
	encoded, err := json.Marshal(public)
	if err != nil {
		return SigningKey{}, err
	}
	return SigningKey{
		KeyID:     kid,
		Algorithm: rawString(jwk["alg"]),
		PublicJWK: encoded,
	}, nil
}

// decodeCoordinate reads a P-256 coordinate of a JWK: base64url without
// padding, 32 bytes.
func decodeCoordinate(raw json.RawMessage, name string) ([]byte, error) {
	text := rawString(raw)
	decoded, err := base64.RawURLEncoding.DecodeString(text)
	if err != nil {
		return nil, fmt.Errorf("the %s of the EC JWK is not base64url: %w", name, err)
	}
	if len(decoded) != 32 {
		return nil, fmt.Errorf("the %s of the EC JWK is %d bytes, want 32", name, len(decoded))
	}
	return decoded, nil
}

// rawString reads a JSON member that must be a string, as a string.
func rawString(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var text string
	if err := json.Unmarshal(raw, &text); err != nil {
		return ""
	}
	return text
}
