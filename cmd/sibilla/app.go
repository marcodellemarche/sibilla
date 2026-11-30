package main

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"sibilla/internal/config"
	"sibilla/internal/terminal"
)

// maxSecret is the most read from stdin for one value: an app's names and
// values together hold at most 64 KiB.
const maxSecret = 64 << 10

var (
	appEnvFlags      = merge(boolFlags("--json"), valueFlags("--project"))
	appRegistryFlags = merge(boolFlags("--json"), valueFlags("--project"))
	appLogsFlags     = merge(boolFlags("--previous"), valueFlags("--project", "--tail"))
)

// app routes the app commands: env, registry and logs.
func (c *cli) app(args []string) int {
	group, rest := first(args)
	switch group {
	case "env":
		return c.appEnv(rest)
	case "registry":
		return c.appRegistry(rest)
	case "logs":
		return c.appLogs(rest)
	}
	return c.fail(&usageError{
		message: "app takes env, registry or logs",
		hint:    "run sibilla app env list, sibilla app registry show or sibilla app logs",
	})
}

// appProject is the session and the project an app command acts on.
func (c *cli) appProject(parsed parsedArgs, command string) (session, config.Project, error) {
	signedIn, err := c.session()
	if err != nil {
		return session{}, config.Project{}, err
	}
	project, err := c.siteProject(signedIn, parsed.value("--project"), command)
	return signedIn, project, err
}

func (c *cli) appEnv(args []string) int {
	parsed, err := parse(args, appEnvFlags)
	if err != nil {
		return c.fail(err)
	}
	action, names := first(parsed.positionals)
	var set map[string]string
	var unset []string
	switch action {
	case "list":
		if len(names) > 0 {
			return c.fail(usagef("app env list takes no argument, and %q is one", names[0]))
		}
	case "set":
		if set, err = c.variablesToSet(names); err != nil {
			return c.fail(err)
		}
	case "unset":
		if len(names) == 0 {
			return c.fail(&usageError{message: "app env unset needs a name", hint: "run sibilla app env unset NAME ..."})
		}
		for _, name := range names {
			if strings.Contains(name, "=") {
				return c.fail(&usageError{message: fmt.Sprintf("%q is not a name", name), hint: "run sibilla app env unset NAME ..."})
			}
		}
		unset = names
	default:
		return c.fail(&usageError{
			message: "app env takes list, set or unset",
			hint:    "run sibilla app env list, sibilla app env set NAME=value or sibilla app env unset NAME",
		})
	}

	signedIn, project, err := c.appProject(parsed, "app env")
	if err != nil {
		return c.fail(err)
	}
	var variables []config.AppVariable
	if action == "list" {
		variables, err = signedIn.client.AppVariables(project.Ref)
	} else {
		variables, err = signedIn.client.ChangeAppVariables(project.Ref, set, unset)
	}
	if err != nil {
		return c.fail(notReady(err, project))
	}

	documents := make([]config.AppVariable, 0, len(variables))
	for _, variable := range variables {
		documents = append(documents, config.AppVariable{Name: terminal.Clean(variable.Name), UpdatedAt: terminal.Clean(variable.UpdatedAt)})
	}
	if c.json() {
		return c.writeJSON(struct {
			Project   projectDocument      `json:"project"`
			Variables []config.AppVariable `json:"variables"`
		}{Project: projectDocument{Name: project.Name, Ref: project.Ref}, Variables: documents})
	}

	switch action {
	case "set":
		c.t.Success(fmt.Sprintf("%s set for the app of %s: a running app restarts with the new values", strings.Join(sortedKeys(set), ", "), project.Name))
		return exitOK
	case "unset":
		c.t.Success(fmt.Sprintf("%s unset for the app of %s: a running app restarts without them", strings.Join(unset, ", "), project.Name))
		return exitOK
	}
	if len(documents) == 0 {
		fmt.Fprintf(c.t.Out.Writer(), "the app of %s has no variables: set one with sibilla app env set NAME=value\n", project.Name)
		return exitOK
	}
	table := terminal.Table{Header: []string{"NAME", "UPDATED"}}
	for _, variable := range documents {
		table.Rows = append(table.Rows, []string{variable.Name, variable.UpdatedAt})
	}
	if err := table.WriteTo(c.t.Out); err != nil {
		return c.fail(err)
	}
	return exitOK
}

