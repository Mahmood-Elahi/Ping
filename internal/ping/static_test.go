package ping

import (
	"net/http"
	"strings"
	"testing"
)

func TestListingProfiles(t *testing.T) {
	targets, e := Registry("../../config", true, true)
	if e != nil {
		t.Fatal(e)
	}
	var sealed, statics, browser int
	for _, a := range targets {
		switch a.Family() {
		case "static_html":
			statics++
		case "browser_rendered_html":
			browser++
			a.EndpointVariant = a.BrowserStaticVariant
		default:
			continue
		}
		if e := a.staticContract(); e != nil {
			t.Errorf("%s: %v", a.Name, e)
		}
		if a.countedHTML() {
			sealed++
			a.MaxJobs--
			if a.staticContract() == nil {
				t.Errorf("counted profile drift %s", a.Name)
			}
		}
	}
	if sealed != 4 || statics != 24 || browser != 4 {
		t.Fatal(sealed, statics, browser)
	}
}
func TestListingMutation(t *testing.T) {
	for _, c := range examples[providerCase](t, "providers") {
		if c.Target.Platform != "static_html" || !c.Target.countedHTML() {
			continue
		}
		a := c.Target
		a.defaults(false)
		attempts := 0
		s := newScan(t.Context(), a, roundTrip(func(req *http.Request) (*http.Response, error) {
			op := c.Requests[attempts%len(c.Requests)]
			attempts++
			if attempts%len(c.Requests) == 0 {
				external := field(c.Jobs[0].Raw, "external_job_id")
				op.Body = strings.ReplaceAll(op.Body, external, external+"9")
			}
			return reply(req, 200, op.Body), nil
		}), nil)
		s.wait = instant
		s.collect(staticHTML)
		if s.Authoritative() || attempts != len(c.Requests)*2 || s.Restarts != 1 || s.Health != changed {
			t.Errorf("%s repeated mutation %d requests %d restarts %s", a.Name, attempts, s.Restarts, s.Health)
		}
	}
}
