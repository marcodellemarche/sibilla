package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"sibilla/deploy"
	"sibilla/internal/config"
	"sibilla/internal/supabasecli"
)

// replaceProcess runs the official CLI in place of this one, so its streams, its
// signals and its exit code are its own.
func replaceProcess(path string, argv, env []string) error {
	return syscall.Exec(path, argv, env)
}

// passThrough runs the official CLI with every argument as given, after our own
// --profile, so the platform's token can only ever go to the platform.
func (c *cli) passThrough(args []string) int {
	if err := checkNoProfile(args); err != nil {
		return c.fail(err)
	}

	dir, err := c.configDir()
	if err != nil {
		return c.fail(err)
	}
	signedIn, err := signedIn(dir)
	if err != nil {
		return c.fail(err)
	}
	if !signedIn && !asksForHelp(args) {
		return c.fail(notSignedIn())
	}

	binary, err := c.supabaseCLI()
	if err != nil {
		return c.fail(err)
	}

	env, err := c.childEnv(dir, signedIn)
	if err != nil {
		return c.fail(err)
	}

	argv := []string{binary}
	if signedIn {
		argv = append(argv, "--profile", config.PathsFor(dir).Profile)
	}
	argv = append(argv, args...)

	if err := c.exec(binary, argv, env); err != nil {
		return c.fail(fmt.Errorf("cannot run the official Supabase CLI at %s: %w", binary, err))
	}
	return exitOK
}

// checkNoProfile refuses --profile anywhere before a --: the last one wins, so it
// would send the platform's token to another address.
func checkNoProfile(args []string) error {
	for _, arg := range args {
		if arg == "--" {
			return nil
		}
		if arg == "--profile" || strings.HasPrefix(arg, "--profile=") {
			return &usageError{
				message: "--profile is not a flag of sibilla: it would send this platform's token somewhere else",
				hint:    "run supabase itself with --profile, or run sibilla login to point sibilla at one platform",
			}
		}
	}
	return nil
}

// asksForHelp says whether the arguments ask for help before a --, which is the
// one case that runs signed out: help needs no token.
func asksForHelp(args []string) bool {
	for _, arg := range args {
		if arg == "--" {
			return false
		}
		if arg == "--help" || arg == "-h" {
			return true
		}
	}
	return false
}

// ours are the variables this CLI decides, so the caller's copy of each one goes
// before ours is added: syscall.Exec does not dedupe, and the first copy is the
// one a program reads.
var ours = []string{
	"SUPABASE_ACCESS_TOKEN",
	"SUPABASE_PROFILE",
	"NODE_EXTRA_CA_CERTS",
	"SUPABASE_TELEMETRY_DISABLED",
	"DO_NOT_TRACK",
	"SUPABASE_NO_UPDATE_NOTIFIER",
}

// childEnv is our environment without the caller's copy of anything we decide,
// with ours in their place, and with the telemetry and the upgrade notice off.
func (c *cli) childEnv(dir string, signedIn bool) ([]string, error) {
	env := make([]string, 0, len(c.environ)+4)
	callerCA := ""
	for _, entry := range c.environ {
		name, value, _ := strings.Cut(entry, "=")
		if isOurs(name) {
			if name == "NODE_EXTRA_CA_CERTS" {
				callerCA = value
			}
			continue
		}
		env = append(env, entry)
	}
	env = append(env,
		"SUPABASE_TELEMETRY_DISABLED=1",
		"DO_NOT_TRACK=1",
		"SUPABASE_NO_UPDATE_NOTIFIER=1",
	)

	caPath, err := config.ReadCA(dir)
	if err != nil {
		return nil, err
	}
	if signedIn {
		token, err := config.ReadToken(dir)
		if err != nil {
			return nil, err
		}
		env = append(env, "SUPABASE_ACCESS_TOKEN="+token)
	}

	switch {
	case caPath == "":
		// We have no authority of our own, so the caller's own file is the only
		// one to trust: nothing of ours is there to join it with.
		if callerCA != "" {
			env = append(env, "NODE_EXTRA_CA_CERTS="+callerCA)
		}
	case callerCA == "" || callerCA == caPath:
		env = append(env, "NODE_EXTRA_CA_CERTS="+caPath)
	default:
		joined, err := config.SaveCombined(dir, caPath, callerCA)
		if err != nil {
			return nil, err
		}
		env = append(env, "NODE_EXTRA_CA_CERTS="+joined)
	}
	return env, nil
}

func isOurs(name string) bool {
	for _, one := range ours {
		if one == name {
			return true
		}
	}
	return false
}