// variablesToSet reads NAME=value pairs. One NAME alone takes its value from
// stdin, so a secret stays out of the shell's history.
func (c *cli) variablesToSet(args []string) (map[string]string, error) {
	const hint = "run sibilla app env set NAME=value ..., or sibilla app env set NAME and type the value on stdin"
	if len(args) == 0 {
		return nil, &usageError{message: "app env set needs a variable", hint: hint}
	}
	set := map[string]string{}
	fromStdin := ""
	for _, arg := range args {
		name, value, hasValue := strings.Cut(arg, "=")
		if name == "" {
			return nil, &usageError{message: fmt.Sprintf("%q has no name before the =", arg), hint: hint}
		}
		if _, twice := set[name]; twice || name == fromStdin {
			return nil, &usageError{message: fmt.Sprintf("%s is named twice", name), hint: hint}
		}
		if !hasValue {
			if fromStdin != "" {
				return nil, &usageError{
					message: fmt.Sprintf("%s and %s both ask for a value on stdin, which holds one", fromStdin, name),
					hint:    "pass the others as NAME=value, or run the command once for each",
				}
			}
			fromStdin = name
			continue
		}
		set[name] = value
	}
	if fromStdin != "" {
		value, err := c.readSecret("value of " + fromStdin)
		if err != nil {
			return nil, err
		}
		set[fromStdin] = value
	}
	return set, nil
}

// readSecret reads one value from stdin: typed without echo on a terminal, the
// whole of a pipe otherwise, less the newline that ends it.
func (c *cli) readSecret(what string) (string, error) {
	if c.stdinTerminal() {
		return c.askSecret(what)
	}
	if c.stdin == nil {
		return "", &usageError{message: fmt.Sprintf("the %s is missing", what), hint: "type it on stdin"}
	}
	contents, err := io.ReadAll(io.LimitReader(c.stdin, maxSecret+1))
	if err != nil {
		return "", fmt.Errorf("cannot read the %s from stdin: %w", what, err)
	}
	if len(contents) > maxSecret {
		return "", &config.Error{Message: fmt.Sprintf("the %s on stdin is over 64 KiB", what)}
	}
	value := strings.TrimSuffix(strings.TrimSuffix(string(contents), "\n"), "\r")
	return value, nil
}

func (c *cli) appRegistry(args []string) int {
	parsed, err := parse(args, appRegistryFlags)
	if err != nil {
		return c.fail(err)
	}
	action, rest := first(parsed.positionals)
	switch {
	case action == "set" && len(rest) == 2:
	case (action == "show" || action == "clear") && len(rest) == 0:
	default:
		return c.fail(&usageError{
			message: "app registry takes set <registry> <username>, show or clear",
			hint:    "run sibilla app registry set ghcr.io <username> and type the token on stdin",
		})
	}

	var password string
	if action == "set" {
		typed, err := c.readSecret("token for " + rest[0])
		if err != nil {
			return c.fail(err)
		}
		if password = strings.TrimSpace(typed); password == "" {
			return c.fail(&usageError{
				message: "the token is empty",
				hint:    "type the registry's token on stdin, for example a GitHub token that can read packages",
			})
		}
	}

	signedIn, project, err := c.appProject(parsed, "app registry")
	if err != nil {
		return c.fail(err)
	}

	switch action {
	case "set":
		registry, err := signedIn.client.SetAppRegistry(project.Ref, rest[0], rest[1], password)
		if err != nil {
			return c.fail(notReady(err, project))
		}
		return c.printRegistry(project, &registry)
	case "clear":
		if err := signedIn.client.ClearAppRegistry(project.Ref); err != nil {
			return c.fail(notReady(err, project))
		}
		if c.json() {
			return c.writeJSON(registryDocument{Project: projectDocument{Name: project.Name, Ref: project.Ref}})
		}
		c.t.Success(fmt.Sprintf("%s has no pull credentials any more: its images are pulled anonymously", project.Name))
		return exitOK
	}
	registry, err := signedIn.client.AppRegistry(project.Ref)
	if isNoCredentials(err) {
		return c.printRegistry(project, nil)
	}
	if err != nil {
		return c.fail(notReady(err, project))
	}
	return c.printRegistry(project, &registry)
}

