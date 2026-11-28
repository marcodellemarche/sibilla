package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"sibilla/internal/password"
	"sibilla/internal/store"
)

// consoleTokenTTL is how long the token a sign-in answers stays valid. The
// console is the only caller of these routes.
const consoleTokenTTL = 12 * time.Hour

// consoleTokenName is the name of the token a sign-in issues, so a user can
// tell the console's tokens apart from the ones they made for a script.
const consoleTokenName = "console"

// signInBody is what the console posts to sign in.
type signInBody struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

// signInResponse is the token a sign-in answers with. It is the only place the
// plaintext of a console token appears besides the console's own session.
type signInResponse struct {
	AccessToken string    `json:"access_token"`
	TokenName   string    `json:"token_name"`
	ExpiresAt   time.Time `json:"expires_at"`
	User        struct {
		ID    string `json:"id"`
		Email string `json:"email"`
	} `json:"user"`
}

// signInError is the one message an unknown email and a wrong password share,
// so the route says nothing about which accounts exist.
const signInError = "the email or the password is not correct"

// dummyHash is verified against when the email is unknown, so a sign-in for an
// address that does not exist costs about what a wrong password costs.
var dummyHash = mustHash("sibilla dummy password")

func mustHash(plaintext string) string {
	hash, err := password.Hash(plaintext)
	if err != nil {
		panic(err)
	}
	return hash
}

func (a *api) handleSignIn(w http.ResponseWriter, r *http.Request) {
	var body signInBody
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "the request body is not valid JSON")
		return
	}
	email := strings.TrimSpace(body.Email)
	if email == "" || body.Password == "" {
		writeError(w, http.StatusBadRequest, "email and password are required")
		return
	}

	// Both refusals come before the password is hashed, so a flood costs no
	// argon2id.
	address := a.trustedProxies.From(r)
	if wait, first := a.signInLimiter.attempt(address); wait > 0 {
		if first {
			a.logger.Printf("sign-in throttled: %s tried more than %d sign-ins in a minute, the last for %q",
				address, a.signInLimiter.limits.attemptsPerMinute, email)
		}
		refuseTooMany(w, wait, "too many sign-ins from this address")
		return
	}
	if wait := a.signInLimiter.locked(email); wait > 0 {
		refuseTooMany(w, wait, "too many failed sign-ins for this email")
		return
	}

	user, hash, err := a.backend.PasswordHash(r.Context(), email)
	switch {
	case errors.Is(err, store.ErrNotFound):
		_ = password.Verify(dummyHash, body.Password)
		a.refuseSignIn(w, r, email, address, "unknown email")
		return
	case err != nil:
		a.logger.Printf("read the password hash of a user: %v", err)
		writeError(w, http.StatusInternalServerError, "cannot sign in right now")
		return
	case hash == "":
		_ = password.Verify(dummyHash, body.Password)
		a.refuseSignIn(w, r, email, address, "no password")
		return
	}

	if err := password.Verify(hash, body.Password); err != nil {
		if !errors.Is(err, password.ErrMismatch) {
			a.logger.Printf("verify a password: %v", err)
		}
		a.refuseSignIn(w, r, email, address, "wrong password")
		return
	}

	a.signInLimiter.succeeded(email)
	expiresAt := time.Now().Add(consoleTokenTTL).UTC()
	_, plaintext, err := a.backend.IssueToken(r.Context(), store.Actor{UserID: user.ID}, store.IssueTokenParams{
		UserID:    user.ID,
		Name:      consoleTokenName,
		ExpiresAt: &expiresAt,
	})
	if err != nil {
		a.logger.Printf("issue a console token: %v", err)
		writeError(w, http.StatusInternalServerError, "cannot sign in right now")
		return
	}
	if err := a.backend.RecordSignIn(r.Context(), store.Actor{UserID: user.ID}); err != nil {
		a.logger.Printf("record a sign-in: %v", err)
	}

	response := signInResponse{AccessToken: plaintext, TokenName: consoleTokenName, ExpiresAt: expiresAt}
	response.User.ID = user.ID.String()
	response.User.Email = user.Email
	writeJSON(w, http.StatusOK, response)
}

// refuseSignIn answers the one 401 every refusal shares, records the attempt
// and counts it against the email. The reason goes to the audit log, the
// password nowhere.
func (a *api) refuseSignIn(w http.ResponseWriter, r *http.Request, email string, address netip.Addr, reason string) {
	if err := a.backend.RecordFailedSignIn(r.Context(), email, reason); err != nil {
		a.logger.Printf("record a failed sign-in: %v", err)
	}
	if lockout := a.signInLimiter.failed(email); lockout > 0 {
		a.logger.Printf("sign-in locked: %q is locked for %s after %d failed sign-ins, the last from %s",
			email, lockout, a.signInLimiter.limits.maxFailures, address)
	}
	writeError(w, http.StatusUnauthorized, signInError)
}

