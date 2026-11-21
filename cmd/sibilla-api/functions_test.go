package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"sibilla/internal/pgtest"
	"sibilla/internal/store"
)

// bundledBody is a body shaped like the CLI's bundled upload: the EZBR magic and
// something after it.
func bundledBody(marker string) []byte {
	return append([]byte("EZBR"), []byte(marker)...)
}

func digestOfBody(body []byte) string {
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])
}

// healthyProjectFor creates a project through the API and moves it to healthy,
// which is the status every functions route needs.
func healthyProjectFor(t *testing.T, handler http.Handler, s *store.Store, token, slug, name string) projectResponse {
	t.Helper()
	created := createProject(t, handler, token, slug, name)
	if _, err := s.SetProjectStatus(context.Background(), store.SystemActor, created.Ref, store.ProjectHealthy); err != nil {
		t.Fatalf("move %s to healthy: %v", created.Ref, err)
	}
	return created
}

// functionsPath is the list, create and bulk update route of a project.
func functionsPath(ref string) string { return "/v1/projects/" + ref + "/functions" }

// oneFunctionPath is the route of one function.
func oneFunctionPath(ref, slug string) string { return functionsPath(ref) + "/" + slug }

// postBundle sends one bundled upload the way the CLI does: the body is the
// eszip and the metadata is in the query string.
func postBundle(t *testing.T, handler http.Handler, token, path string, body []byte) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/vnd.denoland.eszip")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

// patchBundle sends one bundled update.
func patchBundle(t *testing.T, handler http.Handler, token, path string, body []byte) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPatch, path, bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/vnd.denoland.eszip")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

// multipartUpload is a --use-api upload: a metadata part, then one file part per
// source, each named with the path the CLI would use.
type multipartUpload struct {
	metadata string
	files    map[string][]byte
}

