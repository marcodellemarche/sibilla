package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strings"
)

// The allow list of the platform API: the only method and path a page of the
// application can reach, and the session's token is what reaches it. Nothing
// else is forwarded, whatever it is.

// route is one path the browser may reach through the console, and the methods
// it takes there. A pattern is anchored, so a trailing segment never lets a
// longer path through.
type route struct {
	pattern *regexp.Regexp
	methods []string
}

func routeOf(pattern string, methods ...string) route {
	return route{pattern: regexp.MustCompile(`^` + pattern + `$`), methods: methods}
}

// ref is a project's ref: 20 lower case letters and digits, which is what the
// API mints. The allow list takes the shape, not "any segment", so a path that
// is not a project's does not become one here.
const refPattern = `[a-z0-9]{20}`

// refShape is a ref on its own, for the routes the allow list does not cover: a
// segment of any other shape never becomes a project here either.
var refShape = regexp.MustCompile(`^` + refPattern + `$`)

// tokenIDPattern is a token's id: the version-4 UUID the API mints and renders,
// in lower case. A segment of any other shape is not a token's.
const tokenIDPattern = `[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`

// hostPattern is a custom domain as the API keeps it: lower case letters,
// digits, hyphens and dots, starting and ending with a letter or a digit.
const hostPattern = `[a-z0-9]([a-z0-9.-]{0,251}[a-z0-9])?`

var allowedRoutes = []route{
	routeOf(`/v1/organizations`, http.MethodGet),
	routeOf(`/v1/projects`, http.MethodGet, http.MethodPost),
	routeOf(`/v1/projects/`+refPattern, http.MethodGet, http.MethodDelete),
	routeOf(`/v1/projects/`+refPattern+`/api-keys`, http.MethodGet),
	routeOf(`/v1/projects/`+refPattern+`/config/auth`, http.MethodGet, http.MethodPatch),
	routeOf(`/v1/projects/`+refPattern+`/secrets`, http.MethodGet, http.MethodPost, http.MethodDelete),
	routeOf(`/v1/projects/`+refPattern+`/functions`, http.MethodGet),
	routeOf(`/platform/projects/`+refPattern+`/site`, http.MethodGet),
	routeOf(`/platform/projects/`+refPattern+`/backups`, http.MethodGet),
	routeOf(`/platform/projects/`+refPattern+`/backend`, http.MethodPost, http.MethodDelete),
	routeOf(`/platform/projects/`+refPattern+`/site/rollback`, http.MethodPost),
	routeOf(`/platform/projects/`+refPattern+`/site/domains`, http.MethodGet, http.MethodPost),
	routeOf(`/platform/projects/`+refPattern+`/site/domains/`+hostPattern, http.MethodDelete),
	routeOf(`/platform/projects/`+refPattern+`/app/env`, http.MethodGet, http.MethodPut),
	routeOf(`/platform/projects/`+refPattern+`/app/registry`, http.MethodGet, http.MethodPut, http.MethodDelete),
	routeOf(`/platform/projects/`+refPattern+`/app/logs`, http.MethodGet),
	routeOf(`/platform/access-tokens`, http.MethodGet, http.MethodPost),
	routeOf(`/platform/access-tokens/`+tokenIDPattern, http.MethodDelete),
}

// maxAPIRequest and maxAPIAnswer bound the two bodies: the largest write of ours
// is a project's mail templates, which the API takes up to 1 MiB of, and an
// answer is a list of projects or keys.
const (
	maxAPIRequest = 1 << 20
	maxAPIAnswer  = 4 << 20
)

// apiPathProblem says why a path is not one the console forwards, or "" when it
// is. It reads the escaped path: Go has already turned %2f into "/" in
// URL.Path, so the decoded one would match a path the browser never sent.
func apiPathProblem(method, escaped string) string {
	path, ok := strings.CutPrefix(escaped, "/api")
	if !ok || path == "" || path[0] != '/' {
		return "the path is not under /api/"
	}
	if reason := suspiciousPath(path); reason != "" {
		return reason
	}
	for _, entry := range allowedRoutes {
		if !entry.pattern.MatchString(path) {
			continue
		}
		for _, allowed := range entry.methods {
			if allowed == method {
				return ""
			}
		}
		return "this path does not take " + method
	}
	return "this path is not one the console forwards"
}

