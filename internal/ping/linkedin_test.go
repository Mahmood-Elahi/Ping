package ping

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const linkedInSample = `<title>Software Intern | Example | LinkedIn</title>
<main data-job-id="1"><h1>Software Intern</h1><div class="jobs-unified-top-card__company-name">Example</div>
<div class="job-details-jobs-unified-top-card__tertiary-description-container"><span>Toronto, Canada</span><span>Hybrid</span><span>2 days ago</span></div>
<div class="jobs-description__content"><p>Develop <b>test</b> cases.</p></div>
<div class="job-details-fit-level-preferences"><strong>Internship</strong></div>
<button>Easy Apply</button>
<div class="hirer-card"><a href="/in/local/"><strong>Example Recruiter</strong></a><span class="jobs-poster__title">Recruiter</span></div>
<ul class="js-similar-jobs-list"><li><a href="/jobs/view/2/"><h3>Hardware Intern</h3></a></li></ul>
</main>`

type linkedInFixture struct {
	ops  []string
	page int
}

func (w *linkedInFixture) call(ctx context.Context, op string, args Object, dispatch func()) (browserFrame, error) {
	if _, ok := ctx.Deadline(); !ok {
		return browserFrame{}, fmt.Errorf("operation missing deadline")
	}
	w.ops = append(w.ops, op)
	raw := field(args, "url")
	doc := linkedInSample
	switch op {
	case "linkedin_open", "release":
		return browserFrame{Data: Object{}}, nil
	case "linkedin_job":
		if linkedInJob(raw) != "1" {
			return browserFrame{}, errTransient
		}
	case "linkedin_links":
		w.page++
		if w.page == 1 {
			doc = `<li data-occludable-job-id="1"><a href="/jobs/view/role-1?trk=x">One</a></li><a href="/jobs/view/1/">One</a><button aria-label="Next">Next</button>`
		} else {
			doc = `<div data-job-id="2"></div><div data-job-id="3"></div>`
		}
	default:
		return browserFrame{}, errProtocol
	}
	dispatch()
	return browserFrame{Data: Object{"html": doc, "finalURL": raw}, Requests: 1, Actions: 1, Status: 200}, nil
}

func TestLinkedInCLI(t *testing.T) {
	for _, syncMode := range []bool{true, false} {
		for _, mode := range []string{"links", "details", "job"} {
			path := filepath.Join(t.TempDir(), "results.json")
			args := []string{"linkedin", "--output", path, "--max-jobs", "2", "--max-pages", "2"}
			if syncMode {
				args = append(args, "--sync")
			}
			if mode == "job" {
				args = append(args, "--job-url", linkedInLink("1"))
			} else {
				args = append(args, "software", "Canada")
			}
			if mode == "links" {
				args = append(args, "--links-only")
			}
			args = append(args, "--proxy", "http"+"://user:synthetic@proxy.invalid")
			opts, err := parseOptions(args, "../../config", io.Discard)
			if err != nil {
				t.Fatal(err)
			}
			p := pipeline{options: opts, outputWriter: io.Discard, scan: scanner{wait: instant}}
			worker := &linkedInFixture{}
			if err = p.linkedInSearch(t.Context(), worker); err != nil {
				t.Fatal(mode, err)
			}
			raw, err := os.ReadFile(path)
			var result Object
			if err != nil || !decode(string(raw), &result) || bytes.Contains(raw, []byte("synthetic")) || worker.ops[len(worker.ops)-1] != "release" {
				t.Fatal(result, err, worker.ops)
			}
			if mode == "job" {
				if worker.page != 0 || result["title"] != "Software Intern" || result["company"] != "Example" || result["location"] != "Toronto, Canada" || result["date_posted"] != "2 days ago" ||
					result["apply_info"] != "Easy Apply" || result["employment_type"] != "Internship" || result["work_type"] != "Hybrid" || field(result, "hiring_team.0.name") != "Example Recruiter" || field(result, "related_jobs.0.job_url") != linkedInLink("2") {
					t.Fatal(result)
				}
				continue
			}
			if worker.page != 2 || syncMode != strings.HasSuffix(field(result, "scraper_version"), "-sync") {
				t.Fatal(result, worker.ops)
			}
			if mode == "links" {
				if len(worker.ops) != 4 || compact(result["job_links"]) != compact([]string{linkedInLink("1"), linkedInLink("2")}) || integer(result["total_count"]) != 2 {
					t.Fatal(result)
				}
			} else if field(result, "search_params.proxy") != "[redacted]" || integer(result["total_jobs_found"]) != 1 || field(result, "jobs.0.company") != "Example" || len(worker.ops) != 6 {
				t.Fatal(result, worker.ops)
			}
		}
	}
}

func TestLinkedInIdentity(t *testing.T) {
	l := linkedinSettings{levels: "entry_level,mid_senior", order: "recent", posted: "past_week"}
	raw := l.listing("R&D", "Toronto", 1)
	if !strings.Contains(raw, "keywords=R%26D") || !strings.Contains(raw, "f_E=2%2C4") || !strings.Contains(raw, "start=25") || !strings.Contains(raw, "sortBy=DD") || !strings.Contains(raw, "f_TPR=r604800") {
		t.Fatal(raw)
	}
	for _, markup := range []string{`<li data-occludable-job-id="123"><a href="/jobs/view/1"></a></li>`, `<a href="https://evil.test/jobs/view/1/"></a>`, "<h1>Login</h1>"} {
		if _, _, err := linkedInLinks(markup, raw, raw); err == nil {
			t.Fatal("accepted invalid card", markup)
		}
	}
	if _, _, err := linkedInLinks(`<li data-job-id="1"></li>`, l.listing("R&D", "Toronto", 0), raw); err == nil {
		t.Fatal("accepted repeated page")
	}
	if _, err := linkedInDetails(linkedInSample, linkedInLink("2")); err == nil {
		t.Fatal("wrong job")
	}
	for _, bad := range []string{"http://www.linkedin.com/jobs/view/1", "https://www.linkedin.com.invalid/jobs/view/1", "https://user@linkedin.com/jobs/view/1", "https://linkedin.com/jobs/view/somewhere"} {
		if linkedInJob(bad) != "" {
			t.Fatal(bad)
		}
	}
}

func TestLinkedInLocalDedup(t *testing.T) {
	db, err := openJobs(t.Context(), filepath.Join(t.TempDir(), "jobs.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	opts, err := parseOptions([]string{"search", "software"}, "../../config", io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	p := pipeline{options: opts, outputWriter: io.Discard, scan: scanner{wait: instant}, db: db, started: time.Now()}
	for i := range 2 {
		worker := &linkedInFixture{}
		if err := p.linkedInSearch(t.Context(), worker); err != nil {
			t.Fatal(err)
		}
		if len(worker.ops) != 4-i {
			t.Fatal(worker.ops)
		}
	}
}
