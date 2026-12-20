package ping

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type linkedinSettings struct {
	headless, linksOnly, syncMode, noAnonymize          bool
	pages, timeout                                      int
	levels, posted, order, browser, proxy, jobURL, path string
}

var experienceCodes = map[string]string{"internship": "1", "entry_level": "2", "associate": "3", "mid_senior": "4", "mid_senior_level": "4", "director": "5", "executive": "6"}
var periodCodes = map[string]string{"any_time": "", "past_month": "r2592000", "past_week": "r604800", "past_24_hours": "r86400"}

func (o *options) parseLinkedIn(fs *flag.FlagSet, args []string) error {
	l := &o.link
	o.scrapers = []string{"linkedin"}
	fs.IntVar(&l.pages, "max-pages", 1, "search pages")
	fs.IntVar(&o.maxJobs, "max-jobs", 0, "maximum details or links (all by default)")
	fs.BoolVar(&l.headless, "headless", false, "run without visible browser")
	fs.BoolVar(&o.dry, "dry-run", false, "show plan without browser access")
	fs.StringVar(&l.browser, "browser", "chromium", "chromium, firefox or webkit")
	fs.IntVar(&l.timeout, "timeout", 20, "page timeout in seconds")
	fs.StringVar(&l.path, "output", "", "destination JSON")
	fs.StringVar(&l.levels, "experience-levels", "", "comma-separated LinkedIn experience names")
	fs.StringVar(&l.posted, "date-posted", "", "any_time, past_month, past_week or past_24_hours")
	fs.StringVar(&l.order, "sort-by", "", "recent or relevance")
	fs.BoolVar(&l.linksOnly, "links-only", false, "collect links only")
	fs.StringVar(&l.jobURL, "job-url", "", "single LinkedIn job URL")
	fs.BoolVar(&l.syncMode, "sync", false, "use the legacy synchronous output label")
	fs.StringVar(&l.proxy, "proxy", "", "browser proxy")
	fs.BoolVar(&l.noAnonymize, "no-anonymize", false, "use normal browser resource policy")
	var words []string
	for len(args) > 0 {
		if err := fs.Parse(args); err != nil {
			return err
		}
		if fs.NArg() == 0 {
			break
		}
		words = append(words, fs.Arg(0))
		args = fs.Args()[1:]
	}
	if l.jobURL != "" {
		if linkedInJob(l.jobURL) == "" || len(words) > 2 || l.linksOnly {
			return errors.New("expected a LinkedIn job URL for single-job extraction")
		}
	} else if len(words) != 2 || strings.TrimSpace(words[0]) == "" || strings.TrimSpace(words[1]) == "" {
		return errors.New("linkedin requires keywords and location, or --job-url")
	} else {
		o.keywords, o.locations = words[0], words[1:]
	}
	if l.pages < 1 || l.pages > 1000 || o.maxJobs < 0 || l.timeout < 1 || l.timeout > 300 || !contains(l.browser, "chromium", "firefox", "webkit") || !contains(l.order, "", "relevance", "recent") {
		return errors.New("invalid LinkedIn browser, sort, timeout or bounds")
	}
	if _, ok := periodCodes[l.posted]; !ok && l.posted != "" {
		return errors.New("invalid posting period")
	}
	for _, level := range l.experienceLevels() {
		if experienceCodes[level] == "" {
			return errors.New("unknown experience level")
		}
	}
	return nil
}

func (l linkedinSettings) experienceLevels() []string {
	if l.levels == "" {
		return nil
	}
	return unique(strings.Split(l.levels, ",")...)
}
func (l linkedinSettings) listing(keywords, location string, page int) string {
	params := url.Values{"keywords": {keywords}, "location": {location}}
	if page > 0 {
		params.Set("start", strconv.Itoa(25*page))
	}
	var levels []string
	for _, v := range l.experienceLevels() {
		levels = append(levels, experienceCodes[v])
	}
	if len(levels) > 0 {
		params.Set("f_E", strings.Join(levels, ","))
	}
	if v := periodCodes[l.posted]; v != "" {
		params.Set("f_TPR", v)
	}
	if l.order == "recent" {
		params.Set("sortBy", "DD")
	} else if l.order == "relevance" {
		params.Set("sortBy", "R")
	}
	return "https://www.linkedin.com/jobs/search/?" + params.Encode()
}

func (o options) writeLinkedIn(links []string, jobs []Object) error {
	l := o.link
	now := time.Now()
	suffix := now.Format("20060102_150405") + ".json"
	path := l.path
	if l.jobURL != "" {
		if len(jobs) != 1 {
			return errors.New("job detail unavailable")
		}
		return writeJSON(first(path, "job_details_"+suffix), jobs[0])
	}
	version := "playwright"
	if l.syncMode {
		version += "-sync"
	}
	data := Object{"scraped_at": now.Format("2006-01-02T15:04:05.000000"), "scraper_version": version}
	kind := "details"
	if l.linksOnly {
		kind = "links"
		data["job_links"], data["total_count"] = nonNil(links), len(links)
	} else {
		var limit any
		if o.maxJobs > 0 {
			limit = o.maxJobs
		}
		proxy := l.proxy
		if strings.ContainsAny(proxy, "@?#") {
			proxy = "[redacted]"
		}
		data["search_params"] = Object{"keywords": o.keywords, "location": o.locations[0], "max_pages": l.pages, "experience_levels": l.experienceLevels(),
			"date_posted": null(l.posted), "sort_by": null(l.order), "max_jobs": limit, "browser": l.browser, "headless": l.headless, "anonymize": !l.noAnonymize, "proxy": null(proxy)}
		data["jobs"], data["total_jobs_found"] = nonNil(jobs), len(jobs)
	}
	if path == "" {
		cleanName := func(s string) string {
			return strings.ReplaceAll(strings.TrimSpace(re(`[^\pL\pN _-]`).ReplaceAllString(s, "")), " ", "_")
		}
		path = filepath.Join("output", "linkedin", "linkedin_jobs_"+kind+"_"+cleanName(o.keywords)+"_"+cleanName(o.locations[0])+"_"+suffix)
	}
	return writeJSON(path, data)
}