func (u multipartUpload) body(t *testing.T) (io.Reader, string) {
	t.Helper()
	buffer := &bytes.Buffer{}
	writer := multipart.NewWriter(buffer)
	part, err := writer.CreateFormField("metadata")
	if err != nil {
		t.Fatalf("create the metadata part: %v", err)
	}
	if _, err := part.Write([]byte(u.metadata)); err != nil {
		t.Fatalf("write the metadata part: %v", err)
	}
	for _, name := range sortedKeys(u.files) {
		part, err := writer.CreateFormFile("file", name)
		if err != nil {
			t.Fatalf("create the part for %s: %v", name, err)
		}
		if _, err := part.Write(u.files[name]); err != nil {
			t.Fatalf("write the part for %s: %v", name, err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("close the multipart body: %v", err)
	}
	return buffer, writer.FormDataContentType()
}

func sortedKeys(files map[string][]byte) []string {
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	for i := range names {
		for j := i + 1; j < len(names); j++ {
			if names[j] < names[i] {
				names[i], names[j] = names[j], names[i]
			}
		}
	}
	return names
}

func postMultipart(t *testing.T, handler http.Handler, token, path string, upload multipartUpload) *httptest.ResponseRecorder {
	t.Helper()
	body, contentType := upload.body(t)
	req := httptest.NewRequest(http.MethodPost, path, body)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", contentType)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func TestFunctionsListIsEmptyForAFreshProject(t *testing.T) {
	handler, s, _ := newProjectAPI(t)
	_, token, org := userWithOrg(t, s, "one@example.com", "one")
	project := healthyProjectFor(t, handler, s, token, org.Slug, "functions")

	rec := do(t, handler, http.MethodGet, functionsPath(project.Ref), token, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	if strings.TrimSpace(rec.Body.String()) != "[]" {
		t.Fatalf("body = %q, want an empty list", rec.Body.String())
	}
}

func TestFunctionsCreateAndList(t *testing.T) {
	handler, s, _ := newProjectAPI(t)
	_, token, org := userWithOrg(t, s, "one@example.com", "one")
	project := healthyProjectFor(t, handler, s, token, org.Slug, "functions")

	body := bundledBody("hello")
	path := fmt.Sprintf("%s?slug=hello&name=hello&entrypoint_path=%s&verify_jwt=true&ezbr_sha256=%s",
		functionsPath(project.Ref), "file%3A%2F%2F%2Fhome%2Fu%2Findex.ts", digestOfBody(body))
	created := postBundle(t, handler, token, path, body)
	if created.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201: %s", created.Code, created.Body.String())
	}
	function := decodeJSON[functionResponse](t, created)
	if function.Slug != "hello" || function.Version != 1 || function.Status != "ACTIVE" {
		t.Fatalf("created = %+v, want hello at version 1 and ACTIVE", function)
	}
	if function.EzbrSha256 != digestOfBody(body) {
		t.Errorf("ezbr_sha256 = %q, want %q", function.EzbrSha256, digestOfBody(body))
	}
	if function.VerifyJWT == nil || !*function.VerifyJWT {
		t.Errorf("verify_jwt = %v, want true", function.VerifyJWT)
	}
	if function.CreatedAt == 0 || function.UpdatedAt == 0 {
		t.Errorf("timestamps = %d/%d, want the millisecond values the CLI decodes", function.CreatedAt, function.UpdatedAt)
	}

	// The list echoes the digest: that is what makes a second deploy of unchanged
	// code a no-op on the CLI's side.
	list := decodeJSON[[]functionResponse](t, do(t, handler, http.MethodGet, functionsPath(project.Ref), token, ""))
	if len(list) != 1 {
		t.Fatalf("list = %+v, want the one function", list)
	}
	if list[0].EzbrSha256 != digestOfBody(body) {
		t.Errorf("the list does not echo ezbr_sha256: %+v", list[0])
	}

	// And a single function reads back the same.
	one := decodeJSON[functionResponse](t, do(t, handler, http.MethodGet, oneFunctionPath(project.Ref, "hello"), token, ""))
	if one.Slug != "hello" {
		t.Errorf("GET one = %+v, want hello", one)
	}
}

func TestFunctionsUpdateBumpsTheVersion(t *testing.T) {
	handler, s, _ := newProjectAPI(t)
	_, token, org := userWithOrg(t, s, "one@example.com", "one")
	project := healthyProjectFor(t, handler, s, token, org.Slug, "functions")

	if rec := postBundle(t, handler, token, functionsPath(project.Ref)+"?slug=hello&name=hello", bundledBody("one")); rec.Code != http.StatusCreated {
		t.Fatalf("create = %d: %s", rec.Code, rec.Body.String())
	}
	updated := patchBundle(t, handler, token, oneFunctionPath(project.Ref, "hello")+"?ezbr_sha256=abc", bundledBody("two"))
	if updated.Code != http.StatusOK {
		t.Fatalf("update = %d, want 200: %s", updated.Code, updated.Body.String())
	}
	function := decodeJSON[functionResponse](t, updated)
	if function.Version != 2 {
		t.Errorf("version = %d after one update, want 2", function.Version)
	}
	if function.EzbrSha256 != digestOfBody(bundledBody("two")) {
		t.Errorf("ezbr_sha256 = %q, want the digest of the new body", function.EzbrSha256)
	}

	if rec := patchBundle(t, handler, token, oneFunctionPath(project.Ref, "missing"), bundledBody("x")); rec.Code != http.StatusNotFound {
		t.Errorf("updating an unknown slug = %d, want 404", rec.Code)
	}
}

func TestFunctionsCreateForATakenSlugIsTheCLIsDuplicatePath(t *testing.T) {
	handler, s, _ := newProjectAPI(t)
	_, token, org := userWithOrg(t, s, "one@example.com", "one")
	project := healthyProjectFor(t, handler, s, token, org.Slug, "functions")

	path := functionsPath(project.Ref) + "?slug=hello&name=hello"
	if rec := postBundle(t, handler, token, path, bundledBody("one")); rec.Code != http.StatusCreated {
		t.Fatalf("create = %d: %s", rec.Code, rec.Body.String())
	}
	duplicate := postBundle(t, handler, token, path, bundledBody("one"))
	if duplicate.Code != http.StatusConflict {
		t.Fatalf("a second create = %d, want 409: %s", duplicate.Code, duplicate.Body.String())
	}
	// The CLI looks for this exact wording before it retries as an update.
	if message := decodeJSON[apiError](t, duplicate).Message; !strings.Contains(message, "Duplicated function slug") {
		t.Errorf("message = %q, want it to say Duplicated function slug", message)
	}
	// Nothing was written by the refused create.
	list := decodeJSON[[]functionResponse](t, do(t, handler, http.MethodGet, functionsPath(project.Ref), token, ""))
	if len(list) != 1 || list[0].Version != 1 {
		t.Errorf("list = %+v, want the function still at version 1", list)
	}
}

func TestFunctionsDeploySources(t *testing.T) {
	handler, s, _ := newProjectAPI(t)
	_, token, org := userWithOrg(t, s, "one@example.com", "one")
	project := healthyProjectFor(t, handler, s, token, org.Slug, "functions")

	upload := multipartUpload{
		metadata: `{"name":"withlib","entrypoint_path":"supabase/functions/withlib/index.ts","verify_jwt":false,"static_patterns":[]}`,
		files: map[string][]byte{
			"supabase/functions/withlib/index.ts":  []byte(`import { answer } from "../_shared/answer.ts"`),
			"supabase/functions/_shared/answer.ts": []byte(`export const answer = () => "hi"`),
		},
	}
	rec := postMultipart(t, handler, token, functionsPath(project.Ref)+"/deploy?slug=withlib&bundleOnly=true", upload)
	if rec.Code != http.StatusCreated {
		t.Fatalf("deploy = %d, want 201: %s", rec.Code, rec.Body.String())
	}
	deployed := decodeJSON[functionDeployResponse](t, rec)
	if deployed.Slug != "withlib" || deployed.Version != 1 || deployed.Status != "ACTIVE" {
		t.Fatalf("deploy answer = %+v, want withlib at version 1", deployed)
	}

	// The sources are stored under the paths the CLI named them with.
	files, err := s.FunctionFiles(context.Background(), project.Ref, "withlib")
	if err != nil {
		t.Fatalf("read the stored files: %v", err)
	}
	for name, want := range upload.files {
		if string(files[name]) != string(want) {
			t.Errorf("%s = %q, want %q", name, files[name], want)
		}
	}

	// A second --use-api deploy of the same function bumps the version.
	again := postMultipart(t, handler, token, functionsPath(project.Ref)+"/deploy?slug=withlib", upload)
	if again.Code != http.StatusCreated {
		t.Fatalf("second deploy = %d: %s", again.Code, again.Body.String())
	}
	if version := decodeJSON[functionDeployResponse](t, again).Version; version != 2 {
		t.Errorf("version = %d after the second deploy, want 2", version)
	}
}

func TestFunctionsStoreTheCleanedFileName(t *testing.T) {
	handler, s, _ := newProjectAPI(t)
	_, token, org := userWithOrg(t, s, "one@example.com", "one")
	project := healthyProjectFor(t, handler, s, token, org.Slug, "functions")

	rec := postMultipart(t, handler, token, functionsPath(project.Ref)+"/deploy?slug=withlib", multipartUpload{
		metadata: `{"name":"withlib","entrypoint_path":"supabase/functions/withlib/index.ts"}`,
		files: map[string][]byte{
			"supabase/functions/withlib/./index.ts":    []byte(`export const one = 1`),
			"supabase/functions//withlib/answer.ts":    []byte(`export const two = 2`),
			"supabase/functions/withlib/other/../a.ts": []byte(`export const three = 3`),
		},
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("deploy = %d, want 201: %s", rec.Code, rec.Body.String())
	}

	// One row per file, under the name it cleans to: a name that only differs in
	// its empty segments or its single dots is the same file.
	files, err := s.FunctionFiles(context.Background(), project.Ref, "withlib")
	if err != nil {
		t.Fatalf("read the stored files: %v", err)
	}
	want := []string{
		"supabase/functions/withlib/a.ts",
		"supabase/functions/withlib/answer.ts",
		"supabase/functions/withlib/index.ts",
	}
	got := sortedKeys(files)
	if len(got) != len(want) {
		t.Fatalf("stored %v, want %v", got, want)
	}
	for i, name := range want {
		if got[i] != name {
			t.Errorf("stored %v, want %v", got, want)
			break
		}
	}
}

func TestFunctionsRefuseTwoFilesWithTheSameCleanedName(t *testing.T) {
	handler, s, _ := newProjectAPI(t)
	_, token, org := userWithOrg(t, s, "one@example.com", "one")
	project := healthyProjectFor(t, handler, s, token, org.Slug, "functions")

	// Two parts whose names clean to one path would be written to the same file,
	// so the upload is refused instead of one silently replacing the other.
	rec := postMultipart(t, handler, token, functionsPath(project.Ref)+"/deploy?slug=withlib", multipartUpload{
		metadata: `{"name":"withlib","entrypoint_path":"supabase/functions/withlib/index.ts"}`,
		files: map[string][]byte{
			"supabase/functions/withlib/index.ts":   []byte(`export const one = 1`),
			"supabase/functions/withlib/./index.ts": []byte(`export const two = 2`),
		},
	})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("deploy = %d, want 400: %s", rec.Code, rec.Body.String())
	}
	if message := decodeJSON[apiError](t, rec).Message; !strings.Contains(message, "same name") {
		t.Errorf("message = %q, want it to name the collision", message)
	}

	files, err := s.FunctionFiles(context.Background(), project.Ref, "withlib")
	if err != nil {
		t.Fatalf("read the stored files: %v", err)
	}
	if len(files) != 0 {
		t.Errorf("the refused upload stored %v", sortedKeys(files))
	}
}

func TestFunctionsBulkUpdate(t *testing.T) {
	handler, s, _ := newProjectAPI(t)
	_, token, org := userWithOrg(t, s, "one@example.com", "one")
	project := healthyProjectFor(t, handler, s, token, org.Slug, "functions")

	for _, slug := range []string{"one", "two"} {
		if rec := postBundle(t, handler, token, functionsPath(project.Ref)+"?slug="+slug+"&name="+slug, bundledBody(slug)); rec.Code != http.StatusCreated {
			t.Fatalf("create %s = %d: %s", slug, rec.Code, rec.Body.String())
		}
	}

	body, _ := json.Marshal([]map[string]any{
		{"slug": "one", "name": "one", "status": "ACTIVE", "version": 1, "entrypoint_path": "supabase/functions/one/index.ts"},
		{"slug": "two", "name": "two", "status": "ACTIVE", "version": 1},
	})
	rec := do(t, handler, http.MethodPut, functionsPath(project.Ref), token, string(body))
	if rec.Code != http.StatusOK {
		t.Fatalf("bulk update = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	answer := decodeJSON[bulkUpdateResponse](t, rec)
	if len(answer.Functions) != 2 {
		t.Fatalf("bulk update returned %+v, want both functions", answer.Functions)
	}
	for _, function := range answer.Functions {
		if function.Version != 1 {
			t.Errorf("%s moved to version %d: a bulk update carries metadata only", function.Slug, function.Version)
		}
	}

	if rec := do(t, handler, http.MethodPut, functionsPath(project.Ref), token,
		`[{"slug":"missing","name":"missing"}]`); rec.Code != http.StatusNotFound {
		t.Errorf("bulk update of an unknown slug = %d, want 404", rec.Code)
	}
}

func TestFunctionsDelete(t *testing.T) {
	handler, s, _ := newProjectAPI(t)
	_, token, org := userWithOrg(t, s, "one@example.com", "one")
	project := healthyProjectFor(t, handler, s, token, org.Slug, "functions")

	if rec := postBundle(t, handler, token, functionsPath(project.Ref)+"?slug=hello&name=hello", bundledBody("one")); rec.Code != http.StatusCreated {
		t.Fatalf("create = %d: %s", rec.Code, rec.Body.String())
	}
	rec := do(t, handler, http.MethodDelete, oneFunctionPath(project.Ref, "hello"), token, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("delete = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if deleted := decodeJSON[functionResponse](t, rec); deleted.Status != "REMOVED" {
		t.Errorf("status = %q after a delete, want REMOVED", deleted.Status)
	}
	list := decodeJSON[[]functionResponse](t, do(t, handler, http.MethodGet, functionsPath(project.Ref), token, ""))
	if len(list) != 0 {
		t.Errorf("list = %+v after the delete, want nothing", list)
	}
	// Deleting it again is a 404: the CLI reports it as nothing to delete.
	if again := do(t, handler, http.MethodDelete, oneFunctionPath(project.Ref, "hello"), token, ""); again.Code != http.StatusNotFound {
		t.Errorf("second delete = %d, want 404", again.Code)
	}
}

func TestFunctionsRefuseWhatTheyCannotStore(t *testing.T) {
	handler, s, _ := newProjectAPI(t)
	_, token, org := userWithOrg(t, s, "one@example.com", "one")
	project := healthyProjectFor(t, handler, s, token, org.Slug, "functions")

	cases := []struct {
		name string
		rec  *httptest.ResponseRecorder
	}{
		{
			name: "a slug that is a path",
			rec:  postBundle(t, handler, token, functionsPath(project.Ref)+"?slug=..%2Fescape", bundledBody("x")),
		},
		{
			name: "a slug with a dot in it",
			rec:  postBundle(t, handler, token, functionsPath(project.Ref)+"?slug=one.two", bundledBody("x")),
		},
		{
			name: "a body that does not start with EZBR",
			rec:  postBundle(t, handler, token, functionsPath(project.Ref)+"?slug=hello", []byte("not-an-eszip")),
		},
		{
			name: "an upload whose file name climbs out",
			rec: postMultipart(t, handler, token, functionsPath(project.Ref)+"/deploy?slug=hello", multipartUpload{
				metadata: `{"name":"hello","entrypoint_path":"index.ts"}`,
				files:    map[string][]byte{"../../etc/x.ts": []byte("export const x = 1")},
			}),
		},
		{
			name: "an upload whose file name is absolute",
			rec: postMultipart(t, handler, token, functionsPath(project.Ref)+"/deploy?slug=hello", multipartUpload{
				metadata: `{"name":"hello","entrypoint_path":"index.ts"}`,
				files:    map[string][]byte{"/etc/x.ts": []byte("export const x = 1")},
			}),
		},
		{
			name: "an upload whose file name holds a backslash",
			rec: postMultipart(t, handler, token, functionsPath(project.Ref)+"/deploy?slug=hello", multipartUpload{
				metadata: `{"name":"hello","entrypoint_path":"index.ts"}`,
				files:    map[string][]byte{`..\\x.ts`: []byte("export const x = 1")},
			}),
		},
	}
	for _, tc := range cases {
		t.Run(tc.name+" is 400", func(t *testing.T) {
			if tc.rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400: %s", tc.rec.Code, tc.rec.Body.String())
			}
			if decodeJSON[apiError](t, tc.rec).Message == "" {
				t.Error("empty error message")
			}
		})
	}

	// None of the refused uploads stored anything.
	list := decodeJSON[[]functionResponse](t, do(t, handler, http.MethodGet, functionsPath(project.Ref), token, ""))
	if len(list) != 0 {
		t.Errorf("a refused upload stored %+v", list)
	}
}

func TestFunctionsRefuseABodyOverTheLimit(t *testing.T) {
	handler, s, _ := newProjectAPI(t)
	_, token, org := userWithOrg(t, s, "one@example.com", "one")
	project := healthyProjectFor(t, handler, s, token, org.Slug, "functions")

	// The magic, then enough bytes to pass 20 MiB.
	body := make([]byte, maxFunctionUpload+1)
	copy(body, eszipMagic)
	rec := postBundle(t, handler, token, functionsPath(project.Ref)+"?slug=big", body)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("status = %d, want 413: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(decodeJSON[apiError](t, rec).Message, "MiB") {
		t.Errorf("message = %q, want it to name the limit", decodeJSON[apiError](t, rec).Message)
	}

	list := decodeJSON[[]functionResponse](t, do(t, handler, http.MethodGet, functionsPath(project.Ref), token, ""))
	if len(list) != 0 {
		t.Errorf("the oversized body stored %+v", list)
	}
}

func TestFunctionsRefuseAProjectThatIsNotHealthy(t *testing.T) {
	handler, s, _ := newProjectAPI(t)
	_, token, org := userWithOrg(t, s, "one@example.com", "one")
	project := createProject(t, handler, token, org.Slug, "functions")

	for _, route := range []struct {
		method string
		path   string
		body   []byte
	}{
		{http.MethodGet, functionsPath(project.Ref), nil},
		{http.MethodPost, functionsPath(project.Ref) + "?slug=hello", bundledBody("x")},
		{http.MethodDelete, oneFunctionPath(project.Ref, "hello"), nil},
	} {
		var req *http.Request
		if route.body == nil {
			req = httptest.NewRequest(route.method, route.path, nil)
		} else {
			req = httptest.NewRequest(route.method, route.path, bytes.NewReader(route.body))
		}
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusConflict {
			t.Errorf("%s %s on a project that is creating = %d, want 409", route.method, route.path, rec.Code)
		}
	}
}

func TestFunctionsRefuseAnotherOrganization(t *testing.T) {
	handler, s, _ := newProjectAPI(t)
	_, token, org := userWithOrg(t, s, "one@example.com", "one")
	project := healthyProjectFor(t, handler, s, token, org.Slug, "functions")
	if rec := postBundle(t, handler, token, functionsPath(project.Ref)+"?slug=hello&name=hello", bundledBody("one")); rec.Code != http.StatusCreated {
		t.Fatalf("create = %d: %s", rec.Code, rec.Body.String())
	}

	_, outsider, _ := userWithOrg(t, s, "two@example.com", "two")
	// Every route is 404, not 403, so a ref does not leak.
	for _, route := range []struct {
		method string
		path   string
		body   []byte
	}{
		{http.MethodGet, functionsPath(project.Ref), nil},
		{http.MethodGet, oneFunctionPath(project.Ref, "hello"), nil},
		{http.MethodPost, functionsPath(project.Ref) + "?slug=hello", bundledBody("x")},
		{http.MethodDelete, oneFunctionPath(project.Ref, "hello"), nil},
	} {
		var req *http.Request
		if route.body == nil {
			req = httptest.NewRequest(route.method, route.path, nil)
		} else {
			req = httptest.NewRequest(route.method, route.path, bytes.NewReader(route.body))
		}
		req.Header.Set("Authorization", "Bearer "+outsider)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Errorf("%s %s from another organization = %d, want 404", route.method, route.path, rec.Code)
		}
	}

	// The function is still there for its own organization.
	list := decodeJSON[[]functionResponse](t, do(t, handler, http.MethodGet, functionsPath(project.Ref), token, ""))
	if len(list) != 1 {
		t.Errorf("list = %+v, want the function the outsider could not touch", list)
	}
}

func TestFunctionsLeaveNoCodeInTheLogsOrTheAuditLog(t *testing.T) {
	logs := &syncBuffer{}
	s, err := store.Open(context.Background(), pgtest.New(t))
	if err != nil {
		t.Fatalf("open the store: %v", err)
	}
	t.Cleanup(s.Close)
	handler := newAPIHandler(storeBackend{s}, newFakeEngine(), testVersions, testProjectDomain, log.New(logs, "", 0))

	_, token, org := userWithOrg(t, s, "one@example.com", "one")
	project := healthyProjectFor(t, handler, s, token, org.Slug, "functions")

	const bundleMarker = "a-bundle-the-log-must-not-hold"
	const sourceMarker = "a-source-the-log-must-not-hold"
	if rec := postBundle(t, handler, token, functionsPath(project.Ref)+"?slug=hello&name=hello", bundledBody(bundleMarker)); rec.Code != http.StatusCreated {
		t.Fatalf("create = %d: %s", rec.Code, rec.Body.String())
	}
	if rec := postMultipart(t, handler, token, functionsPath(project.Ref)+"/deploy?slug=sources", multipartUpload{
		metadata: `{"name":"sources","entrypoint_path":"supabase/functions/sources/index.ts"}`,
		files:    map[string][]byte{"supabase/functions/sources/index.ts": []byte(sourceMarker)},
	}); rec.Code != http.StatusCreated {
		t.Fatalf("deploy = %d: %s", rec.Code, rec.Body.String())
	}

	for _, marker := range []string{bundleMarker, sourceMarker, "EZBR"} {
		if strings.Contains(logs.String(), marker) {
			t.Errorf("the API log carries %q:\n%s", marker, logs.String())
		}
	}

	events, err := s.AuditEventsForOrganization(context.Background(), org.ID)
	if err != nil {
		t.Fatalf("list the audit events: %v", err)
	}
	for _, event := range events {
		if !strings.HasPrefix(event.Action, "function.") {
			continue
		}
		details, err := json.Marshal(event.Details)
		if err != nil {
			t.Fatalf("encode the details of %s: %v", event.Action, err)
		}
		for _, marker := range []string{bundleMarker, sourceMarker, "EZBR"} {
			if strings.Contains(string(details), marker) {
				t.Errorf("the %s event carries %q: %s", event.Action, marker, details)
			}
		}
	}
}
