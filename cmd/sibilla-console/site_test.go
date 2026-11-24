package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

// aTime is when the fake's deploys were made: a time with a zone, so a page
// that prints it in UTC can be told from one that prints the pod's local time.
var aTime = time.Date(2026, 11, 24, 9, 30, 0, 0, time.FixedZone("Rome", 3600))

// siteFixture is a signed-in console over a fake platform with one healthy
// project, ref, whose site the test fills in.
func siteFixture(t *testing.T) (*fakeAPI, http.Handler, *browser, string) {
	t.Helper()
	fake := newFakeAPI(t, "console@example.com", "a good password")
	handler, _, _ := consoleFor(t, fake)
	b := newBrowser(t, handler)
	if rec := b.signIn("console@example.com", "a good password"); rec.Code != http.StatusSeeOther {
		t.Fatalf("sign-in = %d", rec.Code)
	}
	page := b.get("/organizations/personal/projects")
	created := b.post("/organizations/personal/projects", url.Values{
		"csrf": {csrfFrom(t, page.Body.String())},
		"name": {"notes"},
	})
	ref := strings.TrimPrefix(created.Header().Get("Location"), "/projects/")
	if ref == "" || ref == created.Header().Get("Location") {
		t.Fatalf("the create redirected to %q", created.Header().Get("Location"))
	}
	fake.healthiest()
	return fake, handler, b, ref
}

// rowOf is the table row of one deploy, from its number cell to the end of the
// row.
func rowOf(body, number string) string {
	marker := `<td class="number">` + number + `</td>`
	start := strings.Index(body, marker)
	if start < 0 {
		return ""
	}
	rest := body[start:]
	if end := strings.Index(rest, "</tr>"); end >= 0 {
		return rest[:end]
	}
	return rest
}

