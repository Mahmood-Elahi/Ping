package ping

// Target is the effective configuration for one independent recruiting scope.
type Target struct {
	Name                         string              `yaml:"name" json:"name"`
	Platform                     string              `yaml:"platform" json:"platform"`
	SourceScope                  string              `yaml:"source_scope" json:"source_scope"`
	InventoryAuthority           string              `yaml:"inventory_authority" json:"inventory_authority"`
	Slug                         string              `yaml:"slug" json:"slug"`
	Tenant                       string              `yaml:"tenant" json:"tenant"`
	WDSubdomain                  string              `yaml:"wd_subdomain" json:"wd_subdomain"`
	SiteID                       string              `yaml:"site_id" json:"site_id"`
	SiteIDs                      []string            `yaml:"site_ids" json:"site_ids"`
	AppliedFacets                map[string][]string `yaml:"applied_facets" json:"applied_facets"`
	WorkdayIdentity              map[string]string   `yaml:"workday_identity" json:"workday_identity"`
	WorkdayRequestBudget         int                 `yaml:"workday_request_budget" json:"workday_request_budget"`
	WorkdayMaxPartitionDepth     int                 `yaml:"workday_max_partition_depth" json:"workday_max_partition_depth"`
	WorkdayMaxPartitions         int                 `yaml:"workday_max_partitions" json:"workday_max_partitions"`
	WorkdayMaxJobs               int                 `yaml:"workday_max_jobs" json:"workday_max_jobs"`
	DayforceIdentity             map[string]string   `yaml:"dayforce_identity" json:"dayforce_identity"`
	ProtocolRequestBudget        int                 `yaml:"protocol_request_budget" json:"protocol_request_budget"`
	CareersURL                   string              `yaml:"careers_url" json:"careers_url"`
	SearchURL                    string              `yaml:"search_url" json:"search_url"`
	EndpointVariant              string              `yaml:"endpoint_variant" json:"endpoint_variant"`
	EndpointURL                  string              `yaml:"endpoint_url" json:"endpoint_url"`
	ListingURL                   string              `yaml:"listing_url" json:"listing_url"`
	PaginationURLTemplate        string              `yaml:"pagination_url_template" json:"pagination_url_template"`
	ListingSelector              string              `yaml:"listing_selector" json:"listing_selector"`
	JobCardSelector              string              `yaml:"job_card_selector" json:"job_card_selector"`
	TitleSelector                string              `yaml:"title_selector" json:"title_selector"`
	LocationSelector             string              `yaml:"location_selector" json:"location_selector"`
	FixedLocation                string              `yaml:"fixed_location" json:"fixed_location"`
	DetailLinkSelector           string              `yaml:"detail_link_selector" json:"detail_link_selector"`
	ExternalIDAttribute          string              `yaml:"external_id_attribute" json:"external_id_attribute"`
	ExternalIDSelector           string              `yaml:"external_id_selector" json:"external_id_selector"`
	ExternalIDRegex              string              `yaml:"external_id_regex" json:"external_id_regex"`
	DateSelector                 string              `yaml:"date_selector" json:"date_selector"`
	DepartmentSelector           string              `yaml:"department_selector" json:"department_selector"`
	NextPageSelector             string              `yaml:"next_page_selector" json:"next_page_selector"`
	EmptySelector                string              `yaml:"empty_selector" json:"empty_selector"`
	AllowURLIDFallback           bool                `yaml:"allow_url_id_fallback" json:"allow_url_id_fallback"`
	AllowStructuralLinklessCards bool                `yaml:"allow_structural_linkless_cards" json:"allow_structural_linkless_cards"`
	SinglePageCollection         bool                `yaml:"single_page_collection" json:"single_page_collection"`
	BrowserWaitSelector          string              `yaml:"browser_wait_selector" json:"browser_wait_selector"`
	BrowserScrollSteps           int                 `yaml:"browser_scroll_steps" json:"browser_scroll_steps"`
	BrowserStaticVariant         string              `yaml:"browser_static_variant" json:"browser_static_variant"`
	BrowserIdentitySelector      string              `yaml:"browser_identity_selector" json:"browser_identity_selector"`
	BrowserIdentityRegex         string              `yaml:"browser_identity_regex" json:"browser_identity_regex"`
	IdentityRegex                string              `yaml:"identity_regex" json:"identity_regex"`
	ListingIdentityRegex         string              `yaml:"listing_identity_regex" json:"listing_identity_regex"`
	ListingTotalRegex            string              `yaml:"listing_total_regex" json:"listing_total_regex"`
	JobAttributionRegex          string              `yaml:"job_attribution_regex" json:"job_attribution_regex"`
	JobAttributionExcludeRegex   string              `yaml:"job_attribution_exclude_regex" json:"job_attribution_exclude_regex"`
	EmbeddedScriptSelector       string              `yaml:"embedded_script_selector" json:"embedded_script_selector"`
	EmbeddedJSONPath             string              `yaml:"embedded_json_path" json:"embedded_json_path"`
	ReferenceURLAttribute        string              `yaml:"reference_url_attribute" json:"reference_url_attribute"`
	IDField                      string              `yaml:"id_field" json:"id_field"`
	TitleField                   string              `yaml:"title_field" json:"title_field"`
	LocationField                string              `yaml:"location_field" json:"location_field"`
	LocationFields               []string            `yaml:"location_fields" json:"location_fields"`
	URLField                     string              `yaml:"url_field" json:"url_field"`
	DateField                    string              `yaml:"date_field" json:"date_field"`
	DepartmentField              string              `yaml:"department_field" json:"department_field"`
	RemoteField                  string              `yaml:"remote_field" json:"remote_field"`
	JobAttributionField          string              `yaml:"job_attribution_field" json:"job_attribution_field"`
	JobAttributionSelector       string              `yaml:"job_attribution_selector" json:"job_attribution_selector"`
	PaginationContract           string              `yaml:"pagination_contract" json:"pagination_contract"`
	CompleteCollectionTotalField string              `yaml:"complete_collection_total_field" json:"complete_collection_total_field"`
	ItemFilterField              string              `yaml:"item_filter_field" json:"item_filter_field"`
	ItemFilterRegex              string              `yaml:"item_filter_regex" json:"item_filter_regex"`
	DepartmentAllowlist          []string            `yaml:"department_allowlist" json:"department_allowlist"`
	MaxScripts                   int                 `yaml:"max_scripts" json:"max_scripts"`
	MaxResponseBytes             int                 `yaml:"max_response_bytes" json:"max_response_bytes"`
	MaxScriptBytes               int                 `yaml:"max_script_bytes" json:"max_script_bytes"`
	SiteNumber                   string              `yaml:"site_number" json:"site_number"`
	OrganizationID               string              `yaml:"organization_id" json:"organization_id"`
	BoardID                      string              `yaml:"board_id" json:"board_id"`
	ClientGuid                   string              `yaml:"client_guid" json:"client_guid"`
	IndexName                    string              `yaml:"index_name" json:"index_name"`
	RefNum                       string              `yaml:"ref_num" json:"ref_num"`
	Locale                       string              `yaml:"locale" json:"locale"`
	AllowedSourceHosts           []string            `yaml:"allowed_source_hosts" json:"allowed_source_hosts"`
	AllowedApplyHosts            []string            `yaml:"allowed_apply_hosts" json:"allowed_apply_hosts"`
	ApplyURLTemplate             string              `yaml:"apply_url_template" json:"apply_url_template"`
	ApplyURLIDQueryParam         string              `yaml:"apply_url_id_query_param" json:"apply_url_id_query_param"`
	SearchTerms                  []string            `yaml:"search_terms" json:"search_terms"`
	SelectiveDetailEnrichment    bool                `yaml:"selective_detail_enrichment" json:"selective_detail_enrichment"`
	MaxPages                     int                 `yaml:"max_pages" json:"max_pages"`
	MaxJobs                      int                 `yaml:"max_jobs" json:"max_jobs"`
	PageSize                     int                 `yaml:"page_size" json:"page_size"`
	SourceActivation             string              `yaml:"source_activation" json:"source_activation"`
	PreserveBounds               bool                `yaml:"preserve_explicit_bounds" json:"-"`
}

