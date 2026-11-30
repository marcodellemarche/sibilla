package main

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"

	"sibilla/internal/config"
	"sibilla/internal/terminal"
)

// deployFlags are the flags deploy takes, for files and for an image.
var deployFlags = merge(boolFlags("--json", "--no-wait"), valueFlags("--project", "--image", "--port", "--memory"))

// rollbackFlags are the flags rollback takes.
var rollbackFlags = merge(boolFlags("--json", "--no-wait"), valueFlags("--project"))

// deploySite uploads a built folder to a project and prints where it is live.
// Everything that can be checked without the platform is checked first, so a
// folder the platform would refuse costs no upload.
func (c *cli) deploySite(args []string) int {
	parsed, err := parse(args, deployFlags)
	if err != nil {
		return c.fail(err)
	}
	if parsed.has("--image") {
		return c.deployImage(parsed)
	}
	for _, flag := range []string{"--port", "--memory", "--no-wait"} {
		if parsed.has(flag) || parsed.given(flag) {
			return c.fail(&usageError{
				message: flag + " is for the deploy of an image",
				hint:    "run sibilla deploy --image <reference> " + flag + ", or sibilla deploy <dir> for a folder",
			})
		}
	}
	if len(parsed.positionals) == 0 {
		return c.fail(&usageError{
			message: "deploy needs the built folder or an image",
			hint:    "run sibilla deploy <dir>, the folder that holds index.html, or sibilla deploy --image <reference>",
		})
	}
	if len(parsed.positionals) > 1 {
		return c.fail(&usageError{
			message: fmt.Sprintf("deploy takes one folder, and %q is a second one", parsed.positionals[1]),
			hint:    "run sibilla deploy <dir>",
		})
	}
	folder := parsed.positionals[0]

	// Everything a person can fix without the platform comes first, so a folder
	// the platform would refuse costs no request at all.
	signedIn, err := c.session()
	if err != nil {
		return c.fail(err)
	}
	if info, err := os.Stat(folder); err != nil {
		return c.fail(&config.Error{
			Message: fmt.Sprintf("cannot read %s", folder),
			Hint:    "pass the built folder, the one that holds index.html",
		})
	} else if !info.IsDir() {
		return c.fail(&config.Error{
			Message: fmt.Sprintf("%s is a file, not a folder", folder),
			Hint:    "pass the built folder, the one that holds index.html",
		})
	}

	files, err := scanSiteFolder(folder)
	if err != nil {
		return c.fail(err)
	}

	project, err := c.siteProject(signedIn, parsed.value("--project"), "deploy")
	if err != nil {
		return c.fail(err)
	}

	// The check before the upload: a project that is not ready, a token that is
	// not valid and a platform without site deploys are all refused here.
	if _, err := signedIn.client.Site(project.Ref); err != nil {
		return c.fail(notReady(err, project))
	}

	archive, size, err := files.archive()
	if err != nil {
		return c.fail(err)
	}
	defer archive.Close()

	var step *terminal.Step
	if !c.json() {
		step = c.t.Start("deploying " + project.Name)
	}
	deploy, err := signedIn.client.DeploySite(project.Ref, archive, size)
	if err != nil {
		if step != nil {
			step.Failed("deploying " + project.Name)
		}
		return c.fail(err)
	}
	// The step's last line is the result, so a deploy prints where it is live
	// and nothing else: on a terminal it replaces the spinner, off one it is the
	// second plain line.
	live := fmt.Sprintf("%s (deploy %d) is live at %s", project.Name, deploy.Number, deploy.URL)
	if step != nil {
		step.Done(live)
	}

	if c.json() {
		return c.writeJSON(documentOfDeploy(project, deploy))
	}
	return exitOK
}