func TestSitePage(t *testing.T) {
	t.Run("the project page links to the site page, which marks itself current", func(t *testing.T) {
		fake, _, b, ref := siteFixture(t)
		fake.deploySite(ref, nil)
		project := b.get("/projects/" + ref)
		if !strings.Contains(project.Body.String(), `href="/projects/`+ref+`/site"`) {
			t.Fatalf("the project page has no link to the site:\n%s", project.Body.String())
		}
		site := b.get("/projects/" + ref + "/site")
		if site.Code != http.StatusOK {
			t.Fatalf("GET the site page = %d: %s", site.Code, site.Body.String())
		}
		body := site.Body.String()
		if !strings.Contains(body, `href="/projects/`+ref+`/site" aria-current="page"`) {
			t.Fatalf("the site entry is not marked current:\n%s", body)
		}
		if !strings.Contains(body, `href="/projects/`+ref+`">Project</a>`) {
			t.Fatalf("the menu has no Project entry:\n%s", body)
		}
		if strings.Contains(body, `href="/projects/`+ref+`" aria-current`) {
			t.Fatalf("the Project entry is marked current on the site page:\n%s", body)
		}
		if !strings.Contains(body, "<h1>notes</h1>") {
			t.Fatalf("the page header does not name the project:\n%s", body)
		}
	})

	t.Run("the tab names the page and the project", func(t *testing.T) {
		fake, _, b, ref := siteFixture(t)
		fake.deploySite(ref, nil)
		for path, want := range map[string]string{
			"/projects/" + ref:           "<title>notes · Sibilla</title>",
			"/projects/" + ref + "/site": "<title>Site of notes · Sibilla</title>",
		} {
			if body := b.get(path).Body.String(); !strings.Contains(body, want) {
				t.Fatalf("%s has no %q:\n%s", path, want, body)
			}
		}
	})

	t.Run("the project page shows the project's own URL and the real address", func(t *testing.T) {
		_, _, b, ref := siteFixture(t)
		body := b.get("/projects/" + ref).Body.String()
		want := "https://" + ref + ".sibilla.localhost:18443"
		if !strings.Contains(body, want) {
			t.Fatalf("the project page does not show %s:\n%s", want, body)
		}
		if strings.Contains(body, "18000") || strings.Contains(body, "sibilla-local") {
			t.Fatalf("the project page names the local environment:\n%s", body)
		}
	})

	t.Run("a list with a live deploy names it and links the address", func(t *testing.T) {
		fake, _, b, ref := siteFixture(t)
		live := 2
		fake.deploySite(ref, &live,
			aDeploy(3, "ada@example.com", aTime, 4, 2048),
			aDeploy(2, "ada@example.com", aTime, 3, 1024),
			aDeploy(1, "", aTime, 1, 12),
		)
		body := b.get("/projects/" + ref + "/site").Body.String()
		if !strings.Contains(body, `href="https://`+ref+`.site.sibilla.localhost:18443"`) {
			t.Fatalf("the address is not a link while something is live:\n%s", body)
		}
		// The live deploy's own facts, in the Live row.
		want := "deploy 2, deployed 2026-11-24 08:30 UTC by ada@example.com, 3 files, 1 KiB"
		if !strings.Contains(body, want) {
			t.Fatalf("the Live row does not read %q:\n%s", want, body)
		}
		// And each row's own facts, the null creator's included.
		for _, row := range []struct {
			number, who string
		}{{"3", "ada@example.com"}, {"2", "ada@example.com"}, {"1", "unknown"}} {
			cell := rowOf(body, row.number)
			if !strings.Contains(cell, row.who) {
				t.Fatalf("the row of deploy %s does not read %q:\n%s", row.number, row.who, cell)
			}
			if !strings.Contains(cell, "2026-11-24 08:30 UTC") {
				t.Fatalf("the row of deploy %s does not show the time in UTC:\n%s", row.number, cell)
			}
		}
		if !strings.Contains(rowOf(body, "3"), "2 KiB") {
			t.Fatalf("the row of deploy 3 does not show its size:\n%s", rowOf(body, "3"))
		}
		if !strings.Contains(rowOf(body, "1"), "12 B") {
			t.Fatalf("the row of deploy 1 does not show its size:\n%s", rowOf(body, "1"))
		}
		if strings.Contains(body, "Only the latest") {
			t.Fatalf("three deploys are listed as truncated:\n%s", body)
		}
	})

	t.Run("one file reads one file, not one files", func(t *testing.T) {
		fake, _, b, ref := siteFixture(t)
		live := 1
		fake.deploySite(ref, &live, aDeploy(1, "ada@example.com", aTime, 1, 1))
		body := b.get("/projects/" + ref + "/site").Body.String()
		if !strings.Contains(body, "1 file, 1 B") {
			t.Fatalf("the Live row does not agree with the count:\n%s", body)
		}
		if strings.Contains(body, "1 files") {
			t.Fatalf("the page says 1 files:\n%s", body)
		}
	})

	t.Run("a row that is not live says nothing in the state column", func(t *testing.T) {
		fake, _, b, ref := siteFixture(t)
		live := 2
		fake.deploySite(ref, &live,
			aDeploy(2, "ada@example.com", aTime, 1, 1),
			aDeploy(1, "ada@example.com", aTime, 1, 1),
		)
		body := b.get("/projects/" + ref + "/site").Body.String()
		if strings.Contains(body, "not live") {
			t.Fatalf("a row that is not live says so:\n%s", body)
		}
		if !strings.Contains(rowOf(body, "2"), `<span class="status status-live"><i></i>live</span>`) {
			t.Fatalf("the live row carries no status:\n%s", rowOf(body, "2"))
		}
	})

	t.Run("both labels are the ones the row's number earns", func(t *testing.T) {
		fake, _, b, ref := siteFixture(t)
		live := 2
		fake.deploySite(ref, &live,
			aDeploy(3, "ada@example.com", aTime, 1, 1),
			aDeploy(2, "ada@example.com", aTime, 1, 1),
			aDeploy(1, "ada@example.com", aTime, 1, 1),
		)
		body := b.get("/projects/" + ref + "/site").Body.String()
		if !strings.Contains(body, "Roll back to deploy 1") {
			t.Fatalf("the deploy below the live one has no roll back button:\n%s", body)
		}
		if !strings.Contains(body, "Make deploy 3 live") {
			t.Fatalf("the deploy above the live one has no make live button:\n%s", body)
		}
		if strings.Contains(body, "Roll back to deploy 3") || strings.Contains(body, "Make deploy 1 live") {
			t.Fatalf("a button names the wrong deploy:\n%s", body)
		}
		if strings.Count(body, `<input type="hidden" name="number"`) != 2 {
			t.Fatalf("the live deploy has a button of its own:\n%s", body)
		}
	})

	t.Run("nothing live makes every row a make live button", func(t *testing.T) {
		fake, _, b, ref := siteFixture(t)
		fake.deploySite(ref, nil,
			aDeploy(2, "ada@example.com", aTime, 1, 1),
			aDeploy(1, "ada@example.com", aTime, 1, 1),
		)
		body := b.get("/projects/" + ref + "/site").Body.String()
		if strings.Contains(body, "Roll back to") {
			t.Fatalf("a row offers a rollback with nothing live:\n%s", body)
		}
		for _, want := range []string{"Make deploy 2 live", "Make deploy 1 live"} {
			if !strings.Contains(body, want) {
				t.Fatalf("the page has no %q:\n%s", want, body)
			}
		}
		if !strings.Contains(body, "nothing is live") {
			t.Fatalf("the page does not say nothing is live:\n%s", body)
		}
		if strings.Contains(body, `<a href="https://`+ref+`.site`) {
			t.Fatalf("the address is a link with nothing live:\n%s", body)
		}
	})

	t.Run("a live deploy outside the list is still named", func(t *testing.T) {
		fake, _, b, ref := siteFixture(t)
		live := 42
		fake.deploySite(ref, &live,
			aDeploy(3, "ada@example.com", aTime, 1, 1),
			aDeploy(2, "ada@example.com", aTime, 1, 1),
		)
		body := b.get("/projects/" + ref + "/site").Body.String()
		if !strings.Contains(body, "live</span> deploy 42") {
			t.Fatalf("the live deploy outside the list is not named:\n%s", body)
		}
		// Both listed deploys are below 42, so both are a way back to one.
		for _, want := range []string{"Roll back to deploy 3", "Roll back to deploy 2"} {
			if !strings.Contains(body, want) {
				t.Fatalf("the page has no %q:\n%s", want, body)
			}
		}
		if strings.Contains(body, "Make deploy") {
			t.Fatalf("a deploy below the live one offers to make it live:\n%s", body)
		}
	})

	t.Run("a hundred rows say only the latest are listed, and fewer do not", func(t *testing.T) {
		for _, count := range []struct {
			deploys   int
			truncated bool
		}{{3, false}, {99, false}, {100, true}} {
			fake, _, b, ref := siteFixture(t)
			deploys := make([]siteDeploy, 0, count.deploys)
			for number := count.deploys; number >= 1; number-- {
				deploys = append(deploys, aDeploy(number, "ada@example.com", aTime, 1, 1))
			}
			live := 1
			fake.deploySite(ref, &live, deploys...)
			body := b.get("/projects/" + ref + "/site").Body.String()
			said := strings.Contains(body, "Only the latest 100 deploys are listed.")
			if said != count.truncated {
				t.Fatalf("%d deploys say the list is truncated: %v", count.deploys, said)
			}
		}
	})

	t.Run("nothing deployed shows a sentence and the commands, no table", func(t *testing.T) {
		fake, _, b, ref := siteFixture(t)
		fake.deploySite(ref, nil)
		body := b.get("/projects/" + ref + "/site").Body.String()
		if !strings.Contains(body, "Nothing is deployed yet.") {
			t.Fatalf("the page does not say nothing is deployed:\n%s", body)
		}
		if strings.Contains(body, "<table") && strings.Contains(body, "Deployed") {
			t.Fatalf("the page shows a deploy table with no deploys:\n%s", body)
		}
		for _, want := range []string{
			"sibilla login --address https://sibilla.localhost:18443",
			"sibilla deploy dist --project " + ref,
			"sibilla rollback --project " + ref,
		} {
			if !strings.Contains(body, want) {
				t.Fatalf("the page has no %q:\n%s", want, body)
			}
		}
		if strings.Count(body, "sibilla login --address") != 1 {
			t.Fatalf("the login command is not one block of its own:\n%s", body)
		}
	})

	t.Run("a project that is not healthy shows its status and one notice", func(t *testing.T) {
		fake, _, b, ref := siteFixture(t)
		fake.mu.Lock()
		fake.projects[ref].Status = "COMING_UP"
		fake.mu.Unlock()
		rec := b.get("/projects/" + ref + "/site")
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
		}
		body := rec.Body.String()
		if !strings.Contains(body, `class="status status-coming-up"><i></i>coming up`) {
			t.Fatalf("the page does not show the status component:\n%s", body)
		}
		if !strings.Contains(body, `class="notice notice-info"`) {
			t.Fatalf("the page has no info notice:\n%s", body)
		}
		if !strings.Contains(body, "A site shows up once the project is healthy") {
			t.Fatalf("the notice does not say why the site is not there:\n%s", body)
		}
		if strings.Contains(body, "sibilla deploy") {
			t.Fatalf("the page offers a command that would fail:\n%s", body)
		}
	})

	t.Run("an unknown ref is the API's 404", func(t *testing.T) {
		_, _, b, _ := siteFixture(t)
		rec := b.get("/projects/nothere/site")
		if rec.Code != http.StatusBadGateway {
			t.Fatalf("status = %d, want the API failure page", rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "project not found") {
			t.Fatalf("the page does not show the API's message:\n%s", rec.Body.String())
		}
	})

	t.Run("a project name with markup is escaped", func(t *testing.T) {
		fake, _, b, ref := siteFixture(t)
		fake.mu.Lock()
		fake.projects[ref].Name = `<script>alert("x")</script>`
		fake.mu.Unlock()
		body := b.get("/projects/" + ref + "/site").Body.String()
		if strings.Contains(body, "<script>") {
			t.Fatalf("the name is not escaped:\n%s", body)
		}
		if !strings.Contains(body, "&lt;script&gt;") {
			t.Fatalf("the name is gone instead of escaped:\n%s", body)
		}
	})
}

