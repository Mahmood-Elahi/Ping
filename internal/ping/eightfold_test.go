package ping

import (
	"fmt"
	"net/http"
	"os"
	"testing"
)

func TestPCSxTerminal(t *testing.T) {
	raw, err := os.ReadFile("../../tests/fixtures/eightfold_terminal_v1.json")
	var examples Object
	if err != nil || !decode(string(raw), &examples) {
		t.Fatal("missing terminal fixtures")
	}
	for _, mode := range []string{"stable", "drift", "repeated", "retry", "limit", "missing"} {
		t.Run(mode, func(t *testing.T) {
			a := Target{Platform: "eightfold", Name: "Infineon Technologies", EndpointVariant: "pcsx", OrganizationID: "example.test", EndpointURL: "https://apply.test/api/pcsx/search", CareersURL: "https://apply.test/careers", MaxPages: 2}
			a.defaults(false)
			calls := 0
			s := newScan(t.Context(), a, roundTrip(func(r *http.Request) (*http.Response, error) {
				calls++
				offset := number(r.URL.Query().Get("start"))
				n := 3
				switch mode {
				case "drift", "repeated":
					n = 11
					if offset > 0 && (calls == 2 || mode == "repeated") {
						n = 12
					}
				case "retry":
					if calls%2 == 1 {
						return reply(r, 503, ""), nil
					}
					n = 11
				case "limit":
					n = 10001
				case "missing":
					return reply(r, 200, `{"status":200,"data":{"positions":[]}}`), nil
				}
				rows := []Object{}
				for i := range min(n-offset, 10) {
					rows = append(rows, Object{"name": "Engineer", "positionUrl": fmt.Sprintf("/careers/job/%d", offset+i+1)})
				}
				return reply(r, 200, compact(Object{"status": 200, "data": Object{"count": n, "positions": rows}})), nil
			}), nil)
			s.wait = instant
			s.collect(eightfold)
			if s.Authoritative() != contains(mode, "stable", "drift", "retry") {
				t.Fatal(s.Health, s.Stop)
			}
			switch mode {
			case "stable":
				s.Matches = s.Jobs[:2]
				got := s.eightfoldEvent()
				got["v"], got["type"] = 1, "eightfold_terminal"
				if integer(at(got, "initial.expansion.projected_pages")) != 1 {
					t.Fatal("projection")
				}
				delete(obj(got["initial"]), "expansion") // Fixture predates the additive expansion field.
				if compact(got) != compact(at(examples, "examples.stable_small_reported_inventory")) {
					t.Fatal(compact(got))
				}
			case "drift", "repeated":
				if s.Restarts != 1 || calls != 4 || integer(at(s.pcsx[1], "budget.shared_pages_at_start")) != 998 || s.pcsx[0]["mutated"] != true || s.pcsx[1]["mutated"] != (mode == "repeated") {
					t.Fatal(s.pcsx)
				}
			case "retry":
				if calls != 4 || s.PagesRequested != 2 {
					t.Fatal(s.pcsx)
				}
			case "limit":
				if calls != 2 || len(s.Jobs) != 20 || !s.Limited {
					t.Fatal(s.pcsx)
				}
			case "missing":
				if s.pcsx[0]["interrupted_stage"] != "response_validation" || s.State != "failed" {
					t.Fatal(s.pcsx)
				}
			}
		})
	}
}
