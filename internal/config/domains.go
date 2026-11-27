package config

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/url"
)

// Domain is one custom domain of a project's site: where it answers, how far
// its certificate is, and the DNS record that sends the host to the platform.
type Domain struct {
	Host      string    `json:"host"`
	URL       string    `json:"url"`
	State     string    `json:"state"`
	Reason    string    `json:"reason"`
	CreatedAt string    `json:"created_at"`
	DNS       DNSRecord `json:"dns"`
}

// DNSRecord is the record a person sets for a domain.
type DNSRecord struct {
	Type  string `json:"type"`
	Name  string `json:"name"`
	Value string `json:"value"`
}

// Domains lists a project's custom domains, oldest first.
func (c *Client) Domains(ref string) ([]Domain, error) {
	var answer struct {
		Domains []Domain `json:"domains"`
	}
	err := c.callSite(ref, siteCall{method: http.MethodGet, suffix: "/domains"}, func(body []byte) error {
		return json.Unmarshal(body, &answer)
	})
	if err != nil {
		return nil, err
	}
	return answer.Domains, nil
}

// AddDomain gives a project's site one more host.
func (c *Client) AddDomain(ref, host string) (Domain, error) {
	body, err := json.Marshal(map[string]string{"host": host})
	if err != nil {
		return Domain{}, err
	}
	var domain Domain
	err = c.callSite(ref, siteCall{
		method:          http.MethodPost,
		suffix:          "/domains",
		body:            bytes.NewReader(body),
		contentLength:   int64(len(body)),
		contentType:     "application/json",
		mayHaveHappened: "the domain may have been added",
	}, func(answer []byte) error {
		if err := json.Unmarshal(answer, &domain); err != nil {
			return err
		}
		if domain.Host == "" {
			return errNotADomain
		}
		return nil
	})
	if err != nil {
		return Domain{}, err
	}
	return domain, nil
}

// RemoveDomain takes a host away from a project's site.
func (c *Client) RemoveDomain(ref, host string) error {
	return c.callSite(ref, siteCall{
		method:          http.MethodDelete,
		suffix:          "/domains/" + url.PathEscape(host),
		mayHaveHappened: "the domain may have been removed",
	}, func([]byte) error { return nil })
}