// suspiciousPath finds the shapes a forwarded path must never have: a dot
// segment, any percent sign, a backslash, an empty segment, a control character.
func suspiciousPath(path string) string {
	if path == "" || path[0] != '/' {
		return "the path does not start at the root"
	}
	if strings.Contains(path, "%") {
		return "the path carries a percent escape"
	}
	if strings.Contains(path, "\\") {
		return "the path carries a backslash"
	}
	if strings.Contains(path, "//") {
		return "the path carries an empty segment"
	}
	for _, segment := range strings.Split(path, "/") {
		if segment == "." || segment == ".." {
			return "the path climbs out of itself"
		}
		for _, r := range segment {
			if r < 0x20 || r == 0x7f {
				return "the path carries a control character"
			}
		}
	}
	return ""
}

// handleAPI forwards one request to the platform API, once the allow list, the
// session and the forgery check have had their say.
func (s *server) handleAPI(w http.ResponseWriter, r *http.Request) {
	escaped := r.URL.EscapedPath()
	if problem := apiPathProblem(r.Method, escaped); problem != "" {
		s.logger.Printf("%s %s refused: %s", r.Method, r.URL.Path, problem)
		writeRefusal(w, http.StatusForbidden, problem)
		return
	}
	session, ok := s.currentSession(r)
	if !ok {
		writeRefusal(w, http.StatusUnauthorized, "this console has no session: sign in again")
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		if !s.ownOrigin(r) {
			s.logger.Printf("%s %s refused: the origin is not the console's", r.Method, r.URL.Path)
			writeRefusal(w, http.StatusForbidden, "this request does not come from the console's own page")
			return
		}
		if !session.validCSRF(r.Header.Get(csrfHeader)) {
			s.logger.Printf("%s %s refused: no forgery token", r.Method, r.URL.Path)
			writeRefusal(w, http.StatusForbidden, "this request carries no forgery token")
			return
		}
	}

	body, over, err := readAllLimited(r.Body, maxAPIRequest)
	switch {
	case over:
		writeRefusal(w, http.StatusRequestEntityTooLarge, "the request body is over the 64 KiB the console forwards")
		return
	case err != nil:
		writeRefusal(w, http.StatusBadRequest, "the request body could not be read")
		return
	}

	path := strings.TrimPrefix(escaped, "/api")
	if query := forwardedQuery(path, r.URL.RawQuery); query != "" {
		path += "?" + query
	}
	answer, err := s.api.forward(r.Context(), r.Method, path, session.token, body)
	if err != nil {
		s.logger.Printf("%s %s: %v", r.Method, r.URL.Path, err)
		writeRefusal(w, http.StatusBadGateway, err.Error())
		return
	}
	// A redirect never reaches the browser: a fetch would follow it and send the
	// body again, and a rollback would happen twice.
	if answer.Status >= 300 && answer.Status < 400 {
		s.logger.Printf("%s %s: the platform API answered a redirect, and the console follows none", r.Method, r.URL.Path)
		writeRefusal(w, http.StatusBadGateway, "the platform API answered a redirect, and the console follows none")
		return
	}
	if answer.Status == http.StatusUnauthorized {
		// A token the API refuses ends the session, so the page lands on the
		// sign-in form instead of an error nobody can act on.
		s.endSession(w, session)
	}
	if answer.Status >= 200 && answer.Status < 300 && strings.HasPrefix(path, "/v1/projects/") && strings.Contains(path, "/api-keys") {
		stripped, err := withoutSecretKeys(answer.Body)
		if err != nil {
			s.logger.Printf("GET %s: %v", r.URL.Path, err)
			writeRefusal(w, http.StatusBadGateway, err.Error())
			return
		}
		answer.Body = stripped
	}
	w.Header().Set("Content-Type", answer.ContentType)
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(answer.Status)
	_, _ = w.Write(answer.Body)
}

// forwardedQuery is the query to send on: the API's routes are read with the
// arguments the page named and nothing else, so only the keys' reveal and the
// logs' two arguments survive, each in the one shape the page sends.
func forwardedQuery(path, rawQuery string) string {
	var allowed map[string]*regexp.Regexp
	switch {
	case strings.HasSuffix(path, "/api-keys"):
		allowed = map[string]*regexp.Regexp{"reveal": revealValue}
	case strings.HasSuffix(path, "/app/logs"):
		allowed = map[string]*regexp.Regexp{"tail": tailValue, "previous": previousValue}
	default:
		return ""
	}
	kept := make([]string, 0, len(allowed))
	seen := map[string]bool{}
	for _, pair := range strings.Split(rawQuery, "&") {
		name, value, _ := strings.Cut(pair, "=")
		shape, ok := allowed[name]
		if !ok || seen[name] || !shape.MatchString(value) {
			continue
		}
		seen[name] = true
		kept = append(kept, name+"="+value)
	}
	return strings.Join(kept, "&")
}