func TestSiteRollback(t *testing.T) {
	// siteWithLive is a fixture with two deploys and the first one live.
	siteWithLive := func(t *testing.T) (*fakeAPI, http.Handler, *browser, string) {
		fake, handler, b, ref := siteFixture(t)
		live := 1
		fake.deploySite(ref, &live,
			aDeploy(2, "ada@example.com", aTime, 1, 1),
			aDeploy(1, "ada@example.com", aTime, 1, 1),
		)
		return fake, handler, b, ref
	}

	t.Run("a rollback redirects to the page, which says what happened once", func(t *testing.T) {
		fake, _, b, ref := siteWithLive(t)
		rec := b.post("/projects/"+ref+"/site/rollback", url.Values{
			"csrf":   {csrfFrom(t, b.get("/projects/"+ref+"/site").Body.String())},
			"number": {"2"},
		})
		if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/projects/"+ref+"/site" {
			t.Fatalf("the rollback = %d %q", rec.Code, rec.Header().Get("Location"))
		}
		if got := fake.rollbacksMade(); len(got) != 1 || got[0].number != 2 {
			t.Fatalf("the API was asked for %v", got)
		}
		body := b.get("/projects/" + ref + "/site").Body.String()
		if !strings.Contains(body, "deploy 2 is live") {
			t.Fatalf("the page does not say what happened:\n%s", body)
		}
		again := b.get("/projects/" + ref + "/site").Body.String()
		if strings.Contains(again, "deploy 2 is live") {
			t.Fatalf("the notice is still there on the next load:\n%s", again)
		}
	})

	t.Run("a refusal is the API's own message, once", func(t *testing.T) {
		fake, _, b, ref := siteWithLive(t)
		fake.mu.Lock()
		fake.rollbackFailures = []fakeFailure{
			{status: http.StatusNotFound, message: "deploy 7 does not exist"},
			{status: http.StatusConflict, message: "deploy 1 is live already"},
			{status: http.StatusBadRequest, message: "the number is not a deploy"},
		}
		fake.mu.Unlock()
		for _, failure := range []fakeFailure{
			{status: http.StatusNotFound, message: "deploy 7 does not exist"},
			{status: http.StatusConflict, message: "deploy 1 is live already"},
			{status: http.StatusBadRequest, message: "the number is not a deploy"},
		} {
			rec := b.post("/projects/"+ref+"/site/rollback", url.Values{
				"csrf":   {csrfFrom(t, b.get("/projects/"+ref+"/site").Body.String())},
				"number": {"7"},
			})
			if rec.Code != http.StatusSeeOther {
				t.Fatalf("a %d refusal answered %d", failure.status, rec.Code)
			}
			body := b.get("/projects/" + ref + "/site").Body.String()
			if !strings.Contains(body, failure.message) {
				t.Fatalf("the page does not show %q:\n%s", failure.message, body)
			}
			if strings.Count(body, failure.message) != 1 {
				t.Fatalf("the message is shown more than once:\n%s", body)
			}
		}
	})

	// unconfirmed is the one sentence a 5xx, no answer and a 2xx about another
	// deploy all read.
	const unconfirmed = "the platform did not confirm the rollback, so it may have happened: the list below says which deploy is live"

	t.Run("a 5xx says the rollback was not confirmed", func(t *testing.T) {
		fake, _, b, ref := siteWithLive(t)
		fake.mu.Lock()
		fake.rollbackFailures = []fakeFailure{{status: http.StatusInternalServerError, message: "cannot roll back the site"}}
		fake.mu.Unlock()
		if rec := b.post("/projects/"+ref+"/site/rollback", url.Values{
			"csrf":   {csrfFrom(t, b.get("/projects/"+ref+"/site").Body.String())},
			"number": {"2"},
		}); rec.Code != http.StatusSeeOther {
			t.Fatalf("a 5xx answered %d", rec.Code)
		}
		body := b.get("/projects/" + ref + "/site").Body.String()
		if !strings.Contains(body, unconfirmed) {
			t.Fatalf("the page does not say the rollback was not confirmed:\n%s", body)
		}
		if strings.Contains(body, "did not answer") {
			t.Fatalf("a 5xx is described as no answer:\n%s", body)
		}
		if strings.Contains(body, "cannot roll back the site") {
			t.Fatalf("a 5xx is reported as a plain refusal:\n%s", body)
		}
	})

	t.Run("no answer says the same", func(t *testing.T) {
		fake, _, b, ref := siteWithLive(t)
		fake.mu.Lock()
		fake.rollbackFailures = []fakeFailure{{status: 0}}
		fake.mu.Unlock()
		if rec := b.post("/projects/"+ref+"/site/rollback", url.Values{
			"csrf":   {csrfFrom(t, b.get("/projects/"+ref+"/site").Body.String())},
			"number": {"2"},
		}); rec.Code != http.StatusSeeOther {
			t.Fatalf("no answer answered %d", rec.Code)
		}
		body := b.get("/projects/" + ref + "/site").Body.String()
		if !strings.Contains(body, unconfirmed) {
			t.Fatalf("the page does not say the rollback was not confirmed:\n%s", body)
		}
	})

	t.Run("a 2xx about another deploy is not confirmed either", func(t *testing.T) {
		for _, answer := range []string{`{}`, `{"number": 1, "live": true}`} {
			fake, _, b, ref := siteWithLive(t)
			fake.mu.Lock()
			fake.rollbackAnswers = []string{answer}
			fake.mu.Unlock()
			if rec := b.post("/projects/"+ref+"/site/rollback", url.Values{
				"csrf":   {csrfFrom(t, b.get("/projects/"+ref+"/site").Body.String())},
				"number": {"2"},
			}); rec.Code != http.StatusSeeOther {
				t.Fatalf("%s answered %d", answer, rec.Code)
			}
			body := b.get("/projects/" + ref + "/site").Body.String()
			if !strings.Contains(body, unconfirmed) {
				t.Fatalf("%s does not read as unconfirmed:\n%s", answer, body)
			}
			if strings.Contains(body, "deploy 0 is live") {
				t.Fatalf("%s reads as deploy 0:\n%s", answer, body)
			}
		}
	})

	t.Run("a 401 ends the session as everywhere", func(t *testing.T) {
		fake, _, b, ref := siteWithLive(t)
		fake.mu.Lock()
		fake.rollbackFailures = []fakeFailure{{status: http.StatusUnauthorized, message: "the access token is not valid"}}
		fake.mu.Unlock()
		rec := b.post("/projects/"+ref+"/site/rollback", url.Values{
			"csrf":   {csrfFrom(t, b.get("/projects/"+ref+"/site").Body.String())},
			"number": {"2"},
		})
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("a 401 answered %d", rec.Code)
		}
		if b.jar[sessionCookie] != "" {
			t.Fatalf("the session survives a 401")
		}
		if !strings.Contains(rec.Body.String(), "the session is over") {
			t.Fatalf("the page does not say the session ended:\n%s", rec.Body.String())
		}
	})

	t.Run("a number that is not one is refused without asking the API", func(t *testing.T) {
		fake, _, b, ref := siteWithLive(t)
		for _, number := range []string{"", "0", "-1", "two", "1.5", "+2", "2 2"} {
			rec := b.post("/projects/"+ref+"/site/rollback", url.Values{
				"csrf":   {csrfFrom(t, b.get("/projects/"+ref+"/site").Body.String())},
				"number": {number},
			})
			if rec.Code != http.StatusSeeOther {
				t.Fatalf("the number %q answered %d", number, rec.Code)
			}
			if !strings.Contains(rec.Header().Get("Location"), "/site") {
				t.Fatalf("the number %q redirected to %q", number, rec.Header().Get("Location"))
			}
			body := b.get("/projects/" + ref + "/site").Body.String()
			if !strings.Contains(body, "is not a deploy number") {
				t.Fatalf("the number %q is not refused on the page:\n%s", number, body)
			}
		}
		if got := fake.rollbacksMade(); len(got) != 0 {
			t.Fatalf("a number that is not one reached the API: %v", got)
		}
	})

	t.Run("a post without the forgery token is refused and moves nothing", func(t *testing.T) {
		fake, _, b, ref := siteWithLive(t)
		rec := b.post("/projects/"+ref+"/site/rollback", url.Values{"number": {"2"}})
		if rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403", rec.Code)
		}
		if got := fake.rollbacksMade(); len(got) != 0 {
			t.Fatalf("a refused post reached the API: %v", got)
		}
	})
}