var studentQueries = []string{"intern", "internship", "co-op", "student", "undergraduate", "engineering intern", "software intern", "research intern", "machine learning intern", "AI intern", "robotics intern", "embedded intern", "firmware intern", "hardware intern", "electrical engineering intern"}

type contract struct {
	Terminal      string
	Required      []string // Each space-separated group permits any one field.
	URLs          string
	ApplyHosts    bool
	FixedCapacity int
}

var contracts = map[string]contract{
	"adp":                      {"authoritative_total_or_terminal_page", []string{"slug organization_id endpoint_variant"}, "careers_url", true, 0},
	"amazon":                   {"all_configured_queries_terminal", nil, "", false, 0},
	"apple":                    {"authoritative_total_or_terminal_page", nil, "endpoint_url", true, 0},
	"ashby":                    {"complete_collection_response", []string{"slug"}, "", false, 0},
	"atlassian":                {"validated_complete_collection", nil, "", false, 0},
	"avature":                  {"authoritative_total_or_explicit_terminal", []string{"board_id site_id"}, "search_url", true, 0},
	"bamboohr":                 {"complete_collection_response", []string{"slug"}, "listing_url", true, 0},
	"beesite":                  {"authoritative_total_or_explicit_terminal", []string{"identity_regex"}, "endpoint_url", true, 0},
	"browser_rendered_html":    {"reviewed_browser_structural_terminal", []string{"browser_identity_selector browser_identity_regex", "external_id_attribute external_id_selector external_id_regex"}, "listing_url", true, 0},
	"clearcompany":             {"complete_collection_response", []string{"site_id"}, "endpoint_url", true, 0},
	"cornerstone_csod":         {"authoritative_total_or_explicit_terminal", []string{"tenant", "site_id"}, "search_url endpoint_url", true, 0},
	"dayforce":                 {"authoritative_total_or_explicit_terminal", []string{"tenant", "site_id"}, "search_url endpoint_url", true, 0},
	"deel":                     {"validated_complete_collection", []string{"tenant"}, "listing_url", true, 0},
	"eightfold":                {"authoritative_total_or_explicit_terminal", []string{"organization_id"}, "endpoint_url", false, 0},
	"exalead":                  {"authoritative_total_or_explicit_terminal", nil, "endpoint_url", true, 0},
	"first_party_json":         {"authoritative_total", []string{"endpoint_variant identity_regex"}, "careers_url endpoint_url", true, 0},
	"google":                   {"all_configured_queries_terminal", []string{"search_terms"}, "", false, 0},
	"greenhouse":               {"complete_collection_response", []string{"slug"}, "", false, 0},
	"hawksearch_v2":            {"authoritative_total", []string{"client_guid"}, "endpoint_url", true, 0},
	"hibob":                    {"complete_collection_response", []string{"slug"}, "endpoint_url", true, 0},
	"ibm_search":               {"authoritative_total_or_terminal_page", []string{"search_terms"}, "", false, 0},
	"icims":                    {"authoritative_total_or_explicit_terminal", []string{"board_id"}, "endpoint_url search_url", true, 0},
	"javascript_embedded_data": {"validated_complete_embedded_collection", []string{"id_field external_id_regex", "embedded_json_path"}, "listing_url", true, 0},
	"jobvite":                  {"authoritative_result_range", []string{"slug", "identity_regex"}, "listing_url careers_url", true, 500},
	"lever":                    {"explicit_has_more_or_complete_collection", []string{"slug"}, "", false, 0},
	"mcloud_cws":               {"authoritative_total_or_explicit_terminal", []string{"organization_id"}, "endpoint_url", true, 0},
	"meta":                     {"explicit_pagination_terminal", []string{"search_terms"}, "", false, 0},
	"oracle_recruiting":        {"authoritative_total", []string{"site_number"}, "endpoint_url careers_url", false, 0},
	"paycor":                   {"validated_complete_collection", nil, "endpoint_url", false, 0},
	"peoplesoft":               {"validated_listing_and_detail_collection", []string{"identity_regex"}, "listing_url", true, 0},
	"phenom":                   {"authoritative_total", []string{"ref_num"}, "search_url", true, 0},
	"public_json":              {"authoritative_complete_response_or_total_pages", []string{"endpoint_variant"}, "endpoint_url", true, 0},
	"sap_successfactors":       {"authoritative_total_or_terminal_page", nil, "search_url", false, 0},
	"shopify":                  {"validated_complete_collection", nil, "", false, 0},
	"smartrecruiters":          {"authoritative_total", []string{"slug"}, "endpoint_url", true, 0},
	"source_xml":               {"authoritative_xml_total_or_same_run_official_listing_total", []string{"endpoint_variant identity_regex", "id_field", "title_field", "url_field", "complete_collection_total_field listing_total_regex", "complete_collection_total_field listing_identity_regex", "allowed_source_hosts"}, "endpoint_url", true, 20000},
	"startdate":                {"validated_complete_collection", []string{"identity_regex"}, "endpoint_url", true, 0},
	"static_html":              {"reviewed_structural_terminal", []string{"external_id_attribute external_id_selector external_id_regex allow_url_id_fallback"}, "listing_url", true, 0},
	"talentbrew":               {"authoritative_total_or_explicit_terminal", []string{"identity_regex"}, "listing_url", true, 0},
	"teamtailor":               {"validated_complete_collection", []string{"identity_regex"}, "listing_url", true, 0},
	"uber":                     {"explicit_pagination_terminal", nil, "", false, 0},
	"ukg_pro":                  {"validated_complete_collection", []string{"identity_regex"}, "careers_url", false, 0},
	"workday":                  {"authoritative_total_or_terminal_page", []string{"tenant", "wd_subdomain", "site_id site_ids"}, "", false, 0},
}
