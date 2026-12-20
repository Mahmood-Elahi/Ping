package ping

// Only ask for hints when a provider has to choose which records to fetch.
func (s *scan) priorities(jobs []Job) error {
	w := s.review
	if w == nil {
		w = reviewer()
		defer w.Close()
	}
	_, err := w.batches(s.ctx, "priority", Object{}, len(jobs), func(i int) any {
		j := jobs[i]
		return Object{"title": j.Title, "location": j.Location, "raw_metadata": j.Raw}
	}, func(i int, value any) error {
		group := integer(value)
		if group < 0 || group > 6 {
			return errProtocol
		}
		jobs[i].priority = group
		return nil
	})
	s.reviewErr = err
	return err
}

// Only compact priority groups and normalized brand keys cross this
// boundary. Go enforces the provider limit and resolves exact records.
func (s *scan) selectJobs(jobs []Job, limit int, attr string) ([]Job, error) {
	if len(jobs) <= limit {
		return jobs, nil
	}
	w := s.review
	if w == nil {
		w = reviewer()
		defer w.Close()
	}
	rows := make([]Object, len(jobs))
	for i, j := range jobs {
		row := Object{"priority": j.priority}
		if attr != "" {
			var brands []string
			for _, v := range itemsOf(at(j.Raw, attr)) {
				brands = append(brands, fold(str(v)))
			}
			row["brands"] = brands
		}
		rows[i] = row
	}
	data, err := w.evaluate(s.ctx, "select", Object{"rows": rows, "limit": limit})
	if err != nil {
		s.reviewErr = err
		return nil, err
	}
	chosen, err := ordered(jobs, array(data["indices"]), limit)
	s.reviewErr = err
	return chosen, err
}
