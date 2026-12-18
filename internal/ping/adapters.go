package ping

var adapters = map[string]adapter{
	"browser_rendered_html": browserHTML,
	"static_html":           staticHTML,
	"sap_successfactors":    successFactors,
	"talentbrew":            talentBrew,
	"icims":                 portal, "avature": portal,
	"phenom":     phenom,
	"deel":       deel,
	"peoplesoft": peoplesoft, "paycor": paycor,
	"exalead": exalead, "jobvite": jobvite, "teamtailor": teamtailor,
	"javascript_embedded_data": embeddedData,
	"public_json":              publicJSON,
	"source_xml":               sourceXML,
	"first_party_json":         bytedance, "hawksearch_v2": hawksearch,
	"shopify": shopify,
	"meta":    meta,
	"amazon":  amazon, "google": google, "ibm_search": ibmSearch,
	"atlassian": atlassian, "uber": uber,
	"dayforce": dayforce,
	"adp":      adp,
	"beesite":  beesite, "ukg_pro": ukg, "mcloud_cws": mcloud, "cornerstone_csod": csod,
	"bamboohr": bamboo, "clearcompany": clearCompany, "hibob": hibob, "startdate": startDate,
	"apple": apple, "oracle_recruiting": oracle, "eightfold": eightfold,
	"workday": workday,
	"ashby":   ashby, "greenhouse": greenhouse, "lever": lever, "smartrecruiters": smartRecruiters,
}

func (s *scan) collect(fn adapter) {
	p := s.Target.Family()
	restart := contains(p, "first_party_json", "uber", "greenhouse", "workday", "adp", "smartrecruiters", "sap_successfactors", "dayforce", "eightfold", "phenom", "static_html", "browser_rendered_html", "icims", "avature", "oracle_recruiting", "public_json", "mcloud_cws", "beesite", "talentbrew", "apple")
	partial := contains(p, "lever", "cornerstone_csod", "adp", "dayforce", "sap_successfactors", "browser_rendered_html")
	s.run(fn, restart, partial)
}
