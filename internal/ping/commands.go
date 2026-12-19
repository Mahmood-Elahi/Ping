package ping

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const help = `Ping — New roles. Less noise.

Usage
  ping validate                      Check production configuration offline
  ping preflight                     Check configuration and credential files offline
  ping search KEYWORDS [options]     Search LinkedIn or company careers and save locally
  ping linkedin [KEYWORDS LOCATION]  Save links, details or a single job as JSON
  ping student [options]             Scan student roles to SQLite and Supabase
  ping dashboard [options]           Scan, synchronize and publish managed tabs
  ping retention [options]           Read the guarded Supabase retention plan

Run from the repository root. Use 'ping COMMAND --help' to see options.
Use --dry-run on search, student or dashboard for an offline plan.
`

type options struct {
	link                                                    linkedinSettings
	mode, dir, output, keywords, jobType, experience        string
	profilePath, timingPath, resume                         string
	locations, scrapers                                     []string
	maxJobs, batch                                          int
	audit, dry, skipSheets, durable, includeNewGrad, public bool
	asOf                                                    time.Time
}

// Accept both repeated Go flags and the established variadic CLI spelling.
func multiArgs(args []string) ([]string, error) {
	out := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		name := args[i]
		if !contains(name, "--locations", "-l", "--scrapers") {
			out = append(out, name)
			continue
		}
		j := i + 1
		for ; j < len(args) && !strings.HasPrefix(args[j], "-"); j++ {
			out = append(out, name+"="+args[j])
		}
		if i+1 == j {
			return nil, fmt.Errorf("%s needs at least one value", name)
		}
		i = j - 1
	}
	return out, nil
}

func parseOptions(args []string, dir string, w io.Writer) (options, error) {
	opts := options{dir: dir, output: "jobs", batch: 1000}
	if len(args) == 0 || contains(args[0], "--help", "-h", "help") {
		fmt.Fprint(w, help)
		if len(args) == 0 {
			return opts, fmt.Errorf("command required")
		}
		return opts, flag.ErrHelp
	}
	opts.mode, args = args[0], args[1:]
	fs := flag.NewFlagSet(opts.mode, flag.ContinueOnError)
	fs.SetOutput(w)
	list := func(dest *[]string) func(string) error {
		return func(v string) error {
			if strings.TrimSpace(v) == "" {
				return fmt.Errorf("empty value")
			}
			*dest = append(*dest, v)
			return nil
		}
	}
	profile := filepath.Join(dir, "candidate_profile.yaml")
	timing := filepath.Join(dir, "freshness.yaml")
	var disablePreferences, disableTiming bool
	if contains(opts.mode, "dashboard", "student", "search") {
		fs.BoolVar(&opts.dry, "dry-run", false, "show plan without network access or writes")
		fs.Func("locations", "locations to search", list(&opts.locations))
		fs.Func("max-jobs", "maximum retained per company or site and location", func(raw string) error {
			opts.maxJobs = number(raw)
			if opts.maxJobs < 1 {
				return errors.New("must be at least one")
			}
			return nil
		})
	}
	if contains(opts.mode, "student", "dashboard", "retention") {
		fs.StringVar(&opts.timingPath, "freshness-config", timing, "freshness and retention YAML")
		fs.Func("as-of", "ISO timestamp with offset", func(v string) error {
			var err error
			opts.asOf, err = referenceTime(v)
			return err
		})
	}
	switch opts.mode {
	case "linkedin":
		err := opts.parseLinkedIn(fs, args)
		return opts, err
	case "search":
		if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
			opts.keywords, args = args[0], args[1:]
		}
		opts.maxJobs = 3
		fs.StringVar(&opts.jobType, "job-type", "full-time", "full-time, part-time, contract, internship or any")
		fs.StringVar(&opts.experience, "experience", "mid-level", "entry, mid-level, senior or any")
		fs.StringVar(&opts.output, "output-dir", "jobs", "directory for company artifacts")
		fs.Func("scrapers", "linkedin and/or company_careers", list(&opts.scrapers))
		for short, long := range map[string]string{"l": "locations", "m": "max-jobs", "e": "experience", "t": "job-type", "o": "output-dir"} {
			fs.Var(fs.Lookup(long).Value, short, "alias for --"+long)
		}
	case "dashboard", "student":
		fs.StringVar(&opts.profilePath, "candidate-profile", profile, "candidate profile YAML")
		fs.BoolVar(&disablePreferences, "no-candidate-profile", false, "disable candidate preferences")
		fs.BoolVar(&disableTiming, "no-freshness", false, "disable freshness")
		fs.BoolVar(&opts.includeNewGrad, "include-new-grad", false, "deprecated, new graduates remain excluded")
		if opts.mode == "dashboard" {
			fs.BoolVar(&opts.audit, "audit", false, "live scan and local artifacts with all stores disabled")
			fs.BoolVar(&opts.skipSheets, "skip-sheets", false, "synchronize without publishing Sheets")
			fs.BoolVar(&opts.durable, "durable-sync", false, "seal the private synchronization plan before staging")
			fs.BoolVar(&opts.public, "public", false, "emit bounded CI events only")
			fs.Func("resume-sync", "sealed scan UUID to replay without acquisition", func(s string) error {
				opts.resume = strings.ToLower(s)
				if !scanIDPattern.MatchString(opts.resume) {
					return errors.New("expected a scan UUID")
				}
				return nil
			})
		} else {
			opts.skipSheets = true
		}
	case "preflight", "validate":
		opts.profilePath, opts.timingPath = profile, timing
	case "retention":
		fs.IntVar(&opts.batch, "batch-size", 1000, "maximum entries per category, 1 to 5000")
	default:
		return opts, fmt.Errorf("unknown command, see ping --help")
	}
	flat, err := multiArgs(args)
	if err != nil {
		return opts, err
	}
	if err := fs.Parse(flat); err != nil {
		return opts, err
	}
	if fs.NArg() > 0 {
		return opts, errors.New("unexpected argument")
	}
	if opts.mode == "search" {
		if len(opts.locations) == 0 {
			opts.locations = []string{"Remote"}
		}
		if len(opts.scrapers) == 0 {
			opts.scrapers = []string{"linkedin"}
		}
		if strings.TrimSpace(opts.keywords) == "" || !contains(opts.jobType, "full-time", "part-time", "contract", "internship", "any") || !contains(opts.experience, "entry", "mid-level", "senior", "any") || opts.output == "" {
			return opts, errors.New("invalid search settings")
		}
		for _, s := range opts.scrapers {
			if !contains(s, "company_careers", "linkedin") {
				return opts, errors.New("unsupported scraper")
			}
		}
		opts.scrapers = unique(opts.scrapers...)
		opts.maxJobs = max(1, opts.maxJobs/len(opts.scrapers))
		opts.link = linkedinSettings{pages: 1 + (opts.maxJobs-1)/25, headless: true, browser: "chromium", timeout: 20}
	} else {
		if len(opts.locations) == 0 {
			opts.locations = []string{"Canada", "United States", "Remote"}
		}
		opts.keywords = `"` + strings.Join(studentQueries, `" OR "`) + `"`
		opts.scrapers = []string{"company_careers"}
	}
	if disablePreferences {
		opts.profilePath = ""
	}
	if disableTiming {
		opts.timingPath = ""
	}
	if opts.batch < 1 || opts.batch > 5000 {
		return opts, errors.New("batch size must be 1 to 5000")
	}
	if opts.resume != "" && (opts.durable || !opts.asOf.IsZero()) || (opts.resume != "" || opts.durable) && (opts.dry || opts.audit) {
		return opts, errors.New("recovery requires persistence, a single recovery mode and the original observation time")
	}
	return opts, nil
}

