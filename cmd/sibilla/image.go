package main

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"sibilla/internal/config"
	"sibilla/internal/terminal"
)

// The platform fails a deploy whose app is not ready within 5 minutes, so the
// wait gives up a little after that, when something else has gone wrong.
const (
	deployPollEvery = 2 * time.Second
	deployWaitLimit = 6 * time.Minute
)

// deployImage sends the deploy of an image and, unless --no-wait, follows it
// until the app is ready and live or the deploy failed.
func (c *cli) deployImage(parsed parsedArgs) int {
	if len(parsed.positionals) > 0 {
		return c.fail(&usageError{
			message: fmt.Sprintf("deploy takes a folder or --image, and %q is a folder", parsed.positionals[0]),
			hint:    "run sibilla deploy --image <reference>, or sibilla deploy <dir> for a folder",
		})
	}
	request, err := imageDeployOf(parsed)
	if err != nil {
		return c.fail(err)
	}

	signedIn, err := c.session()
	if err != nil {
		return c.fail(err)
	}
	project, err := c.siteProject(signedIn, parsed.value("--project"), "deploy")
	if err != nil {
		return c.fail(err)
	}

	var step *terminal.Step
	if !c.json() {
		step = c.t.Start(fmt.Sprintf("deploying %s to %s", request.Image, project.Name))
	}
	deploy, err := signedIn.client.DeploySiteImage(project.Ref, request)
	if err != nil {
		if step != nil {
			step.Failed(fmt.Sprintf("deploying %s to %s", request.Image, project.Name))
		}
		return c.fail(notReady(err, project))
	}
	if step != nil {
		step.Done(pendingLine(project, deploy))
	}
	return c.follow(signedIn, project, deploy, parsed.given("--no-wait"))
}

// imageDeployOf reads --image, --port and --memory. The platform has the last
// word on the memory, whose maximum is the install's own.
func imageDeployOf(parsed parsedArgs) (config.ImageDeploy, error) {
	request := config.ImageDeploy{Image: strings.TrimSpace(parsed.value("--image"))}
	if request.Image == "" {
		return request, &usageError{
			message: "--image needs a reference",
			hint:    "run sibilla deploy --image ghcr.io/me/app:1.4, or name the image by digest",
		}
	}
	if parsed.has("--port") {
		port, err := strconv.Atoi(parsed.value("--port"))
		if err != nil || port < 1 || port > 65535 {
			return request, &usageError{
				message: fmt.Sprintf("%q is not a port", parsed.value("--port")),
				hint:    "pass --port <n>, the port the app listens on, from 1 to 65535",
			}
		}
		request.Port = port
	}
	if parsed.has("--memory") {
		memory, err := strconv.Atoi(parsed.value("--memory"))
		if err != nil || memory < 1 {
			return request, &usageError{
				message: fmt.Sprintf("%q is not an amount of memory", parsed.value("--memory")),
				hint:    "pass --memory <MiB>, a whole number of MiB such as 512",
			}
		}
		request.MemoryMiB = memory
	}
	return request, nil
}

// follow waits for a pending deploy of an image to be ready or failed, and
// prints how it ended. With --no-wait it prints the pending deploy instead.
func (c *cli) follow(signedIn session, project config.Project, deploy config.SiteDeploy, noWait bool) int {
	if noWait {
		if c.json() {
			return c.writeJSON(documentOfDeploy(project, deploy))
		}
		c.t.Success(pendingLine(project, deploy))
		fmt.Fprintf(c.t.Out.Writer(), "Run sibilla deploys %d to see how it ends.\n", deploy.Number)
		return exitOK
	}

	var step *terminal.Step
	if !c.json() {
		step = c.t.Start(fmt.Sprintf("waiting for deploy %d to be ready", deploy.Number))
	}
	settled, err := c.waitForDeploy(signedIn, project, deploy.Number)
	if err != nil {
		if step != nil {
			step.Failed(fmt.Sprintf("waiting for deploy %d to be ready", deploy.Number))
		}
		return c.fail(err)
	}
	settled.URL = deploy.URL

	if settled.State == config.DeployFailed {
		if step != nil {
			step.Failed(fmt.Sprintf("deploy %d of %s failed", settled.Number, project.Name))
		}
		return c.failedDeploy(project, settled)
	}
	live := fmt.Sprintf("%s (deploy %d) is live at %s", project.Name, settled.Number, settled.URL)
	if step != nil {
		step.Done(live)
	}
	if c.json() {
		return c.writeJSON(documentOfDeploy(project, settled))
	}
	return exitOK
}

