package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"

	"golang.org/x/term"

	"sibilla/internal/config"
	"sibilla/internal/terminal"
)

// login asks what is missing, checks the token against the platform and writes
// the configuration. Nothing is written when the check fails.
func (c *cli) login(args []string) int {
	parsed, err := parse(args, merge(boolFlags("--json", "--token-stdin"), valueFlags("--address", "--token", "--ca")))
	if err != nil {
		return c.fail(err)
	}
	if len(parsed.positionals) > 0 {
		return c.fail(&usageError{
			message: fmt.Sprintf("login takes no argument, and %q is one", parsed.positionals[0]),
			hint:    "run sibilla login --address <url> --token-stdin, and type the token on stdin",
		})
	}
	if parsed.has("--token") && parsed.given("--token-stdin") {
		return c.fail(&usageError{
			message: "--token and --token-stdin answer the same question",
			hint:    "pass one of them: --token-stdin keeps the token off the command line",
		})
	}

	// The ridge is a picture, so it goes on a terminal only, on stderr, where
	// the prompts are.
	if c.t.Err.Terminal() && !c.json() {
		_ = terminal.Banner(c.t.Err.Writer(), c.t.Err)
		fmt.Fprintln(c.t.Err.Writer())
	}

	address, err := c.loginAddress(parsed.value("--address"))
	if err != nil {
		return c.fail(err)
	}

	token, err := c.loginToken(parsed)
	if err != nil {
		return c.fail(err)
	}

	ca, caPath, err := c.loginCA(parsed.value("--ca"))
	if err != nil {
		return c.fail(err)
	}

	client, err := config.NewClient(address, token, caPath)
	if err != nil {
		return c.fail(err)
	}
	if c.platformURL != "" {
		client.BaseURL = c.platformURL
	}
	profile, err := client.Profile()
	if err != nil {
		return c.fail(err)
	}

	dir, err := c.configDir()
	if err != nil {
		return c.fail(err)
	}
	platform := config.Platform{Address: address.String(), Email: profile.PrimaryEmail}
	if err := config.Save(dir, platform, config.ProfileFor(address), token, ca); err != nil {
		return c.fail(err)
	}

	if c.json() {
		return c.writeJSON(struct {
			Address string `json:"address"`
			Email   string `json:"email"`
		}{Address: platform.Address, Email: platform.Email})
	}
	c.t.Success("signed in as " + profile.PrimaryEmail)
	return exitOK
}

// loginAddress is the address flag or, on a terminal, the answer to the prompt.
func (c *cli) loginAddress(given string) (config.Address, error) {
	if given == "" {
		if !c.stdinTerminal() {
			return config.Address{}, &usageError{
				message: "the platform address is missing",
				hint:    "pass --address <url>, the platform's own, for example https://sibilla.example.com",
			}
		}
		answer, err := c.ask("platform address")
		if err != nil {
			return config.Address{}, err
		}
		given = answer
	}
	return config.ParseAddress(given)
}

// loginToken is the token flag, the one on stdin, or, on a terminal, the answer
// to the prompt typed without echo.
func (c *cli) loginToken(parsed parsedArgs) (string, error) {
	var token string
	switch {
	case parsed.has("--token"):
		token = strings.TrimSpace(parsed.value("--token"))
	case parsed.given("--token-stdin"):
		contents, err := c.readTokenFromStdin()
		if err != nil {
			return "", err
		}
		token = contents
	default:
		if !c.stdinTerminal() {
			return "", &usageError{
				message: "the access token is missing",
				hint:    "pass --token-stdin and type the token on stdin, or --token <token>",
			}
		}
		typed, err := c.askSecret("access token")
		if err != nil {
			return "", err
		}
		token = typed
	}
	if token == "" {
		return "", &usageError{
			message: "the access token is empty",
			hint:    "pass the token the console's access-token page shows, which starts with sbp_",
		}
	}
	return token, nil
}

// readTokenFromStdin reads the whole of a pipe, and one line from a terminal,
// which never sends an end of file.
func (c *cli) readTokenFromStdin() (string, error) {
	if c.stdinTerminal() {
		line, err := bufio.NewReader(c.stdin).ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return "", fmt.Errorf("cannot read the access token from stdin: %w", err)
		}
		return strings.TrimSpace(line), nil
	}
	contents, err := io.ReadAll(io.LimitReader(c.stdin, 1<<16))
	if err != nil {
		return "", fmt.Errorf("cannot read the access token from stdin: %w", err)
	}
	return strings.TrimSpace(string(contents)), nil
}