func TestNotices(t *testing.T) {
	t.Run("a notice is shown once and only to its session", func(t *testing.T) {
		fake, handler, b, ref := siteFixture(t)
		fake.deploySite(ref, nil, aDeploy(1, "ada@example.com", aTime, 1, 1))
		page := b.get("/projects/" + ref + "/site")
		rec := b.post("/projects/"+ref+"/site/rollback", url.Values{
			"csrf":   {csrfFrom(t, page.Body.String())},
			"number": {"1"},
		})
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("the rollback = %d", rec.Code)
		}

		stranger := newBrowser(t, handler)
		stranger.signIn("console@example.com", "a good password")
		if strings.Contains(stranger.get("/organizations").Body.String(), "deploy 1 is live") {
			t.Fatalf("another session sees the notice")
		}

		if !strings.Contains(b.get("/projects/"+ref+"/site").Body.String(), "deploy 1 is live") {
			t.Fatalf("the notice is not shown to its own session")
		}
		if strings.Contains(b.get("/projects/"+ref+"/site").Body.String(), "deploy 1 is live") {
			t.Fatalf("the notice is shown twice")
		}
	})

	t.Run("nothing from the query string reaches the page", func(t *testing.T) {
		_, _, b, ref := siteFixture(t)
		for _, path := range []string{
			"/organizations/personal/projects?notice=hello+there&error=and+this",
			"/access-tokens?notice=hello+there&error=and+this",
			"/projects/" + ref + "/site?notice=hello+there&error=and+this",
			"/projects/" + ref + "?notice=hello+there&error=and+this",
		} {
			body := b.get(path).Body.String()
			if strings.Contains(body, "hello there") || strings.Contains(body, "and this") {
				t.Fatalf("%s shows text from its own query string:\n%s", path, body)
			}
		}
	})

	t.Run("the redirect of a delete carries the notice in the session", func(t *testing.T) {
		fake, _, b, ref := siteFixture(t)
		confirm := b.get("/organizations/personal/projects/" + ref + "/delete")
		rec := b.post("/organizations/personal/projects/"+ref+"/delete", url.Values{
			"csrf": {csrfFrom(t, confirm.Body.String())},
		})
		if rec.Code != http.StatusSeeOther || strings.Contains(rec.Header().Get("Location"), "notice=") {
			t.Fatalf("the delete = %d %q", rec.Code, rec.Header().Get("Location"))
		}
		body := b.get(rec.Header().Get("Location")).Body.String()
		if !strings.Contains(body, "project "+ref+" is being deleted") {
			t.Fatalf("the list does not say the project is going:\n%s", body)
		}
		fake.mu.Lock()
		_, still := fake.projects[ref]
		fake.mu.Unlock()
		if still {
			t.Fatalf("the project is still there")
		}
	})

	t.Run("the error page shows its message once and is titled Error", func(t *testing.T) {
		fake, _, b, ref := siteFixture(t)
		fake.mu.Lock()
		fake.failNext["GET /v1/projects/"+ref] = fakeFailure{status: 500, message: "the platform is having a bad day"}
		fake.mu.Unlock()
		body := b.get("/projects/" + ref).Body.String()
		if got := strings.Count(body, "the platform is having a bad day"); got != 1 {
			t.Fatalf("the message appears %d times:\n%s", got, body)
		}
		if !strings.Contains(body, "<title>Error · Sibilla</title>") {
			t.Fatalf("the error page has no title of its own:\n%s", body)
		}
	})
}

