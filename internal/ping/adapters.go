package ping

var adapters = map[string]adapter{
	"workday": workday,
	"ashby":   ashby, "greenhouse": greenhouse, "lever": lever, "smartrecruiters": smartRecruiters,
}

func (s *scan) collect(fn adapter) {
	p := s.Target.Family()
	restart := contains(p, "greenhouse", "workday", "adp", "smartrecruiters", "sap_successfactors", "dayforce", "eightfold", "phenom", "static_html", "browser_rendered_html", "icims", "avature", "oracle_recruiting", "public_json", "mcloud_cws", "beesite", "talentbrew", "apple")
	partial := contains(p, "lever", "cornerstone_csod")
	s.run(fn, restart, partial)
}
