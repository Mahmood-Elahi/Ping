package ping

import (
	"context"
	"errors"
	"time"
)

// The local store owns a separate worker, with one SQLite connection for
// the command. Dashboard and dry-run paths never open this worker.
type localJobs struct{ *Worker }

func openJobs(ctx context.Context, path string) (*localJobs, error) {
	w := reviewer()
	if _, err := w.evaluate(ctx, "local_open", Object{"path": path}); err != nil {
		w.Close()
		return nil, err
	}
	return &localJobs{w}, nil
}

func (j Job) localRow(now time.Time) Object {
	fields := j.fields()
	return Object{"job_id": j.ID, "source_url": j.URL, "source": first(j.Source, "company_careers"),
		"scraped_at": now.Format(time.DateTime), "job_title": j.Title, "company_name": j.Company,
		"job_description": null(j.Description), "job_location": j.Location, "date_posted": j.Updated,
		"job_insights": compact(Object{"departments": fields["departments"], "offices": fields["offices"],
			"company_careers_job_id": j.ID, "child_brands": fields["child_brands"], "raw_metadata": fields["raw_metadata"]}),
		"apply_info": Object{"apply_url": j.URL}}
}

func (db *localJobs) exists(ctx context.Context, link string) (bool, error) {
	data, err := db.evaluate(ctx, "local_exists", Object{"url": link})
	if err != nil {
		return false, err
	}
	exists, ok := data["exists"].(bool)
	if !ok {
		return false, errProtocol
	}
	return exists, nil
}

func (db *localJobs) save(ctx context.Context, m Object) (bool, error) {
	result, err := db.evaluate(ctx, "local_save", Object{"row": m, "now": time.Now().Format("2006-01-02T15:04:05.000000")})
	if err != nil {
		return false, err
	}
	added, ok := result["added"].(bool)
	if !ok {
		return false, errors.New("local job write failed")
	}
	return added, nil
}

func (db *localJobs) stats(ctx context.Context) (Object, error) {
	return db.evaluate(ctx, "local_stats", Object{})
}