// rollbackSite makes an earlier deploy live. No confirmation is asked: a
// rollback is undone by a rollback.
func (c *cli) rollbackSite(args []string) int {
	parsed, err := parse(args, rollbackFlags)
	if err != nil {
		return c.fail(err)
	}
	if len(parsed.positionals) > 1 {
		return c.fail(&usageError{
			message: fmt.Sprintf("rollback takes one number, and %q is a second one", parsed.positionals[1]),
			hint:    "run sibilla rollback [number]",
		})
	}
	number := 0
	if len(parsed.positionals) == 1 {
		number, err = deployNumber(parsed.positionals[0])
		if err != nil {
			return c.fail(err)
		}
	}

	signedIn, err := c.session()
	if err != nil {
		return c.fail(err)
	}
	project, err := c.siteProject(signedIn, parsed.value("--project"), "rollback")
	if err != nil {
		return c.fail(err)
	}

	deploy, err := signedIn.client.RollbackSite(project.Ref, number)
	if err != nil {
		return c.fail(withRollbackHint(notReady(err, project), signedIn, project))
	}
	if !deploy.Settled() {
		return c.follow(signedIn, project, deploy, parsed.given("--no-wait"))
	}

	if c.json() {
		return c.writeJSON(documentOfDeploy(project, deploy))
	}
	c.t.Success(fmt.Sprintf("%s (deploy %d) is live at %s", project.Name, deploy.Number, deploy.URL))
	return exitOK
}

// notReady is the 409 of a project that is not healthy, in the design system's
// words: the platform says it in its own, with the ref and the status code, and
// a person waiting for an install wants the project's name and what to do.
func notReady(err error, project config.Project) error {
	var refusal *config.Error
	if !errors.As(err, &refusal) || refusal.Status != http.StatusConflict {
		return err
	}
	// The platform's other 409s are a deploy that is live already and one that
	// is not there, which keep their own message.
	if !strings.Contains(refusal.Message, "not ready") && !strings.Contains(refusal.Message, "cannot be changed") {
		return err
	}
	return &config.Error{
		Message: fmt.Sprintf("the project %s (%s) is not ready yet", project.Name, project.Ref),
		Hint:    "run sibilla projects to watch it, or wait a minute and try again",
	}
}

// deployNumber reads the number a rollback names: a whole number from 1.
func deployNumber(arg string) (int, error) {
	number, err := strconv.Atoi(arg)
	if err != nil || number < 1 || strings.HasPrefix(arg, "+") || strings.ContainsAny(arg, " ") {
		return 0, &usageError{
			message: fmt.Sprintf("%q is not a deploy number", arg),
			hint:    "run sibilla rollback <number>, a whole number from 1, or sibilla rollback for the one before",
		}
	}
	return number, nil
}

// withRollbackHint adds what to do next to the refusals that have something to
// do about them.
func withRollbackHint(err error, signedIn session, project config.Project) error {
	var refusal *config.Error
	if !errors.As(err, &refusal) {
		return err
	}
	switch {
	case strings.Contains(refusal.Message, "nothing is live yet"):
		return &config.Error{
			Message: refusal.Message,
			Hint:    "deploy something first with sibilla deploy <dir>",
		}
	case strings.Contains(refusal.Message, "does not exist"):
		// The console's Site page lists the deploys there are, which is
		// faster than trying numbers one at a time.
		address, err := config.ParseAddress(signedIn.platform.Address)
		if err != nil {
			return err
		}
		return &config.Error{
			Message: refusal.Message,
			Hint:    "see the project's deploys on " + address.Console() + "/projects/" + project.Ref + "/site",
		}
	case strings.Contains(refusal.Message, "is live already"):
		return &config.Error{
			Message: refusal.Message,
			Hint:    "roll back to another number, or run sibilla rollback for the one before",
		}
	}
	return err
}

// siteProject is the project a site command acts on: --project by exact ref, else
// by exact name, else the linked one.
func (c *cli) siteProject(signedIn session, wanted, command string) (config.Project, error) {
	projects, err := signedIn.client.Projects()
	if err != nil {
		return config.Project{}, err
	}
	if wanted != "" {
		ref, err := findProject(projects, wanted, command)
		if err != nil {
			return config.Project{}, err
		}
		return projectByRef(projects, ref)
	}

	linked, err := findLinkedProject(".")
	if err != nil {
		return config.Project{}, err
	}
	project, err := projectByRef(projects, linked.Ref)
	if err != nil {
		var refusal *config.Error
		if errors.As(err, &refusal) {
			return config.Project{}, &config.Error{
				Message: fmt.Sprintf("the project %s, which %s names, is not one of yours on %s",
					linked.Ref, linked.File, signedIn.platform.Address),
				Hint: "run sibilla link <project> to link another one, or pass --project <name-or-ref>",
			}
		}
		return config.Project{}, err
	}
	return project, nil
}