// isNoCredentials is the 404 of a project with no pull credentials, which is
// not the 404 of a platform older than apps.
func isNoCredentials(err error) bool {
	var refusal *config.Error
	return errors.As(err, &refusal) && refusal.Status == http.StatusNotFound && strings.Contains(refusal.Message, "no pull credentials")
}

// registryDocument is what the registry commands print with --json: nulls for
// a project with no credentials.
type registryDocument struct {
	Project   projectDocument `json:"project"`
	Registry  *string         `json:"registry"`
	Username  *string         `json:"username"`
	UpdatedAt *string         `json:"updated_at"`
}

func (c *cli) printRegistry(project config.Project, registry *config.AppRegistry) int {
	document := registryDocument{Project: projectDocument{Name: project.Name, Ref: project.Ref}}
	if registry != nil {
		host, user, at := terminal.Clean(registry.Registry), terminal.Clean(registry.Username), terminal.Clean(registry.UpdatedAt)
		document.Registry, document.Username, document.UpdatedAt = &host, &user, &at
	}
	if c.json() {
		return c.writeJSON(document)
	}
	if registry == nil {
		fmt.Fprintf(c.t.Out.Writer(), "%s has no pull credentials: its images are pulled anonymously\n", project.Name)
		return exitOK
	}
	c.t.Success(fmt.Sprintf("%s pulls its images from %s as %s (set %s)", project.Name, *document.Registry, *document.Username, *document.UpdatedAt))
	return exitOK
}

func (c *cli) appLogs(args []string) int {
	parsed, err := parse(args, appLogsFlags)
	if err != nil {
		return c.fail(err)
	}
	if len(parsed.positionals) > 0 {
		return c.fail(&usageError{
			message: fmt.Sprintf("app logs takes no argument, and %q is one", parsed.positionals[0]),
			hint:    "run sibilla app logs [--tail <n>] [--previous]",
		})
	}
	tail := 200
	if parsed.has("--tail") {
		tail, err = strconv.Atoi(parsed.value("--tail"))
		if err != nil || tail < 1 || tail > 1000 {
			return c.fail(&usageError{
				message: fmt.Sprintf("%q is not a number of lines", parsed.value("--tail")),
				hint:    "pass --tail <n>, from 1 to 1000",
			})
		}
	}

	signedIn, project, err := c.appProject(parsed, "app logs")
	if err != nil {
		return c.fail(err)
	}
	logs, err := signedIn.client.AppLogs(project.Ref, tail, parsed.given("--previous"))
	if err != nil {
		var refusal *config.Error
		if errors.As(err, &refusal) && refusal.Status == http.StatusNotFound && strings.Contains(refusal.Message, "no app running") {
			err = withHint(err, "deploy one with sibilla deploy --image <reference>")
		}
		return c.fail(notReady(err, project))
	}
	fmt.Fprint(c.t.Out.Writer(), cleanLines(logs))
	return exitOK
}

func sortedKeys(set map[string]string) []string {
	keys := make([]string, 0, len(set))
	for key := range set {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// appHelp is the help of the app commands.
const appHelp = `Usage:
  sibilla app env list [--project <name-or-ref>] [--json]
  sibilla app env set NAME=value ... [--project <name-or-ref>] [--json]
  sibilla app env set NAME [--project <name-or-ref>] [--json]
  sibilla app env unset NAME ... [--project <name-or-ref>] [--json]
  sibilla app registry set <registry> <username> [--project <name-or-ref>] [--json]
  sibilla app registry show [--project <name-or-ref>] [--json]
  sibilla app registry clear [--project <name-or-ref>] [--json]
  sibilla app logs [--tail <n>] [--previous] [--project <name-or-ref>]

app sets up the app a project runs from an image (sibilla deploy --image).

env lists the app's variables by name, never by value; set and unset change
them, and a running app restarts with the change. NAME alone reads its value
from stdin, so a secret stays out of the shell's history.

registry keeps the credentials a private image is pulled with, for one
registry such as ghcr.io. set reads the token from stdin.

logs prints the last lines the app wrote, 200 unless --tail says otherwise,
and with --previous those of its run before the last restart.

Flags:
  --project <p>   the project, by ref or by name
  --tail <n>      how many lines, from 1 to 1000
  --previous      the run before the last restart
  --json          one JSON document on stdout, for a script
`
