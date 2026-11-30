package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"sibilla/deploy"
	"sibilla/internal/config"
	"sibilla/internal/terminal"
)

// Exit codes: 0 success, 1 a failure, 2 wrong usage. A command passed through to
// the official CLI exits with that CLI's own code.
const (
	exitOK      = 0
	exitFailure = 1
	exitUsage   = 2
)

// version is the CLI's own version, set at link time; dev otherwise.
var version = "dev"

// usageError is wrong usage: an unknown flag, an argument a command does not
// take, a missing one. It exits 2.
type usageError struct {
	message string
	hint    string
}

func (e *usageError) Error() string { return e.message }

func usagef(format string, args ...any) error {
	return &usageError{message: fmt.Sprintf(format, args...)}
}

// cli is one run: the streams, the environment and the configuration directory.
type cli struct {
	t       terminal.Terminal
	env     terminal.Env
	environ []string
	stdin   *os.File
	dir     string
	// exec replaces this process, which is what a passed-through command does.
	exec   func(path string, argv, env []string) error
	pinned *deploy.Versions
	// platformURL is where the API answers when it is not api.<host>, which is
	// only ever a test's own server.
	platformURL string
	// tuneClient adjusts the platform client, which is how a test shrinks its
	// timeouts.
	tuneClient func(*config.Client)
	// pollEvery and waitLimit pace the wait for a deploy of an image, which a
	// test shrinks.
	pollEvery time.Duration
	waitLimit time.Duration
}

// main runs the CLI and exits with its code.
func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr, os.Stdin, terminal.FromEnv(), os.Environ()))
}

// newCLI is one run, before it knows what it was asked.
func newCLI(args []string, stdout, stderr io.Writer, stdin *os.File, env terminal.Env, environ []string) *cli {
	return &cli{
		t:       terminal.New(stdout, stderr, env, hasFlag(args, "--json")),
		env:     env,
		environ: environ,
		stdin:   stdin,
		exec:    replaceProcess,

		pollEvery: deployPollEvery,
		waitLimit: deployWaitLimit,
	}
}

// run routes the arguments: our own commands, and everything else to the
// official CLI in place of this process.
func run(args []string, stdout, stderr io.Writer, stdin *os.File, env terminal.Env, environ []string) int {
	return newCLI(args, stdout, stderr, stdin, env, environ).route(args)
}

// route is run without building the CLI again, which is what a test needs.
func (c *cli) route(args []string) int {
	command, rest := first(args)
	switch command {
	case "", "help", "--help", "-h":
		return c.help(args)
	case "login", "logout", "whoami", "version", "--version":
		// The help of a command of ours is ours: the official CLI has no login
		// and no logout to explain.
		if asksForHelp(rest) {
			return c.help(nil)
		}
		switch command {
		case "login":
			return c.login(rest)
		case "logout":
			return c.logout(rest)
		case "whoami":
			return c.whoami(rest)
		default:
			return c.version(rest)
		}
	case "deploy", "rollback", "deploys":
		// Ours outright: the pinned official CLI has none of them.
		if asksForHelp(rest) {
			fmt.Fprint(c.t.Out.Writer(), deployHelp)
			return exitOK
		}
		switch command {
		case "deploy":
			return c.deploySite(rest)
		case "rollback":
			return c.rollbackSite(rest)
		default:
			return c.deploys(rest)
		}
	case "app":
		// Ours outright: the pinned official CLI has no apps.
		if asksForHelp(rest) {
			fmt.Fprint(c.t.Out.Writer(), appHelp)
			return exitOK
		}
		return c.app(rest)
	case "domains":
		// Ours outright: the official domains commands manage the hosted
		// platform's custom hostname for the API, which this platform has not.
		if asksForHelp(rest) {
			fmt.Fprint(c.t.Out.Writer(), domainsHelp)
			return exitOK
		}
		return c.domains(rest)
	case "create", "backend":
		// Ours outright: the pinned official CLI has neither. Its projects
		// create stays passed through.
		if asksForHelp(rest) {
			if command == "create" {
				fmt.Fprint(c.t.Out.Writer(), createHelp)
			} else {
				fmt.Fprint(c.t.Out.Writer(), backendHelp)
			}
			return exitOK
		}
		if command == "create" {
			return c.create(rest)
		}
		return c.backend(rest)
	case "projects":
		// Ours only when it is exactly ours: projects list, projects --help and
		// projects -o=json are the official CLI's.
		if len(rest) == 0 || len(rest) == 1 && rest[0] == "--json" {
			return c.projects(rest)
		}
		return c.passThrough(args)
	case "link":
		if len(rest) > 0 && !strings.HasPrefix(rest[0], "-") {
			return c.link(rest)
		}
		return c.passThrough(args)
	default:
		return c.passThrough(args)
	}
}

func first(args []string) (string, []string) {
	if len(args) == 0 {
		return "", nil
	}
	return args[0], args[1:]
}

// hasFlag says whether an argument before any -- is exactly this flag.
func hasFlag(args []string, name string) bool {
	for _, arg := range args {
		if arg == "--" {
			return false
		}
		if arg == name {
			return true
		}
	}
	return false
}

// fail prints an error the way the design system asks and returns its code.
func (c *cli) fail(err error) int {
	var usage *usageError
	if errors.As(err, &usage) {
		c.t.Error(usage.message, usage.hint)
		return exitUsage
	}
	var platform *config.Error
	if errors.As(err, &platform) {
		c.t.Error(platform.Message, platform.Hint)
		return exitFailure
	}
	var refused *config.AddressError
	if errors.As(err, &refused) {
		c.t.Error(refused.Message, refused.Hint)
		return exitFailure
	}
	c.t.Error(err.Error(), "")
	return exitFailure
}

// configDir is the configuration directory, resolved once.
func (c *cli) configDir() (string, error) {
	if c.dir != "" {
		return c.dir, nil
	}
	dir, err := config.Dir()
	if err != nil {
		return "", err
	}
	c.dir = dir
	return dir, nil
}

// json says whether this run prints one JSON document on stdout.
func (c *cli) json() bool { return c.t.JSON }
