// Command ci-report projects private CI events onto a small, independently
// validated vocabulary. Never echo malformed input or arbitrary messages.
package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/Mahmood-Elahi/Ping/internal/ping"
)

type event struct {
	V                                   int
	Type, Name, Stage, Status, Coverage string
	Restarted                           bool
	Authority                           bool `json:"absence_authority"`
	Fetched                             int  `json:"jobs_fetched"`
	Retained                            int  `json:"jobs_retained"`
	Ranked                              int  `json:"final_ranked_jobs"`
	Authoritative                       int  `json:"authoritative_sources"`
	Configured                          int  `json:"configured_sources"`
	Evidence                            struct{ Adapter, Stage, Detail string }
}

func oneOf(s, options string) bool { return slices.Contains(strings.Fields(options), s) }

func render(in io.Reader, w io.Writer, companies map[string]string) error {
	scan := bufio.NewScanner(io.LimitReader(in, 2048*4096+1))
	scan.Buffer(make([]byte, 4096), 4096)
	n := 0
	for scan.Scan() {
		n++
		var e event
		if n > 2048 || json.Unmarshal(scan.Bytes(), &e) != nil || e.V != 1 {
			return fmt.Errorf("invalid report")
		}
		for _, v := range []int{e.Fetched, e.Retained, e.Ranked, e.Authoritative, e.Configured} {
			if v < 0 || v > 20000000 {
				return fmt.Errorf("invalid count")
			}
		}
		switch e.Type {
		case "stage":
			if oneOf(e.Stage, "configuration google_sheets_initialization supabase_initialization journal_check journal_freeze lifecycle_state_retrieval company_scanning job_ranking supabase_synchronization source_health_persistence dashboard_data_retrieval google_sheets_publication publication_status_persistence") && oneOf(e.Status, "started succeeded failed skipped") {
				fmt.Fprintln(w, "Ping report: Stage", e.Stage, e.Status)
			}
		case "company", "source_failure", "eightfold_terminal":
			family, ok := companies[e.Name]
			if !ok || strings.Contains(e.Name, "::") || strings.Contains(e.Name, "##[") || strings.ContainsAny(e.Name, "\r\n") {
				continue
			}
			if e.Type == "eightfold_terminal" && family == "eightfold" && oneOf(e.Coverage, "complete incomplete failed") && (!e.Authority || e.Coverage == "complete") {
				fmt.Fprintf(w, "Ping report: Eightfold terminal %q %s restarted=%t absence=%t\n", e.Name, e.Coverage, e.Restarted, e.Authority)
			}
			if e.Type == "company" && oneOf(e.Status, "complete incomplete failed") && e.Retained <= e.Fetched {
				fmt.Fprintf(w, "Ping report: Company %q %s fetched=%d retained=%d\n", e.Name, e.Status, e.Fetched, e.Retained)
			}
			f := e.Evidence
			if e.Type == "source_failure" && family == f.Adapter && oneOf(f.Stage, "identity listing detail navigation pagination normalization reconciliation admission unknown") && oneOf(f.Detail, "missing_location missing_apply missing_identity collection_mutation repeated_window inventory_mismatch invalid_response missing_terminal safety_limit http_failure transport_failure admission other") {
				fmt.Fprintf(w, "Ping report: Source failure %q %s %s %s\n", e.Name, f.Adapter, f.Stage, f.Detail)
			}
		case "ranking_summary":
			fmt.Fprintln(w, "Ping report: Ranked jobs", e.Ranked)
		case "authoritative_coverage":
			if e.Authoritative <= e.Configured {
				fmt.Fprintf(w, "Ping report: Authoritative sources %d/%d\n", e.Authoritative, e.Configured)
			}
		}
	}
	if n == 0 || scan.Err() != nil {
		return fmt.Errorf("missing or oversized report")
	}
	return nil
}

func main() {
	targets, err := ping.Registry("config", true, true)
	companies := map[string]string{}
	for _, t := range targets {
		companies[t.Name] = t.Family()
	}
	if err != nil || render(os.Stdin, os.Stdout, companies) != nil {
		fmt.Fprintln(os.Stderr, "CI report incomplete")
		os.Exit(1)
	}
}