// loginCA reads the certificate authority --ca names, so the copy we keep is the
// one we checked, and a file without a certificate is refused.
func (c *cli) loginCA(path string) (contents []byte, kept string, err error) {
	if path == "" {
		return nil, "", nil
	}
	contents, err = os.ReadFile(path)
	if err != nil {
		return nil, "", &config.Error{
			Message: fmt.Sprintf("cannot read the certificate authority %s", path),
			Hint:    "pass --ca <file>, the PEM file of the authority that signs the platform's certificate",
		}
	}
	if !config.CertificatesIn(contents) {
		return nil, "", &config.Error{
			Message: fmt.Sprintf("%s holds no certificate", path),
			Hint:    "pass --ca <file>, the PEM file of the authority that signs the platform's certificate",
		}
	}
	return contents, path, nil
}

// ask prompts on stderr and reads one line from stdin.
func (c *cli) ask(question string) (string, error) {
	fmt.Fprintf(c.t.Err.Writer(), "%s ", c.t.Err.Bold(question))
	line, err := bufio.NewReader(c.stdin).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", fmt.Errorf("cannot read the answer: %w", err)
	}
	return strings.TrimSpace(line), nil
}

// askSecret is ask for a token: the terminal echoes nothing.
func (c *cli) askSecret(question string) (string, error) {
	fmt.Fprintf(c.t.Err.Writer(), "%s\n", c.t.Err.Bold(question))
	typed, err := term.ReadPassword(int(c.stdin.Fd()))
	fmt.Fprintln(c.t.Err.Writer())
	if err != nil {
		return "", fmt.Errorf("cannot read the answer: %w", err)
	}
	return strings.TrimSpace(string(typed)), nil
}

func (c *cli) stdinTerminal() bool {
	return c.stdin != nil && term.IsTerminal(int(c.stdin.Fd()))
}

// logout removes the configuration. Not being signed in is a success that says
// so.
func (c *cli) logout(args []string) int {
	if err := noArguments(args); err != nil {
		return c.fail(err)
	}
	dir, err := c.configDir()
	if err != nil {
		return c.fail(err)
	}
	_, signedIn := config.ReadPlatform(dir)
	if err := config.Clear(dir); err != nil {
		return c.fail(err)
	}
	if c.json() {
		return c.writeJSON(struct {
			SignedIn bool `json:"signed_in"`
		}{SignedIn: false})
	}
	if signedIn != nil {
		fmt.Fprintln(c.t.Out.Writer(), "not signed in, nothing to remove")
		return exitOK
	}
	c.t.Success("signed out")
	return exitOK
}

// whoami prints the email and the platform address, from a live profile read.
func (c *cli) whoami(args []string) int {
	if err := noArguments(args); err != nil {
		return c.fail(err)
	}
	signedIn, err := c.session()
	if err != nil {
		return c.fail(err)
	}
	profile, err := signedIn.client.Profile()
	if err != nil {
		return c.fail(err)
	}
	if c.json() {
		return c.writeJSON(struct {
			Address string `json:"address"`
			Email   string `json:"email"`
		}{Address: signedIn.platform.Address, Email: profile.PrimaryEmail})
	}
	fmt.Fprintln(c.t.Out.Writer(), terminal.Clean(profile.PrimaryEmail))
	fmt.Fprintln(c.t.Out.Writer(), signedIn.platform.Address)
	return exitOK
}

// session is a signed-in configuration and its client.
type session struct {
	dir      string
	platform config.Platform
	client   *config.Client
}