var (
	revealValue   = regexp.MustCompile(`^true$`)
	tailValue     = regexp.MustCompile(`^[1-9][0-9]{0,3}$`)
	previousValue = regexp.MustCompile(`^(true|false)$`)
)

// apiAnswer is what the API said: the status, the body, and the one header of
// its answer the browser gets.
type apiAnswer struct {
	Status      int
	ContentType string
	Body        []byte
}

// forward sends one request to the platform API with the session's token. No
// cookie goes to it and no header of its answer comes back but the type.
func (c *client) forward(ctx context.Context, method, path, token string, body []byte) (apiAnswer, error) {
	var reader io.Reader
	if len(body) > 0 {
		reader = bytes.NewReader(body)
	}
	request, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, reader)
	if err != nil {
		return apiAnswer{}, err
	}
	if len(body) > 0 {
		request.Header.Set("Content-Type", "application/json")
	}
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("Accept", "application/json")

	response, err := c.http.Do(request)
	if err != nil {
		return apiAnswer{}, errors.New("the platform API is not reachable: " + err.Error())
	}
	defer func() { _ = response.Body.Close() }()

	answer, over, err := readAllLimited(response.Body, maxAPIAnswer)
	switch {
	case over:
		return apiAnswer{}, errors.New("the platform API answered more than the 4 MiB the console reads")
	case err != nil:
		return apiAnswer{}, errors.New("the platform API's answer could not be read: " + err.Error())
	}
	contentType, _, _ := strings.Cut(response.Header.Get("Content-Type"), ";")
	contentType = strings.TrimSpace(contentType)
	if contentType == "" {
		contentType = "application/json"
	}
	return apiAnswer{Status: response.StatusCode, ContentType: contentType, Body: answer}, nil
}

// readAllLimited reads a body up to a limit and says whether there was more.
func readAllLimited(body io.Reader, limit int64) ([]byte, bool, error) {
	read, err := io.ReadAll(io.LimitReader(body, limit+1))
	if err != nil {
		return nil, false, err
	}
	if int64(len(read)) > limit {
		return nil, true, nil
	}
	return read, false, nil
}

// key is one element of the keys' answer, as much of it as the console reads.
type key struct {
	Name      string  `json:"name"`
	Type      string  `json:"type"`
	APIKey    *string `json:"api_key"`
	SecretJWT *struct {
		Role string `json:"role"`
	} `json:"secret_jwt_template"`
}

// withoutSecretKeys keeps the publishable keys and the legacy anon one, and drops
// everything else: reveal=true answers the secret key and the service_role JWT in
// the same body, and no page has a reason to see them. It is an allow list, so a
// key type the API grows later does not reach the browser by being unknown here.
// A body that is not the list, or an element without a name and a type, is an
// error rather than something passed through.
func withoutSecretKeys(body []byte) ([]byte, error) {
	var elements []json.RawMessage
	if err := json.Unmarshal(body, &elements); err != nil {
		return nil, errors.New("the platform API's answer to the keys is not the list the console expects")
	}
	kept := make([]json.RawMessage, 0, len(elements))
	for _, element := range elements {
		var one key
		if err := json.Unmarshal(element, &one); err != nil {
			return nil, errors.New("the platform API's answer to the keys is not the list the console expects")
		}
		if one.Name == "" || one.Type == "" {
			return nil, errors.New("the platform API's answer holds a key with no name or no type")
		}
		if one.publishable() {
			kept = append(kept, element)
		}
	}
	stripped, err := json.Marshal(kept)
	if err != nil {
		return nil, err
	}
	return stripped, nil
}

// publishable reports whether a key is one a page may see: the new publishable
// key and the legacy anon JWT, which is the same power. The legacy service_role
// key carries a template naming its role, so it never counts as one.
func (k key) publishable() bool {
	if k.SecretJWT != nil && k.SecretJWT.Role == "service_role" {
		return false
	}
	return k.Type == "publishable" || (k.Type == "legacy" && k.Name == "anon")
}