// refuseTooMany answers 429 with the wait in Retry-After and in the message,
// in minutes, which is what the console's form shows.
func refuseTooMany(w http.ResponseWriter, wait time.Duration, why string) {
	seconds := int(math.Ceil(wait.Seconds()))
	minutes := (seconds + 59) / 60
	unit := "minutes"
	if minutes == 1 {
		unit = "minute"
	}
	w.Header().Set("Retry-After", strconv.Itoa(seconds))
	writeError(w, http.StatusTooManyRequests, fmt.Sprintf("%s: try again in %d %s", why, minutes, unit))
}

// handleSignOut revokes the token the request came with, which is the console's
// session token. Signing out twice is not an error: the second call is already
// refused by withToken.
func (a *api) handleSignOut(w http.ResponseWriter, r *http.Request, user store.User, token store.AccessToken) {
	if err := a.backend.RevokeToken(r.Context(), store.Actor{UserID: user.ID, TokenID: token.ID}, token.ID); err != nil {
		a.logger.Printf("revoke the console token %s: %v", token.ID, err)
		writeError(w, http.StatusInternalServerError, "cannot sign out right now")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"message": "signed out"})
}

// accessTokenResponse is one element of the token list. It never carries the
// token itself, which exists in plaintext only in the create answer.
type accessTokenResponse struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	CreatedAt  time.Time  `json:"created_at"`
	LastUsedAt *time.Time `json:"last_used_at"`
	ExpiresAt  *time.Time `json:"expires_at"`
	RevokedAt  *time.Time `json:"revoked_at"`
}

func renderAccessToken(token store.AccessToken) accessTokenResponse {
	return accessTokenResponse{
		ID:         token.ID.String(),
		Name:       token.Name,
		CreatedAt:  token.CreatedAt.UTC(),
		LastUsedAt: utcPointer(token.LastUsedAt),
		ExpiresAt:  utcPointer(token.ExpiresAt),
		RevokedAt:  utcPointer(token.RevokedAt),
	}
}

func utcPointer(at *time.Time) *time.Time {
	if at == nil {
		return nil
	}
	utc := at.UTC()
	return &utc
}

func (a *api) handleAccessTokensList(w http.ResponseWriter, r *http.Request, user store.User) {
	tokens, err := a.backend.TokensForUser(r.Context(), user.ID)
	if err != nil {
		a.logger.Printf("list the tokens of a user: %v", err)
		writeError(w, http.StatusInternalServerError, "cannot read the access tokens")
		return
	}
	response := make([]accessTokenResponse, 0, len(tokens))
	for _, token := range tokens {
		response = append(response, renderAccessToken(token))
	}
	writeJSON(w, http.StatusOK, response)
}

// createAccessTokenBody is what the console posts to make a token. The expiry
// is optional; a token without one lives until it is revoked.
type createAccessTokenBody struct {
	Name           string `json:"name"`
	ExpiresInHours int    `json:"expires_in_hours"`
}

// createAccessTokenResponse is the one answer that carries the plaintext.
type createAccessTokenResponse struct {
	accessTokenResponse
	AccessToken string `json:"access_token"`
}

func (a *api) handleAccessTokenCreate(w http.ResponseWriter, r *http.Request, user store.User) {
	var body createAccessTokenBody
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "the request body is not valid JSON")
		return
	}
	body.Name = strings.TrimSpace(body.Name)
	if body.Name == "" {
		writeError(w, http.StatusBadRequest, "a token needs a name")
		return
	}
	if body.ExpiresInHours < 0 || body.ExpiresInHours > 24*365 {
		writeError(w, http.StatusBadRequest, "expires_in_hours must be between 0 and 8760")
		return
	}
	params := store.IssueTokenParams{UserID: user.ID, Name: body.Name}
	if body.ExpiresInHours > 0 {
		expiresAt := time.Now().Add(time.Duration(body.ExpiresInHours) * time.Hour).UTC()
		params.ExpiresAt = &expiresAt
	}
	token, plaintext, err := a.backend.IssueToken(r.Context(), store.Actor{UserID: user.ID}, params)
	if err != nil {
		if errors.Is(err, store.ErrInvalidInput) {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		a.logger.Printf("issue a token for a user: %v", err)
		writeError(w, http.StatusInternalServerError, "cannot create the access token")
		return
	}
	writeJSON(w, http.StatusCreated, createAccessTokenResponse{
		accessTokenResponse: renderAccessToken(token),
		AccessToken:         plaintext,
	})
}

// handleAccessTokenRevoke revokes one of the caller's own tokens. Another
// user's token is 404, the same as one that does not exist, so an id does not
// say whether it belongs to somebody.
func (a *api) handleAccessTokenRevoke(w http.ResponseWriter, r *http.Request, user store.User) {
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusNotFound, "access token not found")
		return
	}
	err = a.backend.RevokeToken(r.Context(), store.Actor{UserID: user.ID}, id)
	switch {
	case errors.Is(err, store.ErrNotFound), errors.Is(err, store.ErrNotAllowed):
		writeError(w, http.StatusNotFound, "access token not found")
		return
	case err != nil:
		a.logger.Printf("revoke a token: %v", err)
		writeError(w, http.StatusInternalServerError, "cannot revoke the access token")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"message": "revoked"})
}