func TestStaticFiles(t *testing.T) {
	_, handler, _, _ := siteFixture(t)

	t.Run("the stylesheet and the tokens answer without a session", func(t *testing.T) {
		for name, contentType := range map[string]string{
			"tokens.css":  "text/css; charset=utf-8",
			"console.css": "text/css; charset=utf-8",
			"mark.svg":    "image/svg+xml",
		} {
			rec := newBrowser(t, handler).get("/static/" + name)
			if rec.Code != http.StatusOK {
				t.Fatalf("GET /static/%s = %d", name, rec.Code)
			}
			if got := rec.Header().Get("Content-Type"); got != contentType {
				t.Fatalf("/static/%s has Content-Type %q, want %q", name, got, contentType)
			}
			if rec.Header().Get("X-Content-Type-Options") != "nosniff" {
				t.Fatalf("/static/%s is served without nosniff", name)
			}
			if rec.Header().Get("ETag") == "" {
				t.Fatalf("/static/%s has no ETag", name)
			}
			if rec.Header().Get("Cache-Control") != "public, max-age=0, must-revalidate" {
				t.Fatalf("/static/%s is cached: %q", name, rec.Header().Get("Cache-Control"))
			}
		}
	})

	t.Run("an If-None-Match of the ETag is a 304", func(t *testing.T) {
		first := newBrowser(t, handler).get("/static/tokens.css")
		etag := first.Header().Get("ETag")
		req := newRequestWithHeader(http.MethodGet, "/static/tokens.css", "If-None-Match", etag)
		rec := newBrowser(t, handler).do(req)
		if rec.Code != http.StatusNotModified {
			t.Fatalf("a matching If-None-Match = %d, want 304", rec.Code)
		}
		if rec.Body.Len() != 0 {
			t.Fatalf("a 304 carries a body")
		}
	})

	t.Run("another tag is the file", func(t *testing.T) {
		req := newRequestWithHeader(http.MethodGet, "/static/tokens.css", "If-None-Match", `"something else"`)
		rec := newBrowser(t, handler).do(req)
		if rec.Code != http.StatusOK {
			t.Fatalf("a different If-None-Match = %d, want 200", rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "--sib-bg") {
			t.Fatalf("the answer is not the tokens")
		}
	})

	t.Run("a name that is not a file is a 404", func(t *testing.T) {
		for _, name := range []string{"nope.css", "templates%2Flayout.html", "console.css%00", "tokens.css%2f"} {
			if rec := newBrowser(t, handler).get("/static/" + name); rec.Code != http.StatusNotFound {
				t.Fatalf("GET /static/%s = %d, want 404", name, rec.Code)
			}
		}
	})

	t.Run("the pages load the stylesheet and hold no style of their own", func(t *testing.T) {
		_, _, signedIn, ref := siteFixture(t)
		for _, path := range []string{"/organizations", "/access-tokens", "/projects/" + ref, "/projects/" + ref + "/site"} {
			body := signedIn.get(path).Body.String()
			if !strings.Contains(body, `<link rel="stylesheet" href="/static/tokens.css">`) {
				t.Fatalf("%s does not load the tokens:\n%s", path, body)
			}
			if !strings.Contains(body, `<link rel="stylesheet" href="/static/console.css">`) {
				t.Fatalf("%s does not load the stylesheet:\n%s", path, body)
			}
			if strings.Contains(body, "<style") || strings.Contains(body, "style=") {
				t.Fatalf("%s carries a style of its own:\n%s", path, body)
			}
		}
	})
}

func TestConsoleURLSetting(t *testing.T) {
	refused := []struct {
		name  string
		value string
		names string
	}{
		{"empty", "", "missing: SIBILLA_CONSOLE_URL"},
		{"plain http", "http://console.sibilla.example.com", "http"},
		{"another host", "https://sibilla.example.com", "console.<domain>"},
		{"a path", "https://console.sibilla.example.com/projects", "path"},
		{"a query", "https://console.sibilla.example.com?a=b", "query"},
		{"credentials", "https://user:pw@console.sibilla.example.com", "credentials"},
		{"not a url", "console sibilla", "console.<domain>"},
		{"a bad port", "https://console.sibilla.example.com:0", "port"},
		{"no domain", "https://console.", "console.<domain>"},
		{"an underscore in the domain", "https://console.exa_mple..com", "exa_mple..com"},
		{"a doubled dot", "https://console.exa..mple.com", "exa..mple.com"},
		{"an ip address", "https://console.127.0.0.1", "IP address"},
	}
	for _, test := range refused {
		t.Run(test.name, func(t *testing.T) {
			t.Setenv("SIBILLA_CONSOLE_LISTEN_ADDR", "0.0.0.0:8080")
			t.Setenv("SIBILLA_CONSOLE_URL", test.value)
			t.Setenv("SIBILLA_API_URL", "http://sibilla-api.sibilla-system.svc")
			_, err := configFromEnv()
			if err == nil {
				t.Fatalf("%q was accepted", test.value)
			}
			if !strings.Contains(err.Error(), test.names) {
				t.Fatalf("%q is refused with %q, which does not mention %q", test.value, err.Error(), test.names)
			}
		})
	}

	t.Run("a good one is the platform's address", func(t *testing.T) {
		t.Setenv("SIBILLA_CONSOLE_LISTEN_ADDR", "0.0.0.0:8080")
		t.Setenv("SIBILLA_API_URL", "http://sibilla-api.sibilla-system.svc")
		for raw, want := range map[string]string{
			"https://console.sibilla.example.com":       "https://sibilla.example.com",
			"https://console.sibilla.localhost:18443":   "https://sibilla.localhost:18443",
			"https://console.sibilla.example.com/":      "https://sibilla.example.com",
			" https://console.sibilla.example.com ":     "https://sibilla.example.com",
			"https://CONSOLE.Sibilla.Example.COM:18443": "https://sibilla.example.com:18443",
		} {
			t.Setenv("SIBILLA_CONSOLE_URL", raw)
			c, err := configFromEnv()
			if err != nil {
				t.Fatalf("%q: configFromEnv: %v", raw, err)
			}
			address, err := parseConsoleURL(c.ConsoleURL)
			if err != nil {
				t.Fatalf("%q: parseConsoleURL: %v", raw, err)
			}
			if got := address.String(); got != want {
				t.Fatalf("%q is the platform %q, want %q", raw, got, want)
			}
			if c.APIURL != "http://sibilla-api.sibilla-system.svc" {
				t.Fatalf("the API setting is ignored: %q", c.APIURL)
			}
		}
	})

	t.Run("the API address is required too", func(t *testing.T) {
		t.Setenv("SIBILLA_CONSOLE_LISTEN_ADDR", "0.0.0.0:8080")
		t.Setenv("SIBILLA_CONSOLE_URL", "https://console.sibilla.example.com")
		t.Setenv("SIBILLA_API_URL", "")
		if _, err := configFromEnv(); err == nil || !strings.Contains(err.Error(), "SIBILLA_API_URL") {
			t.Fatalf("a missing SIBILLA_API_URL is accepted: %v", err)
		}
	})
}

func TestARefIsEscapedInTheAPIPath(t *testing.T) {
	// A ref decoded out of the address that holds a slash, a question mark or a
	// hash would reach another route, or carry a query, if it went in unescaped.
	for _, test := range []struct{ ref, escaped string }{
		{"a%2Fb", "/v1/projects/a%2Fb"},
		{"a%3Fb", "/v1/projects/a%3Fb"},
		{"a%23b", "/v1/projects/a%23b"},
	} {
		t.Run(test.ref, func(t *testing.T) {
			fake, _, b, ref := siteFixture(t)
			b.get("/projects/" + test.ref)
			b.get("/projects/" + test.ref + "/site")
			page := b.get("/projects/" + ref + "/site")
			b.post("/projects/"+test.ref+"/site/rollback", url.Values{
				"csrf":   {csrfFrom(t, page.Body.String())},
				"number": {"1"},
			})

			var read, rolled bool
			for _, path := range fake.escapedPaths() {
				switch path {
				case test.escaped, test.escaped + "/api-keys":
					read = true
				case "/platform/projects" + strings.TrimPrefix(test.escaped, "/v1/projects") + "/site/rollback":
					rolled = true
				}
			}
			if !read {
				t.Fatalf("the ref reached the API unescaped: %v", fake.escapedPaths())
			}
			if !rolled {
				t.Fatalf("the rollback's ref reached the API unescaped: %v", fake.escapedPaths())
			}
		})
	}
}

func TestNoticesOfOneSessionAtOnce(t *testing.T) {
	// Two requests of one browser can reach the same session at once: the
	// notices are kept and taken under one lock, and each one is shown once.
	const rounds = 200
	session := &session{id: "one", csrf: "csrf"}
	taken := make(chan string, rounds*2)
	var wg sync.WaitGroup
	for i := 0; i < rounds; i++ {
		wg.Add(2)
		go func(i int) {
			defer wg.Done()
			session.keepNotice("success", fmt.Sprintf("kept %d", i))
		}(i)
		go func() {
			defer wg.Done()
			if kept := session.takeNotice(); kept.Message != "" {
				taken <- kept.Message
			}
		}()
	}
	wg.Wait()
	close(taken)

	seen := map[string]int{}
	for message := range taken {
		seen[message]++
	}
	for message, count := range seen {
		if count > 1 {
			t.Fatalf("%q was shown %d times", message, count)
		}
	}
	// Every notice taken was one that was kept, and none twice: the keeps and
	// the takes interleave, so how many are taken is the number of keeps a take
	// found in place, never more.
	shown := 0
	for _, count := range seen {
		shown += count
	}
	if shown > rounds {
		t.Fatalf("%d notices were shown, and only %d were kept", shown, rounds)
	}
	// And what is left is one notice at most, never a mix of two.
	if left := session.takeNotice(); left.Message != "" {
		if again := session.takeNotice(); again.Message != "" {
			t.Fatalf("two notices were left over: %q and %q", left.Message, again.Message)
		}
	}
}

func TestTheRollbackIsNeverSentTwice(t *testing.T) {
	// A second server that records every request it gets: Go's client would
	// follow a 307 by sending the body again, and the console's must not.
	var mu sync.Mutex
	var reached int
	second := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		reached++
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"number": 1, "live": true}`))
	}))
	t.Cleanup(second.Close)

	fake, _, b, ref := siteFixture(t)
	live := 1
	fake.deploySite(ref, &live,
		aDeploy(2, "ada@example.com", aTime, 1, 1),
		aDeploy(1, "ada@example.com", aTime, 1, 1),
	)
	fake.mu.Lock()
	fake.rollbackRedirects = []string{second.URL + "/platform/projects/" + ref + "/site/rollback"}
	fake.mu.Unlock()

	rec := b.post("/projects/"+ref+"/site/rollback", url.Values{
		"csrf":   {csrfFrom(t, b.get("/projects/"+ref+"/site").Body.String())},
		"number": {"2"},
	})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("a redirect answered %d, want the page back", rec.Code)
	}
	mu.Lock()
	sent := reached
	mu.Unlock()
	if sent != 0 {
		t.Fatalf("the rollback was sent again to the redirect's address %d time(s)", sent)
	}
	body := b.get("/projects/" + ref + "/site").Body.String()
	if !strings.Contains(body, "the platform did not confirm the rollback") {
		t.Fatalf("a redirect does not read as an unconfirmed rollback:\n%s", body)
	}
}
