package main

import (
	"fmt"

	"sibilla/internal/config"
	"sibilla/internal/terminal"
)

// domainsFlags are the flags the three domains commands take.
var domainsFlags = merge(boolFlags("--json"), valueFlags("--project"))

// domains lists a project's custom domains, or adds or removes one.
func (c *cli) domains(args []string) int {
	parsed, err := parse(args, domainsFlags)
	if err != nil {
		return c.fail(err)
	}
	action, host := "", ""
	if len(parsed.positionals) == 2 {
		action, host = parsed.positionals[0], parsed.positionals[1]
	}
	if len(parsed.positionals) != 0 && action != "add" && action != "remove" {
		return c.fail(&usageError{
			message: "domains takes nothing, add <host> or remove <host>",
			hint:    "run sibilla domains, sibilla domains add app.example.com or sibilla domains remove app.example.com",
		})
	}

	signedIn, err := c.session()
	if err != nil {
		return c.fail(err)
	}
	project, err := c.siteProject(signedIn, parsed.value("--project"), "domains")
	if err != nil {
		return c.fail(err)
	}

	switch action {
	case "add":
		return c.addDomain(signedIn, project, host)
	case "remove":
		return c.removeDomain(signedIn, project, host)
	default:
		return c.listDomains(signedIn, project)
	}
}

// domainDocument is one domain in the --json documents.
type domainDocument struct {
	Host   string           `json:"host"`
	URL    string           `json:"url"`
	State  string           `json:"state"`
	Reason string           `json:"reason"`
	DNS    config.DNSRecord `json:"dns"`
}

func documentOf(domain config.Domain) domainDocument {
	return domainDocument{
		Host:   terminal.Clean(domain.Host),
		URL:    terminal.Clean(domain.URL),
		State:  terminal.Clean(domain.State),
		Reason: terminal.Clean(domain.Reason),
		DNS: config.DNSRecord{
			Type:  terminal.Clean(domain.DNS.Type),
			Name:  terminal.Clean(domain.DNS.Name),
			Value: terminal.Clean(domain.DNS.Value),
		},
	}
}

func (c *cli) listDomains(signedIn session, project config.Project) int {
	domains, err := signedIn.client.Domains(project.Ref)
	if err != nil {
		return c.fail(notReady(err, project))
	}
	documents := make([]domainDocument, 0, len(domains))
	for _, domain := range domains {
		documents = append(documents, documentOf(domain))
	}
	if c.json() {
		return c.writeJSON(struct {
			Project projectDocument  `json:"project"`
			Domains []domainDocument `json:"domains"`
		}{Project: projectDocument{Name: project.Name, Ref: project.Ref}, Domains: documents})
	}

	out := c.t.Out.Writer()
	if len(documents) == 0 {
		fmt.Fprintf(out, "%s has no custom domain: add one with sibilla domains add <host>\n", project.Name)
		return exitOK
	}
	table := terminal.Table{
		Header: []string{"HOST", "STATE", "DNS RECORD"},
		Paint: func(row, col int, value string) string {
			if col != 1 {
				return value
			}
			return paintDomainState(c.t.Out, value)
		},
	}
	for _, d := range documents {
		table.Rows = append(table.Rows, []string{d.Host, d.State, d.DNS.Type + " " + d.DNS.Value})
	}
	if err := table.WriteTo(c.t.Out); err != nil {
		return c.fail(err)
	}
	for _, d := range documents {
		if d.State != "ready" && d.Reason != "" {
			fmt.Fprintf(out, "%s: %s\n", d.Host, d.Reason)
		}
	}
	return exitOK
}

func (c *cli) addDomain(signedIn session, project config.Project, host string) int {
	domain, err := signedIn.client.AddDomain(project.Ref, host)
	if err != nil {
		return c.fail(notReady(err, project))
	}
	document := documentOf(domain)
	if c.json() {
		return c.writeJSON(struct {
			Project projectDocument `json:"project"`
			domainDocument
		}{Project: projectDocument{Name: project.Name, Ref: project.Ref}, domainDocument: document})
	}
	c.t.Success(fmt.Sprintf("%s is a domain of %s (%s)", document.Host, project.Name, project.Ref))
	fmt.Fprintf(c.t.Out.Writer(), "Set a %s record from %s to %s (for the apex of a zone, an A record to the address of %s).\n"+
		"Its certificate is asked for once the name resolves here: run sibilla domains to see it ready.\n",
		document.DNS.Type, document.DNS.Name, document.DNS.Value, document.DNS.Value)
	return exitOK
}

func (c *cli) removeDomain(signedIn session, project config.Project, host string) int {
	if err := signedIn.client.RemoveDomain(project.Ref, host); err != nil {
		return c.fail(notReady(err, project))
	}
	if c.json() {
		return c.writeJSON(struct {
			Project projectDocument `json:"project"`
			Host    string          `json:"host"`
			Removed bool            `json:"removed"`
		}{Project: projectDocument{Name: project.Name, Ref: project.Ref}, Host: host, Removed: true})
	}
	c.t.Success(fmt.Sprintf("%s is not a domain of %s (%s) any more", host, project.Name, project.Ref))
	return exitOK
}

// paintDomainState colors a domain's state the way a project status is: ready
// is green, waiting is on its way, failed needs someone to look.
func paintDomainState(s terminal.Stream, word string) string {
	switch word {
	case "ready":
		return s.Green(word)
	case "waiting":
		return s.Cyan(word)
	case "failed":
		return s.Red(word)
	default:
		return word
	}
}

// domainsHelp is the help of the domains commands.
const domainsHelp = `Usage:
  sibilla domains [--project <name-or-ref>] [--json]
  sibilla domains add <host> [--project <name-or-ref>] [--json]
  sibilla domains remove <host> [--project <name-or-ref>] [--json]

domains lists the hosts a project's site answers on besides its own address,
each with the state of its certificate and the DNS record that sends it here.
add gives the site one more host, such as app.example.com, and remove takes one
away. Without --project it is the project linked to this directory.

Flags:
  --project <p>   the project, by ref or by name
  --json          one JSON document on stdout, for a script
`
