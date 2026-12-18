package ping

import (
	"net/http"
	"reflect"
	"strings"
	"testing"
)

func TestSFProfiles(t *testing.T) {
	targets, e := Registry("../../config", true, true)
	if e != nil {
		t.Fatal(e)
	}
	modes := map[string]int{}
	for _, target := range targets {
		if target.Family() != "sap_successfactors" {
			continue
		}
		p, e := target.sfProfile()
		if e != nil {
			t.Errorf("%s: %v", target.Name, e)
			continue
		}
		modes[p.mode]++
		if p.mode != "baseline" {
			changed := target
			changed.IdentityRegex += "."
			s := newScan(t.Context(), changed, roundTrip(func(r *http.Request) (*http.Response, error) {
				t.Fatalf("request for changed profile %s", target.Name)
				return nil, nil
			}), nil)
			s.collect(successFactors)
			if s.Health != identityFailure || s.Authoritative() {
				t.Error(target.Name, s.Health)
			}
			changed = target
			changed.MaxPages = 1
			if _, e := changed.sfProfile(); e != nil {
				t.Errorf("operational tuning changed %s", target.Name)
			}
		}
	}
	if !reflect.DeepEqual(modes, map[string]int{"baseline": 22, "table": 13, "reviewed": 9}) {
		t.Errorf("profile distribution %v", modes)
	}
}
func TestSFContinuation(t *testing.T) {
	p := sfProfile{mode: "table", search: aeconSearch}
	q := "?q=&sortColumn=referencedate&sortDirection=desc&startrow=25&searchby=location&d=10"
	if _, e := p.destination(p.search+q, 25); e != nil {
		t.Fatal(e)
	}
	for _, bad := range []string{q + "&startrow=25", q + "&locationsearch=Canada", strings.Replace(q, "10", "11", 1), q + "&locale=en_US", "https://jobs.example.com/search/" + q, q + "#frag"} {
		if _, e := p.destination(absolute(p.search, bad), 25); e == nil {
			t.Errorf("accepted %s", bad)
		}
	}
}
func TestSFLocation(t *testing.T) {
	for _, v := range []string{"CA-000", "opaque", "3, 4", "[Calgary]", "https://example.org"} {
		if locs, e := sfLocations(Object{"primLocation": v}); len(locs) > 0 || e != nil {
			t.Error(v, locs, e)
		}
	}
	for _, v := range []Object{{"primLocation": []any{}}, {"jobLocationShort": "NY"}, {"location": []any{Object{"value": 12}}}} {
		if _, e := sfLocations(v); e == nil {
			t.Error(v)
		}
	}
	for _, v := range []string{"Dorval, Québec, Canada", "British Columbia", "Remote", "USA"} {
		if locs, e := sfLocations(Object{"primLocation": v}); !reflect.DeepEqual(locs, []string{v}) || e != nil {
			t.Error(v, locs, e)
		}
	}
}