// signedIn says whether the configuration holds a platform, a profile and a
// token: anything less is not signed in, because the official CLI would fall back
// to supabase.com with a token of a platform it does not know.
func signedIn(dir string) (bool, error) {
	if _, err := config.ReadPlatform(dir); err != nil {
		if errors.Is(err, config.ErrNotSignedIn) {
			return false, nil
		}
		return false, err
	}
	if _, err := os.Stat(config.PathsFor(dir).Profile); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, fmt.Errorf("cannot read %s: %w", config.PathsFor(dir).Profile, err)
	}
	if _, err := config.ReadToken(dir); err != nil {
		if errors.Is(err, config.ErrNotSignedIn) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

// notSignedIn is the error of a command that needs a platform and has none.
func notSignedIn() error {
	return &config.Error{
		Message: "not signed in",
		Hint:    "run sibilla login",
	}
}

// supabaseCLI is the official CLI of this run: the pinned one, from the path the
// environment names or from the cache.
func (c *cli) supabaseCLI() (string, error) {
	pins, err := c.pins()
	if err != nil {
		return "", err
	}
	finder := supabasecli.New(supabasecli.Pins{
		Version:   pins.SupabaseCliVersion,
		Checksums: pins.SupabaseCliSHA256,
	}, func(message string) supabasecli.Stepper {
		return c.t.Start(message)
	})
	finder.Getenv = func(name string) string { return lookup(c.environ, name) }
	path, err := finder.Path()
	if err != nil {
		return "", withCLIHint(err)
	}
	return path, nil
}

// pins is the pinned versions of deploy/versions.env.
func (c *cli) pins() (deploy.Versions, error) {
	if c.pinned == nil {
		loaded, err := deploy.Load()
		if err != nil {
			return deploy.Versions{}, err
		}
		c.pinned = &loaded
	}
	return *c.pinned, nil
}

// withCLIHint adds the way out to the failures of finding the official CLI, each
// of which is otherwise a dead end.
func withCLIHint(err error) error {
	var noPin supabasecli.ErrNoPin
	var checksum supabasecli.ErrChecksum
	var download supabasecli.ErrDownload
	var extract supabasecli.ErrExtract
	var wrongVersion supabasecli.ErrVersion
	if errors.As(err, &noPin) || errors.As(err, &checksum) || errors.As(err, &download) ||
		errors.As(err, &extract) || errors.As(err, &wrongVersion) {
		return &config.Error{
			Message: err.Error(),
			Hint:    "set " + supabasecli.Env + " to the path of the official Supabase CLI this build runs",
		}
	}
	return err
}

func lookup(environ []string, name string) string {
	for _, entry := range environ {
		if key, value, found := strings.Cut(entry, "="); found && key == name {
			return value
		}
	}
	return ""
}

// link finds a project by exact ref, else by exact name, and runs the official
// CLI's link on it with any further argument kept.
func (c *cli) link(args []string) int {
	name := args[0]
	rest := args[1:]
	if strings.TrimSpace(name) == "" {
		return c.fail(usagef("link needs the name or the ref of a project"))
	}

	signedIn, err := c.session()
	if err != nil {
		return c.fail(err)
	}
	projects, err := signedIn.client.Projects()
	if err != nil {
		return c.fail(err)
	}

	ref, err := findProject(projects, name, "link")
	if err != nil {
		return c.fail(err)
	}

	project, err := projectByRef(projects, ref)
	if err != nil {
		return c.fail(err)
	}
	if project.Status == "INACTIVE" {
		return c.linkSiteOnly(project, rest)
	}

	official := []string{"link", "--project-ref", ref}
	official = append(official, rest...)
	return c.passThrough(official)
}

// linkSiteOnly links a project with no backend without the official CLI, whose
// link stops on a project it reads as paused. The official link's own flags are
// about the database, which there is none of, so only --workdir is read.
func (c *cli) linkSiteOnly(project config.Project, args []string) int {
	workdir, err := linkWorkdir(args)
	if err != nil {
		return c.fail(err)
	}
	if err := writeLink(workdir, project.Ref); err != nil {
		return c.fail(err)
	}
	c.t.Success(fmt.Sprintf("%s (%s) is linked; it has no backend, so only sibilla deploy, rollback and domains work here",
		project.Name, project.Ref))
	return exitOK
}

// linkWorkdir is the directory a link lands in: --workdir, which the official
// CLI takes as the working directory itself, else the one it finds from here.
func linkWorkdir(args []string) (string, error) {
	for i, arg := range args {
		if arg == "--" {
			break
		}
		dir, given := strings.CutPrefix(arg, "--workdir=")
		if arg == "--workdir" && i+1 < len(args) {
			dir, given = args[i+1], true
		}
		if given {
			workdir, err := filepath.Abs(dir)
			if err != nil {
				return "", fmt.Errorf("cannot read the working directory: %w", err)
			}
			return workdir, nil
		}
	}
	workdir, _, err := projectWorkdir(".")
	return workdir, err
}

// findProject is the exact ref first, then the exact name. A name two projects
// share is an error that lists the refs, so a person can pick one. command is the
// one that asked, which is what the hint names.
func findProject(projects []config.Project, wanted, command string) (string, error) {
	for _, project := range projects {
		if project.Ref == wanted {
			return project.Ref, nil
		}
	}
	var named []config.Project
	for _, project := range projects {
		if project.Name == wanted {
			named = append(named, project)
		}
	}
	switch len(named) {
	case 1:
		return named[0].Ref, nil
	case 0:
		return "", &config.Error{
			Message: fmt.Sprintf("no project is named or has the ref %q", wanted),
			Hint:    "run sibilla projects to see the ones you have",
		}
	}
	refs := make([]string, 0, len(named))
	for _, project := range named {
		refs = append(refs, project.Ref)
	}
	hint := "run sibilla link with the ref of the one you mean: " + strings.Join(refs, ", ")
	if command != "link" {
		hint = "run sibilla " + command + " --project with the ref of the one you mean: " + strings.Join(refs, ", ")
	}
	return "", &config.Error{
		Message: fmt.Sprintf("%d projects are named %q", len(named), wanted),
		Hint:    hint,
	}
}