// waitForDeploy asks for the deploy until it is ready or failed. Stopping the
// wait stops nothing on the platform: the deploy goes on.
func (c *cli) waitForDeploy(signedIn session, project config.Project, number int) (config.SiteDeploy, error) {
	deadline := time.Now().Add(c.waitLimit)
	for {
		time.Sleep(c.pollEvery)
		deploy, err := signedIn.client.SiteDeploy(project.Ref, number)
		if err != nil {
			return config.SiteDeploy{}, withHint(notReady(err, project),
				fmt.Sprintf("the deploy goes on: run sibilla deploys %d to see how it ends", number))
		}
		if deploy.Settled() {
			return deploy, nil
		}
		if time.Now().After(deadline) {
			return config.SiteDeploy{}, &config.Error{
				Message: fmt.Sprintf("deploy %d is still pending after %s", number, c.waitLimit),
				Hint:    fmt.Sprintf("the deploy goes on: run sibilla deploys %d to see how it ends", number),
			}
		}
	}
}

// failedDeploy prints why a deploy failed: the reason's first line as the
// error, and the app's last lines, when the reason carries them, under it.
func (c *cli) failedDeploy(project config.Project, deploy config.SiteDeploy) int {
	reason := strings.Split(cleanLines(deploy.Reason), "\n")
	hint := "the deploy that was live still serves; fix the image and deploy again"
	if len(reason) > 1 {
		hint = "the deploy that was live still serves; sibilla app logs --previous shows more of what the app wrote"
	}
	if deploy.Live {
		hint = ""
	}
	message := fmt.Sprintf("deploy %d of %s failed: %s", deploy.Number, project.Name, reason[0])
	if c.json() {
		c.t.Error(message, hint)
		return exitFailure
	}
	// The app's lines go between the error and the hint, which stays last.
	c.t.Error(message, "")
	for _, line := range append(reason[1:], hint) {
		if line != "" {
			fmt.Fprintf(c.t.Err.Writer(), "       %s\n", c.t.Err.Dim(line))
		}
	}
	return exitFailure
}

// withHint replaces the hint of a platform error with what to do next.
func withHint(err error, hint string) error {
	var refusal *config.Error
	if errors.As(err, &refusal) {
		return &config.Error{Message: refusal.Message, Hint: hint, Status: refusal.Status}
	}
	return err
}

// pendingLine says a deploy of an image is stored and on its way.
func pendingLine(project config.Project, deploy config.SiteDeploy) string {
	return fmt.Sprintf("deploy %d of %s is pending: %s", deploy.Number, project.Name, imageLabel(deploy))
}

// imageLabel is the image as it was named, with the first 12 digits of the
// digest it was pinned to.
func imageLabel(deploy config.SiteDeploy) string {
	if deploy.Image == nil {
		return "an image"
	}
	label := terminal.Clean(*deploy.Image)
	if deploy.Digest != nil && *deploy.Digest != "" && !strings.HasSuffix(label, *deploy.Digest) {
		label += " (" + shortDigest(terminal.Clean(*deploy.Digest)) + ")"
	}
	return label
}

// shortDigest keeps the algorithm and 12 hex digits, which is how a person
// tells two images apart.
func shortDigest(digest string) string {
	algorithm, hex, found := strings.Cut(digest, ":")
	if !found || len(hex) <= 12 {
		return digest
	}
	return algorithm + ":" + hex[:12]
}

// cleanLines is terminal.Clean that keeps lines and tabs, and drops an escape
// sequence whole so a colored log leaves no codes behind.
func cleanLines(text string) string {
	var out strings.Builder
	runes := []rune(strings.ReplaceAll(text, "\r\n", "\n"))
	for i := 0; i < len(runes); i++ {
		r := runes[i]
		switch {
		case r == 0x1b && i+1 < len(runes) && runes[i+1] == '[':
			// A control sequence ends with a byte from @ to ~.
			i += 2
			for i < len(runes) && (runes[i] < 0x40 || runes[i] > 0x7e) {
				i++
			}
		case r == '\n' || r == '\t':
			out.WriteRune(r)
		case r < 0x20, r == 0x7f, r >= 0x80 && r <= 0x9f:
		default:
			out.WriteRune(r)
		}
	}
	return out.String()
}

// deploysFlags are the flags deploys takes.
var deploysFlags = merge(boolFlags("--json"), valueFlags("--project"))

// deploys lists a project's deploys, or shows one of them with its state and
// the reason of a failure.
func (c *cli) deploys(args []string) int {
	parsed, err := parse(args, deploysFlags)
	if err != nil {
		return c.fail(err)
	}
	if len(parsed.positionals) > 1 {
		return c.fail(&usageError{
			message: fmt.Sprintf("deploys takes one number, and %q is a second one", parsed.positionals[1]),
			hint:    "run sibilla deploys, or sibilla deploys <number> for one of them",
		})
	}
	number := 0
	if len(parsed.positionals) == 1 {
		if number, err = deployNumber(parsed.positionals[0]); err != nil {
			return c.fail(&usageError{
				message: fmt.Sprintf("%q is not a deploy number", parsed.positionals[0]),
				hint:    "run sibilla deploys <number>, a whole number from 1, or sibilla deploys for all of them",
			})
		}
	}

	signedIn, err := c.session()
	if err != nil {
		return c.fail(err)
	}
	project, err := c.siteProject(signedIn, parsed.value("--project"), "deploys")
	if err != nil {
		return c.fail(err)
	}
	if number > 0 {
		return c.showDeploy(signedIn, project, number)
	}
	return c.listDeploys(signedIn, project)
}