func (p *pipeline) search(ctx context.Context) error {
	var err error
	if contains("linkedin", p.scrapers...) {
		w := &Worker{linkedIn: true}
		err = p.linkedInSearch(ctx, w)
		err = errors.Join(err, w.Close())
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if contains("company_careers", p.scrapers...) {
		_, e := p.collect(ctx, emptyState())
		err = errors.Join(err, e)
	}
	if p.db != nil {
		stats, e := p.db.stats(ctx)
		if e == nil {
			e = p.printJSON(stats)
		}
		err = errors.Join(err, e)
	}
	return err
}

// LinkedIn is independent of employer lifecycle state. Persist each verified
// job as it arrives, so a failed detail or later page cannot erase progress.
func (p *pipeline) linkedInSearch(ctx context.Context, w browserTransport) error {
	settings := p.link
	session := nextID()
	wait := p.scan.wait
	if wait == nil {
		wait = delay
	}
	calls := 0
	invoke := func(op string, args Object) (Object, error) {
		timeout := time.Duration(settings.timeout) * time.Second
		if op == "linkedin_open" {
			timeout *= 3
		}
		child, cancel := context.WithTimeout(ctx, timeout+5*time.Second)
		defer cancel()
		args["session"] = session
		frame, err := w.call(child, op, args, func() { calls++ })
		if err != nil {
			return nil, err
		}
		return frame.Data, nil
	}
	_, err := invoke("linkedin_open", Object{"browser": settings.browser, "headless": settings.headless, "timeoutMs": settings.timeout * 1000, "proxy": settings.proxy, "private": !settings.noAnonymize})
	if err != nil {
		return fmt.Errorf("LinkedIn session failed: %w", err)
	}
	defer func() {
		release, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		_, _ = w.call(release, "release", Object{"session": session}, nil)
	}()
	var links []string
	var jobs []Object
	var acquisition error
	seen := map[string]bool{}
	saved, existing, failed := 0, 0, 0
	details := func(raw string) error {
		if settings.linksOnly {
			return nil
		}
		if p.db != nil {
			exists, err := p.db.exists(ctx, raw)
			if err != nil {
				return err
			}
			if exists {
				existing++
				return nil
			}
		}
		data, err := invoke("linkedin_job", Object{"url": raw, "extract": true})
		if err != nil {
			return err
		}
		if linkedInJob(field(data, "finalURL")) != linkedInJob(raw) {
			return errIdentity
		}
		job, err := linkedInDetails(obj(data["detail"]), raw)
		if err != nil {
			return err
		}
		if p.db == nil {
			jobs = append(jobs, job)
		} else {
			added, err := p.db.save(ctx, job)
			if err != nil {
				return err
			}
			if added {
				saved++
			} else {
				existing++
			}
		}
		return nil
	}
	if settings.jobURL != "" {
		if err := details(settings.jobURL); err != nil {
			return err
		}
		return p.writeLinkedIn(nil, jobs)
	}
locations:
	for i, location := range p.locations {
		if i > 0 {
			if err := wait(ctx, 3*time.Second); err != nil {
				return err
			}
		}
		count := 0
		for page := 0; page < settings.pages; page++ {
			if page > 0 {
				if err := wait(ctx, 3*time.Second); err != nil {
					return err
				}
			}
			raw := settings.listing(p.keywords, location, page)
			data, err := invoke("linkedin_links", Object{"url": raw, "extract": true})
			if err != nil {
				acquisition = err
				break locations
			}
			pageLinks, more, err := linkedInLinks(obj(data["listing"]), field(data, "finalURL"), raw)
			if err != nil {
				acquisition = err
				break locations
			}
			before := count
			for _, link := range pageLinks {
				if seen[link] {
					continue
				}
				seen[link] = true
				links = append(links, link)
				count++
				if !settings.linksOnly {
					if err := wait(ctx, 2*time.Second); err != nil {
						return err
					}
					if err = details(link); err != nil {
						failed++
						if ctx.Err() != nil {
							return ctx.Err()
						}
						if errors.Is(err, errBlocked) || errors.Is(err, errProtocol) || errors.Is(err, errIdentity) {
							acquisition = err
							break locations
						}
					}
				}
				if p.maxJobs > 0 && count >= p.maxJobs {
					break
				}
			}
			if !more || count == before || p.maxJobs > 0 && count >= p.maxJobs {
				break
			}
		}
	}
	if p.db == nil {
		if err := p.writeLinkedIn(links, jobs); err != nil {
			return err
		}
	}
	fmt.Fprintf(p.outputWriter, "LinkedIn links %d, saved %d, existing %d, failed details %d, requests %d\n", len(links), saved, existing, failed, calls)
	if acquisition != nil {
		return fmt.Errorf("LinkedIn collection incomplete: %w", acquisition)
	}
	if failed > 0 && len(jobs)+saved+existing == 0 {
		return errors.New("all LinkedIn details failed")
	}
	return nil
}