// projectByRef is the project a ref names among the caller's own.
func projectByRef(projects []config.Project, ref string) (config.Project, error) {
	for _, project := range projects {
		if project.Ref == ref {
			return project, nil
		}
	}
	return config.Project{}, &config.Error{Message: fmt.Sprintf("no project has the ref %q", ref)}
}

// projectDocument is the project in the --json documents.
type projectDocument struct {
	Name string `json:"name"`
	Ref  string `json:"ref"`
}

// deployDocument is what deploy, rollback and deploys print with --json.
type deployDocument struct {
	Project   projectDocument `json:"project"`
	Number    int             `json:"number"`
	URL       string          `json:"url,omitempty"`
	CreatedAt string          `json:"created_at,omitempty"`
	CreatedBy *string         `json:"created_by,omitempty"`
	Live      bool            `json:"live"`
	Files     int             `json:"files"`
	Bytes     int64           `json:"bytes"`
	Kind      string          `json:"kind"`
	Image     *string         `json:"image"`
	Digest    *string         `json:"digest"`
	Port      *int            `json:"port"`
	MemoryMiB *int            `json:"memory_mib"`
	State     string          `json:"state"`
	Reason    string          `json:"reason"`
}

// documentOfDeploy is a deploy as --json prints it, with what came from the
// platform cleaned. A platform older than apps names no kind and no state: its
// deploys are files, ready at once.
func documentOfDeploy(project config.Project, deploy config.SiteDeploy) deployDocument {
	document := deployDocument{
		Project:   projectDocument{Name: project.Name, Ref: project.Ref},
		Number:    deploy.Number,
		URL:       terminal.Clean(deploy.URL),
		CreatedAt: terminal.Clean(deploy.CreatedAt),
		Live:      deploy.Live,
		Files:     deploy.Files,
		Bytes:     deploy.Bytes,
		Kind:      terminal.Clean(deploy.Kind),
		Port:      deploy.Port,
		MemoryMiB: deploy.MemoryMiB,
		State:     terminal.Clean(deploy.State),
		Reason:    cleanLines(deploy.Reason),
	}
	if document.Kind == "" {
		document.Kind = config.DeployFiles
	}
	if document.State == "" {
		document.State = config.DeployReady
	}
	if deploy.CreatedBy != nil {
		by := terminal.Clean(*deploy.CreatedBy)
		document.CreatedBy = &by
	}
	if deploy.Image != nil {
		image := terminal.Clean(*deploy.Image)
		document.Image = &image
	}
	if deploy.Digest != nil {
		digest := terminal.Clean(*deploy.Digest)
		document.Digest = &digest
	}
	return document
}

// deployHelp is the help of the three commands, printed by their own --help.
const deployHelp = `Usage:
  sibilla deploy <dir> [--project <name-or-ref>] [--json]
  sibilla deploy --image <reference> [--port <n>] [--memory <MiB>] [--no-wait] [--project <name-or-ref>] [--json]
  sibilla rollback [number] [--no-wait] [--project <name-or-ref>] [--json]
  sibilla deploys [number] [--project <name-or-ref>] [--json]

deploy uploads a built folder to a project's site and prints where it is live.
The folder is the built one, the one that holds index.html. Without --project it
is the project linked to this directory, found the way the official CLI finds it.

deploy --image runs an image you built and pushed, such as ghcr.io/me/app:1.4,
as the project's site. It waits until the app is ready and live, or until the
deploy fails and says why; the deploy that was live serves until then.

rollback makes an earlier deploy live. Without a number it is the deploy before
the live one, and with one it is that deploy, so the same command goes back and
forward. A rollback to an image waits for the app the same way.

deploys lists the project's deploys, and with a number shows one of them.

Flags:
  --project <p>   the project, by ref or by name
  --image <ref>   the image to run, by tag or by digest
  --port <n>      the port the app listens on, 3000 by default
  --memory <MiB>  the app's memory, 512 by default
  --no-wait       print the pending deploy and return at once
  --json          one JSON document on stdout, for a script
`