// Run is the command boundary. Child process and provider output never goes
// through the public event writer.
func Run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	return runCommand(ctx, args, "config", stdout, stderr)
}
func runCommand(ctx context.Context, args []string, dir string, stdout, stderr io.Writer) int {
	opts, err := parseOptions(args, dir, stderr)
	if errors.Is(err, flag.ErrHelp) {
		return 0
	}
	if err != nil {
		fmt.Fprintln(stderr, "Ping:", err)
		return 2
	}
	p := pipeline{options: opts, started: time.Now(), outputWriter: stdout, diagnostic: stderr}
	if opts.public {
		p.events.stream = stdout
		p.outputWriter = io.Discard
	}
	if err = p.run(ctx); err != nil {
		if opts.public {
			fmt.Fprintln(stderr, "Ping command failed. See the last stage event.")
		} else {
			fmt.Fprintln(stderr, "Ping:", err)
		}
		return 1
	}
	return 0
}

func (o options) recoveryIdentity() (Object, error) {
	revision := os.Getenv("GITHUB_SHA")
	if !re("^[a-f0-9]{40}$").MatchString(revision) {
		return nil, fmt.Errorf("exact GITHUB_SHA required for recovery")
	}
	if o.durable && !re("^[0-9]{1,20}$").MatchString(os.Getenv("GITHUB_RUN_ID")) {
		return nil, fmt.Errorf("workflow run ID required for durable sync")
	}
	paths := map[string]string{"candidate_profile": o.profilePath, "freshness_config": o.timingPath}
	for _, file := range []string{"target_companies.yaml", "company_careers_reliability_repairs_v1.yaml", "company_parent_source_mappings.yaml", "company_industries.yaml"} {
		paths[file] = filepath.Join(o.dir, file)
	}
	hashes := Object{}
	for name, path := range paths {
		if path == "" {
			continue
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		hashes[name] = digest(string(b))
	}
	var sheetID, limit any
	if !o.skipSheets {
		sheetID = digest(os.Getenv("GOOGLE_SHEET_ID"))
	}
	if o.maxJobs > 0 {
		limit = o.maxJobs
	}
	env := func(k string) any {
		if v, ok := os.LookupEnv(k); ok {
			return v
		}
		return nil
	}
	flags := Object{}
	for _, key := range []string{"PING_WORKDAY_ADAPTIVE_SCHEDULER", "PING_WORKDAY_RECOVERY_IDENTITY_GATE"} {
		flags[key] = env(key)
	}
	return Object{"revision": revision, "config_sha256": hashes, "candidate_profile": o.profilePath != "", "freshness": o.timingPath != "",
		"locations": o.locations, "include_new_grad": o.includeNewGrad, "max_jobs": limit, "skip_sheets": o.skipSheets,
		"new_job_window_days": env("NEW_JOB_WINDOW_DAYS"), "workday_flags": flags, "sheet_sha256": sheetID}, nil
}

func (p *pipeline) printJSON(value any) error {
	return json.NewEncoder(p.outputWriter).Encode(value)
}
