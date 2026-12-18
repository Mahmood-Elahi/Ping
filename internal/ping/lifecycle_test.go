package ping

import (
	"encoding/json"
	"fmt"
	"slices"
	"testing"
	"time"
)

func assertJSON(t *testing.T, name string, got, want any) {
	t.Helper()
	var normalized any
	if err := json.Unmarshal([]byte(compact(got)), &normalized); err != nil {
		t.Fatal(err)
	}
	var visit func(string, any, any)
	visit = func(p string, g, w any) {
		t.Helper()
		switch x := g.(type) {
		case Object:
			if y := obj(w); y != nil {
				for k, v := range x {
					if a, ok := y[k]; ok {
						visit(p+"."+k, v, a)
					} else {
						t.Errorf("%s.%s unexpected %.150s", p, k, compact(v))
					}
				}
				for k, v := range y {
					if _, ok := x[k]; !ok {
						t.Errorf("%s.%s missing %.150s", p, k, compact(v))
					}
				}
				return
			}
		case []any:
			if y := array(w); y != nil && len(x) == len(y) {
				for i, v := range x {
					visit(fmt.Sprintf("%s[%d]", p, i), v, y[i])
				}
				return
			}
		default:
			if g == w {
				return
			}
		}
		t.Errorf("%s got %.160s want %.160s", p, compact(g), compact(w))
	}
	visit(name, normalized, want)
}

func TestLifecycle(t *testing.T) {
	base := testTiming(t)
	for i, c := range examples[struct {
		Jobs                 []Object
		Previous             State
		Now                  time.Time
		Config               *Timing
		Companies, Protected []string
		Scopes               [][2]string
		Basis, Origin        string
		Want                 Object
	}](t, "lifecycle") {
		cfg := base
		if c.Config != nil {
			cfg = *c.Config
		}
		proof := absenceEvidence{map[string]bool{}, map[string]bool{}}
		for _, company := range c.Companies {
			c.Scopes = append(c.Scopes, [2]string{company, "default"})
		}
		for _, scope := range c.Scopes {
			k, err := scopeKey(scope[0], scope[1])
			if err != nil {
				t.Fatal(err)
			}
			proof.complete[k] = true
		}
		for _, k := range c.Protected {
			proof.protected[k] = true
		}
		before := compact(c.Previous)
		r, err := cfg.reconcile(c.Jobs, c.Previous, proof, c.Now, c.Basis)
		if err != nil {
			t.Errorf("%d %s: %v", i, c.Origin, err)
			continue
		}
		if before != compact(c.Previous) {
			t.Errorf("%d mutated prior state", i)
		}
		assertJSON(t, fmt.Sprint(i, " ", c.Origin), r, c.Want)
	}
}
func TestRejectConflictingOwners(t *testing.T) {
	c := testTiming(t)
	makeRow := func(id, title, scope string) Object {
		return Object{"job_id": id, "source": "platform:tenant", "source_scope": scope, "title": title, "company": "Acme"}
	}
	jobs := []Object{makeRow("42", "First", "default"), makeRow("42", "Second", "default")}
	check := func() {
		t.Helper()
		if _, err := c.reconcile(jobs, emptyState(), absenceEvidence{}, time.Unix(1, 0), ""); err == nil {
			t.Fatal("accepted conflicting identity")
		}
	}
	check()
	for _, row := range jobs {
		row["cross_source_equivalence"] = Object{"kind": "shared_requisition_id", "value": "abc"}
	}
	jobs[1]["job_id"] = "43"
	check()
	jobs[1]["source_scope"] = "Jobs:New"
	check()
	jobs[1]["source_scope"] = "board:new"
	got, err := c.reconcile(slices.Clone(jobs), emptyState(), absenceEvidence{}, time.Unix(1, 0), "")
	if err != nil || len(got.State.Jobs) != 1 {
		t.Fatal(got, err)
	}
}
