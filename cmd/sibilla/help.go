package main

import (
	"fmt"
	"strings"

	"sibilla/internal/terminal"
)

// helpText is the help of the CLI. It names the commands of our own and says
// where the rest goes; it never mentions what does not exist yet.
const helpText = `sibilla is the command line of your Sibilla platform. It signs in once, then
runs the official Supabase CLI against the platform.

Usage:
  sibilla login [--address <url>] [--token <token> | --token-stdin] [--ca <file>]
  sibilla logout
  sibilla whoami [--json]
  sibilla projects [--json]
  sibilla create <name> [--org <slug>] [--no-backend] [--json]
  sibilla backend [add | remove [--confirm <name>] [--without-copy]] [--project <name-or-ref>] [--json]
  sibilla link <name-or-ref> [arguments for the official link]
  sibilla deploy <dir> [--project <name-or-ref>] [--json]
  sibilla deploy --image <reference> [--port <n>] [--memory <MiB>] [--no-wait] [--project <name-or-ref>] [--json]
  sibilla rollback [number] [--no-wait] [--project <name-or-ref>] [--json]
  sibilla deploys [number] [--project <name-or-ref>] [--json]
  sibilla app env (list | set NAME=value ... | unset NAME ...) [--project <name-or-ref>] [--json]
  sibilla app registry (set <registry> <username> | show | clear) [--project <name-or-ref>] [--json]
  sibilla app logs [--tail <n>] [--previous] [--project <name-or-ref>]
  sibilla domains [add <host> | remove <host>] [--project <name-or-ref>] [--json]
  sibilla version
  sibilla <command of the official Supabase CLI> [arguments...]

Every other command is the official Supabase CLI's, run against your platform
with your token: sibilla db push, sibilla functions deploy, and the rest.

Flags:
  --json          one JSON document on stdout, for a script
  -h, --help      this help, also on a command of ours
  --address <u>   the platform, for example https://sibilla.example.com
  --token <t>     the access token, made in the console
  --token-stdin   read the access token from stdin
  --ca <file>     the certificate authority that signs the platform's certificate
  --project <p>   the project deploy, rollback, deploys, app, domains and backend act on, by ref or by name
`

// help prints the banner and the help. The banner is a picture, so it is only on
// a terminal, and only when the help was asked for rather than a command run
// wrong.
func (c *cli) help(args []string) int {
	if len(args) > 1 {
		return c.fail(&usageError{
			message: fmt.Sprintf("%q is not an argument of the help", args[1]),
			hint:    "run sibilla help",
		})
	}
	if c.t.Out.Terminal() && !c.json() {
		_ = terminal.Banner(c.t.Out.Writer(), c.t.Out)
		fmt.Fprintln(c.t.Out.Writer())
	}
	fmt.Fprint(c.t.Out.Writer(), helpText)
	return exitOK
}

// version prints its own version and the official CLI it runs.
func (c *cli) version(args []string) int {
	if err := noArguments(args); err != nil {
		return c.fail(err)
	}
	pins, err := c.pins()
	if err != nil {
		return c.fail(err)
	}
	if c.json() {
		return c.writeJSON(struct {
			Version     string `json:"version"`
			SupabaseCLI string `json:"supabase_cli"`
		}{Version: version, SupabaseCLI: pins.SupabaseCliVersion})
	}
	fmt.Fprintf(c.t.Out.Writer(), "sibilla %s\n", version)
	fmt.Fprintf(c.t.Out.Writer(), "official Supabase CLI %s\n", pins.SupabaseCliVersion)
	return exitOK
}

// flags is the set of flags one of our commands takes.
type flags map[string]bool

// parsedArgs is one command's arguments after the flags are taken out.
type parsedArgs struct {
	values      map[string]string
	bools       map[string]bool
	positionals []string
}

func (p parsedArgs) value(name string) string { return p.values[name] }
func (p parsedArgs) given(name string) bool   { return p.bools[name] }

// has says whether a flag that takes a value was passed.
func (p parsedArgs) has(name string) bool {
	_, ok := p.values[name]
	return ok
}

// parse reads the flags a command takes. A flag that takes a value needs one,
// and an unknown flag is wrong usage. A -- is refused with what follows it: a
// command of ours takes no argument the official CLI could have meant.
func parse(args []string, known flags) (parsedArgs, error) {
	result := parsedArgs{values: map[string]string{}, bools: map[string]bool{}}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			if i+1 < len(args) {
				return parsedArgs{}, &usageError{
					message: fmt.Sprintf("this command takes no argument, and %q is one", args[i+1]),
					hint:    "run sibilla --help for the commands of this CLI",
				}
			}
			return result, nil
		}
		if !strings.HasPrefix(arg, "-") {
			result.positionals = append(result.positionals, arg)
			continue
		}
		name, value, hasValue := strings.Cut(arg, "=")
		takesValue, ok := known[name]
		if !ok {
			return parsedArgs{}, &usageError{
				message: fmt.Sprintf("%s is not a flag of this command", name),
				hint:    "run sibilla --help for the flags of this CLI",
			}
		}
		if !takesValue {
			if hasValue {
				return parsedArgs{}, &usageError{
					message: fmt.Sprintf("%s takes no value", name),
					hint:    "run sibilla --help for the flags of this CLI",
				}
			}
			result.bools[name] = true
			continue
		}
		if !hasValue {
			i++
			if i >= len(args) {
				return parsedArgs{}, &usageError{
					message: fmt.Sprintf("%s needs a value", name),
					hint:    "run sibilla --help for the flags of this CLI",
				}
			}
			value = args[i]
		}
		result.values[name] = value
	}
	return result, nil
}

// boolFlags are the flags a command takes that carry no value.
func boolFlags(names ...string) flags {
	set := flags{}
	for _, name := range names {
		set[name] = false
	}
	return set
}

// valueFlags are the flags a command takes with a value.
func valueFlags(names ...string) flags {
	set := flags{}
	for _, name := range names {
		set[name] = true
	}
	return set
}
