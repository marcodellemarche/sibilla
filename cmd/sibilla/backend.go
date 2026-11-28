package main

import (
	"errors"
	"fmt"
	"net/http"
	"strings"

	"sibilla/internal/config"
)

// createFlags are the flags create takes.
var createFlags = merge(boolFlags("--json", "--no-backend"), valueFlags("--org"))

// create makes a project, with a backend or only a site.
func (c *cli) create(args []string) int {
	parsed, err := parse(args, createFlags)
	if err != nil {
		return c.fail(err)
	}
	if len(parsed.positionals) != 1 || strings.TrimSpace(parsed.positionals[0]) == "" {
		return c.fail(&usageError{
			message: "create takes the name of the new project, and only that",
			hint:    "run sibilla create <name>, or sibilla create <name> --no-backend for a project that is only a site",
		})
	}
	name := parsed.positionals[0]
	backend := !parsed.given("--no-backend")

	signedIn, err := c.session()
	if err != nil {
		return c.fail(err)
	}
	organization, err := pickOrganization(signedIn.client, parsed.value("--org"))
	if err != nil {
		return c.fail(err)
	}
	project, err := signedIn.client.CreateProject(name, organization, backend)
	if err != nil {
		return c.fail(err)
	}
	// A platform older than projects without a backend ignores the field and
	// installs one.
	if !backend && project.Status != "INACTIVE" {
		return c.fail(&config.Error{
			Message: fmt.Sprintf("the platform made %s (%s) with a backend: it does not know projects without one", project.Name, project.Ref),
			Hint:    "delete it from the console if it is not wanted, and ask whoever runs the platform to upgrade it",
		})
	}
	address, err := config.ParseAddress(signedIn.platform.Address)
	if err != nil {
		return c.fail(err)
	}
	site := address.Site(project.Ref)

	if c.json() {
		return c.writeJSON(struct {
			Name   string `json:"name"`
			Ref    string `json:"ref"`
			Status string `json:"status"`
			Site   string `json:"site"`
			URL    string `json:"url"`
		}{Name: project.Name, Ref: project.Ref, Status: statusWord(project.Status), Site: site, URL: address.Project(project.Ref)})
	}
	c.t.Success(fmt.Sprintf("%s (%s) is created", project.Name, project.Ref))
	out := c.t.Out.Writer()
	fmt.Fprintf(out, "Its site answers at %s once something is deployed.\n", site)
	if backend {
		fmt.Fprintf(out, "Its backend is %s: run sibilla projects to watch it.\n", paintStatus(c.t.Out, statusWord(project.Status)))
		return exitOK
	}
	fmt.Fprintf(out, "It has no backend: deploy with sibilla deploy <dir> --project %s, and add one with sibilla backend add --project %s.\n",
		project.Ref, project.Ref)
	return exitOK
}

// pickOrganization is the organization --org names, by slug or by name, else
// the caller's only one.
func pickOrganization(client *config.Client, wanted string) (string, error) {
	organizations, err := client.Organizations()
	if err != nil {
		return "", err
	}
	slugs := make([]string, 0, len(organizations))
	for _, organization := range organizations {
		slugs = append(slugs, organization.ID)
	}
	if wanted != "" {
		for _, organization := range organizations {
			if organization.ID == wanted || organization.Name == wanted {
				return organization.ID, nil
			}
		}
		return "", &config.Error{
			Message: fmt.Sprintf("you are not a member of an organization %q", wanted),
			Hint:    "pass --org with one of yours: " + strings.Join(slugs, ", "),
		}
	}
	switch len(organizations) {
	case 0:
		return "", &config.Error{
			Message: "you are not a member of any organization",
			Hint:    "ask whoever runs the platform to add you to one",
		}
	case 1:
		return organizations[0].ID, nil
	}
	return "", &usageError{
		message: fmt.Sprintf("you are a member of %d organizations, and create needs to know which one", len(organizations)),
		hint:    "pass --org with one of them: " + strings.Join(slugs, ", "),
	}
}

// backendFlags are the flags the backend commands take.
var backendFlags = merge(boolFlags("--json", "--without-copy"), valueFlags("--project", "--confirm"))