func (c *cli) listDeploys(signedIn session, project config.Project) int {
	site, err := signedIn.client.Site(project.Ref)
	if err != nil {
		return c.fail(notReady(err, project))
	}
	documents := make([]deployDocument, 0, len(site.Deploys))
	for _, deploy := range site.Deploys {
		documents = append(documents, documentOfDeploy(project, deploy))
	}
	if c.json() {
		return c.writeJSON(struct {
			Project projectDocument  `json:"project"`
			URL     string           `json:"url"`
			Live    *int             `json:"live"`
			Pending *int             `json:"pending"`
			Deploys []deployDocument `json:"deploys"`
		}{
			Project: projectDocument{Name: project.Name, Ref: project.Ref},
			URL:     terminal.Clean(site.URL), Live: site.Live, Pending: site.Pending, Deploys: documents,
		})
	}

	out := c.t.Out.Writer()
	if len(site.Deploys) == 0 {
		fmt.Fprintf(out, "%s has no deploy yet: deploy a folder with sibilla deploy <dir>, or an image with sibilla deploy --image <reference>\n", project.Name)
		return exitOK
	}
	table := terminal.Table{
		Header: []string{"DEPLOY", "KIND", "CONTENT", "STATE", "CREATED"},
		Paint: func(row, col int, value string) string {
			if col != 3 || row < 0 {
				return value
			}
			return paintDeployState(c.t.Out, value)
		},
	}
	for i, deploy := range site.Deploys {
		d := documents[i]
		table.Rows = append(table.Rows, []string{strconv.Itoa(d.Number), d.Kind, deployContent(deploy), deployStateWord(d), d.CreatedAt})
	}
	if err := table.WriteTo(c.t.Out); err != nil {
		return c.fail(err)
	}
	for _, d := range documents {
		if d.State == config.DeployFailed && d.Reason != "" {
			first, _, _ := strings.Cut(d.Reason, "\n")
			fmt.Fprintf(out, "deploy %d: %s\n", d.Number, first)
		}
	}
	return exitOK
}

func (c *cli) showDeploy(signedIn session, project config.Project, number int) int {
	deploy, err := signedIn.client.SiteDeploy(project.Ref, number)
	if err != nil {
		return c.fail(withRollbackHint(notReady(err, project), signedIn, project))
	}
	d := documentOfDeploy(project, deploy)
	if c.json() {
		return c.writeJSON(d)
	}

	out := c.t.Out.Writer()
	fmt.Fprintf(out, "%s %s\n", c.t.Out.Bold(fmt.Sprintf("deploy %d of %s", d.Number, project.Name)), paintDeployState(c.t.Out, deployStateWord(d)))
	field := func(name, value string) { fmt.Fprintf(out, "%-9s %s\n", name, value) }
	field("kind", d.Kind)
	if deploy.IsImage() {
		if d.Image != nil {
			field("image", *d.Image)
		}
		if d.Digest != nil {
			field("digest", *d.Digest)
		}
		if d.Port != nil {
			field("port", strconv.Itoa(*d.Port))
		}
		if d.MemoryMiB != nil {
			field("memory", fmt.Sprintf("%d MiB", *d.MemoryMiB))
		}
	} else {
		field("content", deployContent(deploy))
	}
	created := d.CreatedAt
	if d.CreatedBy != nil {
		created += " by " + *d.CreatedBy
	}
	field("created", created)
	if d.Reason != "" {
		lines := strings.Split(d.Reason, "\n")
		field("reason", lines[0])
		for _, line := range lines[1:] {
			fmt.Fprintf(out, "%-9s %s\n", "", c.t.Out.Dim(line))
		}
	}
	return exitOK
}

// deployContent is what a deploy serves: an image and its short digest, or how
// many files.
func deployContent(deploy config.SiteDeploy) string {
	if deploy.IsImage() {
		return imageLabel(deploy)
	}
	return fmt.Sprintf("%d files, %s", deploy.Files, mib(deploy.Bytes))
}

// deployStateWord is the state the history shows: the live deploy is live,
// the others are ready, pending or failed.
func deployStateWord(d deployDocument) string {
	if d.Live {
		return "live"
	}
	return d.State
}

// paintDeployState colors a deploy's state the way the design system colors
// a status: what serves is green, what is on its way cyan, a failure red.
func paintDeployState(s terminal.Stream, word string) string {
	switch word {
	case "live":
		return s.Green(word)
	case config.DeployPending:
		return s.Cyan(word)
	case config.DeployFailed:
		return s.Red(word)
	default:
		return word
	}
}
