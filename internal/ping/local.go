package ping

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "github.com/ncruces/go-sqlite3/driver"
)

// Search and student use the original desktop jobs table.
// Dashboard publication never opens it.
type localJobs struct{ *sql.DB }

func openJobs(ctx context.Context, path string) (*localJobs, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite3", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	for _, statement := range []string{"PRAGMA busy_timeout=5000", "PRAGMA journal_mode=WAL", `CREATE TABLE IF NOT EXISTS jobs (
        id INTEGER PRIMARY KEY AUTOINCREMENT, source_url TEXT, source TEXT, scraped_at TEXT,
        job_title TEXT NOT NULL, company_name TEXT NOT NULL, job_description TEXT, job_location TEXT,
        date_posted TEXT, job_insights TEXT, easy_apply BOOLEAN, apply_info TEXT, company_info TEXT,
        hiring_team TEXT, related_jobs TEXT, created_at TEXT DEFAULT CURRENT_TIMESTAMP,
        UNIQUE(source_url, job_title, company_name))`} {
		if _, err = db.ExecContext(ctx, statement); err != nil {
			db.Close()
			return nil, err
		}
	}
	return &localJobs{db}, nil
}

func (j Job) localRow(now time.Time) Object {
	fields := j.fields()
	return Object{"job_id": j.ID, "source_url": j.URL, "source": first(j.Source, "company_careers"),
		"scraped_at": now.Format(time.DateTime), "job_title": j.Title, "company_name": j.Company,
		"job_description": null(j.Description), "job_location": j.Location, "date_posted": j.Updated,
		"job_insights": Object{"departments": fields["departments"], "offices": fields["offices"],
			"company_careers_job_id": j.ID, "child_brands": fields["child_brands"], "raw_metadata": fields["raw_metadata"]},
		"apply_info": Object{"apply_url": j.URL}}
}

func (db *localJobs) exists(ctx context.Context, link string) (bool, error) {
	var found bool
	err := db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM jobs WHERE source_url=?)", link).Scan(&found)
	return found, err
}

func localValue(m Object, fallback any, keys ...string) any {
	for _, k := range keys {
		v := m[k]
		switch x := v.(type) {
		case nil:
			continue
		case []any:
			if len(x) == 0 {
				continue
			}
		case []string:
			if len(x) == 0 {
				continue
			}
		case Object:
			if len(x) == 0 {
				continue
			}
		}
		if v != "" && v != false {
			return v
		}
	}
	return fallback
}
func localJSON(v any) any {
	if v == nil {
		return nil
	}
	if s, ok := v.(string); ok {
		return s
	}
	return compact(v)
}

func (db *localJobs) save(ctx context.Context, m Object) (bool, error) {
	title := field(m, "job_title", "title", "position_title")
	company := field(m, "company_name", "company", "company_title")
	if title == "" || company == "" {
		return false, fmt.Errorf("job title and company are required")
	}
	link := field(m, "source_url", "url", "job_url", "link")
	description := stringList(localValue(m, nil, "job_responsibilities", "job_description", "about_job", "description"))
	switch req := localValue(m, nil, "job_requirements", "requirements").(type) {
	case string:
		description = append(description, "Requirements: "+req)
	case []any, []string:
		description = append(append(description, "Requirements:"), stringList(req)...)
	}
	apply := Object{"contact_person": m["contact_person"], "contact_email": m["contact_email_or_linkedin"], "salary_info": m["salary_info"]}
	info := Object{"website": m["company_website"]}
	// One statement avoids a gap between duplicate detection and insertion.
	query := `INSERT OR IGNORE INTO jobs(
        source_url,source,scraped_at,job_title,company_name,job_description,job_location,date_posted,
        job_insights,easy_apply,apply_info,company_info,hiring_team,related_jobs)
        SELECT ?,?,?,?,?,?,?,?,?,?,?,?,?,? WHERE NOT EXISTS (SELECT 1 FROM jobs WHERE
        (?1 IS NOT NULL AND source_url=?1) OR (?1 IS NULL AND job_title=?4 AND company_name=?5))`
	args := []any{null(link), first(field(m, "source"), "linkedin"), first(field(m, "scraped_at"), time.Now().Format("2006-01-02T15:04:05.000000")),
		title, company, null(strings.Join(description, "\n")), null(field(m, "job_location", "location", "work_location")),
		null(field(m, "date_posted", "posted_date", "posting_date", "date")), localJSON(localValue(m, nil, "job_insights", "skills_required")),
		m["easy_apply"], localJSON(localValue(m, apply, "apply_info")), localJSON(localValue(m, info, "company_info", "about_company")), localJSON(m["hiring_team"]), localJSON(m["related_jobs"])}
	for attempt := 1; ; attempt++ {
		result, err := db.ExecContext(ctx, query, args...)
		if err == nil {
			rows, err := result.RowsAffected()
			return rows == 1, err
		}
		if attempt == 3 {
			return false, err
		}
		if err := delay(ctx, time.Duration(attempt)*500*time.Millisecond); err != nil {
			return false, err
		}
	}
}

func (db *localJobs) stats(ctx context.Context) (Object, error) {
	var count int
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM jobs").Scan(&count); err != nil {
		return nil, err
	}
	out := Object{"total_jobs": count}
	for _, spec := range []struct{ name, key, query string }{
		{"top_companies", "company", "SELECT company_name,count(*) FROM jobs GROUP BY company_name ORDER BY count(*) DESC LIMIT 10"},
		{"by_source", "source", "SELECT source,count(*) FROM jobs GROUP BY source"},
	} {
		rows, err := db.QueryContext(ctx, spec.query)
		if err != nil {
			return nil, err
		}
		items := []Object{}
		for rows.Next() {
			var label sql.NullString
			if err := rows.Scan(&label, &count); err != nil {
				rows.Close()
				return nil, err
			}
			items = append(items, Object{spec.key: label.String, "count": count})
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
		out[spec.name] = items
	}
	return out, nil
}