// backend says whether a project has a backend, or adds or removes it.
func (c *cli) backend(args []string) int {
	parsed, err := parse(args, backendFlags)
	if err != nil {
		return c.fail(err)
	}
	action := ""
	if len(parsed.positionals) > 0 {
		action = parsed.positionals[0]
	}
	if len(parsed.positionals) > 1 || action != "" && action != "add" && action != "remove" {
		return c.fail(&usageError{
			message: "backend takes nothing, add or remove",
			hint:    "run sibilla backend, sibilla backend add or sibilla backend remove",
		})
	}
	if action != "remove" && (parsed.has("--confirm") || parsed.given("--without-copy")) {
		return c.fail(&usageError{
			message: "--confirm and --without-copy are flags of backend remove",
			hint:    "run sibilla backend remove --confirm <name>",
		})
	}
	if action == "remove" && !parsed.has("--confirm") && !c.stdinTerminal() {
		return c.fail(&usageError{
			message: "removing a backend off a terminal needs the project's name in --confirm",
			hint:    "run sibilla backend remove --confirm <name>",
		})
	}

	signedIn, err := c.session()
	if err != nil {
		return c.fail(err)
	}
	project, err := c.siteProject(signedIn, parsed.value("--project"), "backend")
	if err != nil {
		return c.fail(err)
	}

	switch action {
	case "add":
		return c.addBackend(signedIn, project)
	case "remove":
		return c.removeBackend(signedIn, project, parsed)
	default:
		return c.showBackend(project)
	}
}

// backendDocument is what the backend commands print with --json.
type backendDocument struct {
	Project projectDocument `json:"project"`
	Backend bool            `json:"backend"`
	Status  string          `json:"status"`
}

func documentOfBackend(project config.Project) backendDocument {
	return backendDocument{
		Project: projectDocument{Name: project.Name, Ref: project.Ref},
		Backend: project.Status != "INACTIVE",
		Status:  statusWord(project.Status),
	}
}

func (c *cli) showBackend(project config.Project) int {
	if c.json() {
		return c.writeJSON(documentOfBackend(project))
	}
	out := c.t.Out.Writer()
	if project.Status == "INACTIVE" {
		fmt.Fprintf(out, "%s (%s) has no backend: add one with sibilla backend add\n", project.Name, project.Ref)
		return exitOK
	}
	fmt.Fprintf(out, "%s (%s) has a backend: %s\n", project.Name, project.Ref, paintStatus(c.t.Out, statusWord(project.Status)))
	return exitOK
}

func (c *cli) addBackend(signedIn session, project config.Project) int {
	added, err := signedIn.client.AddBackend(project.Ref)
	if err != nil {
		return c.fail(err)
	}
	if c.json() {
		return c.writeJSON(documentOfBackend(added))
	}
	c.t.Success(fmt.Sprintf("%s (%s) is getting a backend: %s", project.Name, project.Ref, statusWord(added.Status)))
	fmt.Fprintln(c.t.Out.Writer(), "Run sibilla backend to watch it, and sibilla link once it is healthy.")
	return exitOK
}

// removeBackend takes a project's backend down once the person typed its name.
// Whether a final copy is taken is the platform's: with backups it always is,
// without them the person says the data may go.
func (c *cli) removeBackend(signedIn session, project config.Project, parsed parsedArgs) int {
	switch project.Status {
	case "INACTIVE":
		return c.fail(&config.Error{
			Message: fmt.Sprintf("the project %s (%s) has no backend", project.Name, project.Ref),
			Hint:    "add one with sibilla backend add",
		})
	case "PAUSING":
		return c.fail(&config.Error{
			Message: fmt.Sprintf("the backend of %s (%s) is being removed already", project.Name, project.Ref),
			Hint:    "run sibilla backend to watch it",
		})
	}
	withoutCopy := parsed.given("--without-copy")
	backups, known, err := backupsOf(signedIn.client, project.Ref)
	if err != nil {
		return c.fail(err)
	}
	if known && backups.Enabled && withoutCopy {
		return c.fail(&config.Error{
			Message: fmt.Sprintf("the platform keeps backups, so the backend of %s (%s) always leaves a final copy", project.Name, project.Ref),
			Hint:    "run it again without --without-copy",
		})
	}
	if known && !backups.Enabled && !withoutCopy {
		return c.fail(&config.Error{
			Message: fmt.Sprintf("the platform keeps no backups, so removing the backend of %s (%s) loses its data", project.Name, project.Ref),
			Hint:    "pass --without-copy to remove it anyway",
		})
	}

	typed := parsed.value("--confirm")
	if !parsed.has("--confirm") {
		c.explainRemoval(signedIn, project, withoutCopy)
		answer, err := c.ask("type the project's name to remove its backend:")
		if err != nil {
			return c.fail(err)
		}
		typed = answer
	}
	if typed != project.Name {
		return c.fail(&config.Error{
			Message: fmt.Sprintf("%q is not the name of the project %s (%s), so nothing was removed", typed, project.Name, project.Ref),
			Hint:    "type the name exactly as sibilla projects shows it",
		})
	}

	removed, err := signedIn.client.RemoveBackend(project.Ref, project.Name, withoutCopy)
	if err != nil {
		return c.fail(withoutCopyHint(err))
	}
	if c.json() {
		return c.writeJSON(struct {
			backendDocument
			FinalCopy bool `json:"final_copy"`
		}{backendDocument: documentOfBackend(removed), FinalCopy: !withoutCopy})
	}
	address, err := config.ParseAddress(signedIn.platform.Address)
	if err != nil {
		return c.fail(err)
	}
	c.t.Success(fmt.Sprintf("the backend of %s (%s) is going: %s", project.Name, project.Ref, statusWord(removed.Status)))
	out := c.t.Out.Writer()
	if withoutCopy {
		fmt.Fprintln(out, "No copy of its data is kept.")
	} else {
		fmt.Fprintln(out, "Its final copy goes to the platform's backups before anything is deleted; sibilla-api admin restore brings it back into a new project.")
	}
	fmt.Fprintf(out, "The site stays at %s. Run sibilla backend to watch it.\n", address.Site(project.Ref))
	return exitOK
}