// session reads the configuration and builds the client of its platform. Not
// signed in points at login, because nothing else can run.
func (c *cli) session() (session, error) {
	dir, err := c.configDir()
	if err != nil {
		return session{}, err
	}
	platform, err := config.ReadPlatform(dir)
	if errors.Is(err, config.ErrNotSignedIn) {
		return session{}, notSignedIn()
	}
	if err != nil {
		return session{}, err
	}
	address, err := config.ParseAddress(platform.Address)
	if err != nil {
		return session{}, &config.Error{
			Message: fmt.Sprintf("the configuration names %q, which is not a platform address", platform.Address),
			Hint:    "run sibilla login again",
		}
	}
	token, err := config.ReadToken(dir)
	if errors.Is(err, config.ErrNotSignedIn) {
		return session{}, &config.Error{
			Message: "the configuration holds no access token",
			Hint:    "run sibilla login",
		}
	}
	if err != nil {
		return session{}, err
	}
	caPath, err := config.ReadCA(dir)
	if err != nil {
		return session{}, err
	}
	client, err := config.NewClient(address, token, caPath)
	if err != nil {
		return session{}, err
	}
	if c.platformURL != "" {
		client.BaseURL = c.platformURL
	}
	if c.tuneClient != nil {
		c.tuneClient(client)
	}
	return session{dir: dir, platform: platform, client: client}, nil
}

// noArguments reads the flags of a command that takes no argument.
func noArguments(args []string) error {
	parsed, err := parse(args, boolFlags("--json"))
	if err != nil {
		return err
	}
	if len(parsed.positionals) > 0 {
		return usagef("%q is not an argument of this command", parsed.positionals[0])
	}
	return nil
}

// projectRow is one row of the table and one element of the --json array.
type projectRow struct {
	Name   string `json:"name"`
	Ref    string `json:"ref"`
	Status string `json:"status"`
	URL    string `json:"url"`
}

// projects prints the table of the design system, or the array --json asks for.
func (c *cli) projects(args []string) int {
	if err := noArguments(args); err != nil {
		return c.fail(err)
	}
	signedIn, err := c.session()
	if err != nil {
		return c.fail(err)
	}
	projects, err := signedIn.client.Projects()
	if err != nil {
		return c.fail(err)
	}
	address, err := config.ParseAddress(signedIn.platform.Address)
	if err != nil {
		return c.fail(err)
	}

	rows := make([]projectRow, 0, len(projects))
	for _, project := range projects {
		rows = append(rows, projectRow{
			Name:   project.Name,
			Ref:    project.Ref,
			Status: statusWord(project.Status),
			URL:    address.Project(project.Ref),
		})
	}
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].Name < rows[j].Name })

	if c.json() {
		return c.writeJSON(rows)
	}

	table := terminal.Table{
		Header: []string{"NAME", "REF", "STATUS", "URL"},
		Paint: func(row, col int, value string) string {
			if col != 2 {
				return value
			}
			return paintStatus(c.t.Out, value)
		},
	}
	for _, row := range rows {
		table.Rows = append(table.Rows, []string{row.Name, row.Ref, row.Status, row.URL})
	}
	if err := table.WriteTo(c.t.Out); err != nil {
		return c.fail(err)
	}
	return exitOK
}

// statusWords maps the Management API's statuses to the words of the design
// system's Status table. A status we do not know is shown as it came.
func statusWord(status string) string {
	switch status {
	case "ACTIVE_HEALTHY":
		return "healthy"
	case "COMING_UP":
		return "coming up"
	case "UPGRADING":
		return "upgrading"
	case "GOING_DOWN":
		return "going down"
	case "INIT_FAILED":
		return "failed"
	case "REMOVED":
		return "removed"
	case "INACTIVE":
		return "site only"
	case "PAUSING":
		return "removing backend"
	case "RESTORING":
		return "waiting for restore"
	default:
		return status
	}
}

// paintStatus is the color of a status word: what is serving is green, what is on
// its way is cyan, what waits for someone is yellow, a failure is red and what
// is gone is dim. Nothing on its way is painted as a warning.
func paintStatus(s terminal.Stream, word string) string {
	switch word {
	case "healthy", "site only":
		return s.Green(word)
	case "coming up", "upgrading", "going down", "removing backend":
		return s.Cyan(word)
	case "waiting for restore":
		return s.Yellow(word)
	case "failed":
		return s.Red(word)
	case "removed":
		return s.Dim(word)
	default:
		return word
	}
}

// writeJSON writes one document on stdout.
func (c *cli) writeJSON(document any) int {
	terminal.WriteJSON(c.t.Out.Writer(), document)
	return exitOK
}

func merge(sets ...flags) flags {
	merged := flags{}
	for _, set := range sets {
		for name, takesValue := range set {
			merged[name] = takesValue
		}
	}
	return merged
}