// backupsOf reads whether the project's backend is backed up. A backend that
// is not healthy cannot say, which known reports, and the platform then decides
// on the removal alone.
func backupsOf(client *config.Client, ref string) (backups config.Backups, known bool, err error) {
	backups, err = client.Backups(ref)
	var refusal *config.Error
	if errors.As(err, &refusal) && refusal.Status == http.StatusConflict {
		return config.Backups{}, false, nil
	}
	if err != nil {
		return config.Backups{}, false, err
	}
	return backups, true, nil
}

// explainRemoval says on stderr what goes, what stays and where the final copy
// will be, before the name is asked.
func (c *cli) explainRemoval(signedIn session, project config.Project, withoutCopy bool) {
	site := signedIn.platform.Address
	if address, err := config.ParseAddress(signedIn.platform.Address); err == nil {
		site = address.Site(project.Ref)
	}
	out := c.t.Err.Writer()
	fmt.Fprintf(out, "Removing the backend of %s (%s) deletes its database, its users, its files, its functions and their secrets, and its keys.\n",
		project.Name, project.Ref)
	fmt.Fprintf(out, "The site at %s, its domains and its sign-in settings stay.\n", site)
	if withoutCopy {
		fmt.Fprintln(out, "No copy of the data is kept.")
	} else {
		fmt.Fprintln(out, "A final copy goes to the platform's backups first.")
	}
}

// withoutCopyHint adds the flag to the platform's refusal of a removal without
// backups, which is the one a person fixes on this command line.
func withoutCopyHint(err error) error {
	var refusal *config.Error
	if !errors.As(err, &refusal) || refusal.Status != http.StatusConflict || !strings.Contains(refusal.Message, "without_copy") {
		return err
	}
	return &config.Error{Message: refusal.Message, Hint: "pass --without-copy to remove it anyway", Status: refusal.Status}
}

// createHelp is the help of create.
const createHelp = `Usage:
  sibilla create <name> [--org <slug>] [--no-backend] [--json]

create makes a project and prints its ref and where its site answers. With
--no-backend the project is only a site: sibilla deploy, rollback and domains
work on it, and sibilla backend add gives it a backend later.

Flags:
  --org <slug>    the organization, needed when you are in more than one
  --no-backend    a project that is only a site
  --json          one JSON document on stdout, for a script
`

// backendHelp is the help of the backend commands.
const backendHelp = `Usage:
  sibilla backend [--project <name-or-ref>] [--json]
  sibilla backend add [--project <name-or-ref>] [--json]
  sibilla backend remove [--project <name-or-ref>] [--confirm <name>] [--without-copy] [--json]

backend says whether a project has a backend and its status. add gives a
project that is only a site a backend. remove deletes the backend, its database,
users, files, functions and keys, and keeps the site, its domains and its
address; it asks for the project's name, or takes it in --confirm. Without
--project it is the project linked to this directory.

Flags:
  --project <p>    the project, by ref or by name
  --confirm <n>    the project's name, typed back, for a script
  --without-copy   remove it on a platform with no backups, losing the data
  --json           one JSON document on stdout, for a script
`
