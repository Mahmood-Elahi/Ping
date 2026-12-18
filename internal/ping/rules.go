package ping

// Ordered rules. The first positive signal determines the student matching rule.
type signalRule struct {
	name, pattern string
	points        int
}

var strongTitle = []signalRule{
	{"university_intern", `\buniversity\s*[-/]?\s*intern(?:ship)?s?\b`, 0},
	{"student_engineer", `\bstudents?\s*[-/]?\s*engineers?\b`, 0},
	{"research_intern", `\bresearch\s*[-/]?\s*intern(?:ship)?s?\b`, 0},
	{"student_researcher", `\bstudents?\s*[-/]?\s*researchers?\b`, 0},
	{"summer_analyst", `\bsummer\s*[-/]?\s*analysts?\b`, 0},
	{"off_cycle_intern", `\boff\s*[- /]?\s*cycle\s*[-/]?\s*intern(?:ship)?s?\b`, 0},
	{"industrial_placement", `\bindustrial\s*[-/]?\s*placements?\b`, 0},
	{"year_in_industry", `\byears?\s*(?:[-/]\s*|\s+)in\s*(?:[-/]\s*|\s+)(?:the\s+)?industry\b`, 0},
	{"working_student", `\bworking\s*[-/]?\s*students?\b`, 0},
	{"undergraduate", `\bundergraduates?\b`, 0},
	{"internship", `\binternships?\b`, 0},
	{"intern", `\binterns?\b`, 0},
	{"co_op", `\bco\s*(?:[-/]\s*)?op(?:s)?\b`, 0},
	{"student", `\bstudents?\b`, 0},
}
var contextTitle = []signalRule{
	{"summer", `\bsummers?\b`, 0},
	{"fall", `\bfall\b`, 0},
	{"winter", `\bwinter\b`, 0},
	{"university", `\buniversit(?:y|ies)\b`, 0},
	{"campus", `\bcampus(?:es)?\b`, 0},
	{"early_talent", `\bearly\s*[-/]?\s*talent\b`, 0},
	{"emerging_talent", `\bemerging\s*[-/]?\s*talent\b`, 0},
	{"placement", `\bplacements?\b`, 0},
	{"temporary", `\btemporary\b|\btemp\b`, 0},
}
var restrictedProgram = []signalRule{
	{"skillbridge", `\b(?:dod\s+)?skillbridge\b`, 0},
	{"military_fellowship", `\bmilitary fellowship\b`, 0},
	{"transitioning_service_member", `\btransitioning service member\b`, 0},
	{"veteran_fellowship", `\bveteran fellowship\b`, 0},
	{"veteran_restricted_program", `(?:\b(?:intern(?:ship)?|program)\b[^|]{0,60}\bmilitary veterans?\b|\bmilitary veterans?\b[^|]{0,60}\b(?:intern(?:ship)?|program)\b|\bveteran(?:\s*[-/]?\s*specific)?\s+(?:internship|program)\b|\bveterans?\s+only\b)`, 0},
	{"military_affiliated_program", `\bmilitary spouses?\b[^|]{0,60}\b(?:internship|program)\b|\bmilitary\s*[-/]?\s*affiliated\s+(?:internship|program)\b`, 0},
	{"experienced_hire", `\bexperienced\s*[-/]?\s*(?:hires?|professionals?)\b`, 0},
}
var restrictedDescription = []signalRule{
	{"military_veteran_eligibility_restriction", `\b(?:eligibility|applicants?|candidates?|internship|program|role|position)\b[^.;]{0,100}\b(?:limited|restricted|exclusive(?:ly)?|only|must\s+be)\b[^.;]{0,100}\b(?:active\s+duty\s+transitioning\s+service\s+members?|military\s+veterans?|veterans?|military\s+spouses?)\b|\b(?:active\s+duty\s+transitioning\s+service\s+members?|military\s+veterans?|veterans?|military\s+spouses?)\b[^.;]{0,60}\bonly\b`, 0},
}
var positiveRoles = []signalRule{
	{"senior staff level", `\bsenior staff\b`, 38},
	{"principal level", `\bprincipal\b`, 39},
	{"staff level", `\bstaff\b`, 42},
	{"technical leadership scope", `\btechnical leadership\b|\bleadership\b`, 24},
	{"technical lead scope", `\btech lead\b|\blead engineer\b`, 18},
	{"senior level", `\bsenior\b`, 10},
	{"software engineering role", `\bsoftware engineer\b|\bswe\b|\bsde\b`, 30},
	{"backend systems", `\bbackend\b|\bback-end\b`, 14},
	{"platform engineering", `\bplatform\b`, 14},
	{"infrastructure engineering", `\binfrastructure\b`, 14},
	{"distributed systems", `\bdistributed systems?\b`, 14},
	{"reliability engineering", `\breliability\b|\bsre\b|\bproduction engineer\b`, 14},
	{"data engineering", `\bdata engineer\b|\bdata platform\b`, 12},
	{"ML/AI engineering", `\bmachine learning\b|\bml\b|\bai\b`, 12},
	{"cloud infrastructure", `\bcloud\b|\bkubernetes\b|\bcompute\b`, 10},
	{"security engineering", `\bsecurity engineer\b`, 10},
	{"engineering role", `\bengineer\b|\bengineering\b`, 8},
}
var negativeRoles = []signalRule{
	{"solutions engineering", `\bsolutions engineer\b|\bsolution engineer\b`, -70},
	{"sales engineering", `\bsales engineer\b|\bpre-sales\b|\bpresales\b`, -70},
	{"support role", `\bsupport engineer\b|\btechnical support\b`, -65},
	{"customer-facing role", `\bcustomer engineer\b|\bcustomer success\b|\baccount executive\b`, -60},
	{"technical account role", `\btechnical account\b|\btam\b`, -55},
	{"consulting/services role", `\bconsultant\b|\bprofessional services\b`, -50},
	{"people management", `\bengineering manager\b|\bmanager[, ]|\bmanager\b`, -45},
	{"leadership management", `\bdirector\b|\bhead of\b|\bvp\b|\bvice president\b`, -55},
	{"product/program management", `\bproduct manager\b|\bprogram manager\b|\bproject manager\b`, -60},
	{"recruiting role", `\brecruit`, -60},
	{"HR role", `\bhr\b|\bpeople operations\b`, -60},
	{"business operations role", `\bfinance\b|\blegal\b|\bprocurement\b`, -60},
}
var studentCategories = []signalRule{
	{"software_engineering", `\bsoftware\b|\bswe\b|\bsde\b|\bdeveloper\b`, 24},
	{"machine_learning_ai", `\bmachine learning\b|\bml\b|\bartificial intelligence\b|\bai\b`, 24},
	{"computer_vision", `\bcomputer vision\b`, 23},
	{"robotics_autonomous_systems", `\brobot(?:ics)?\b|\bautonom(?:y|ous)\b`, 23},
	{"embedded_software", `\bembedded(?: software| systems?)?\b`, 23},
	{"firmware", `\bfirmware\b`, 24},
	{"embedded_firmware", `\bembedded\b|\bfirmware\b`, 0},
	{"electrical_engineering", `\belectrical(?: engineering| engineer)?\b|\bece\b`, 22},
	{"hardware_engineering", `\bhardware(?: engineering| engineer)?\b|\bcomputer engineering\b`, 22},
	{"fpga_asic", `\bfpga\b|\basic\b`, 24},
	{"semiconductor_design_verification", `\bsemiconductor\b|\bsilicon\b|\bdesign verification\b|\bverification engineer`, 24},
	{"controls", `\bcontrols?\s+(?:systems?\s+)?engineer(?:ing)?\b|\bcontrols?\s+systems?\b|\b(?:motion|motor|flight|robotics?|automation)\s+controls?\b|\b(?:intern(?:ship)?s?|co\s*(?:[-/]\s*)?ops?|students?)\b\s*[-,:/]\s*controls?\b`, 21},
	{"perception", `\bperception\b`, 23},
	{"systems_engineering", `\bsystems? engineering\b|\bsystems? engineer`, 21},
	{"research_applied_science", `\bresearch\s+(?:engineer|scientist)\b|\bapplied scientist\b|(?:(?:machine learning|artificial intelligence|\bai\b|\bml\b|robotics?|software|hardware|electrical|embedded|firmware|fpga|asic|computer vision|perception|autonom(?:y|ous)|controls?|systems? engineering|computer science|compiler))[^,;:]{0,50}\bresearch(?:er)?\b|\bresearch(?:er)?\b[^,;:]{0,50}(?:(?:machine learning|artificial intelligence|\bai\b|\bml\b|robotics?|software|hardware|electrical|embedded|firmware|fpga|asic|computer vision|perception|autonom(?:y|ous)|controls?|systems? engineering|computer science|compiler))`, 14},
}

const partnerTitle = `\b(?:[Cc]o\s*(?:[-/]\s*)?[Oo]p|[Ii]nternship|[Pp]rogram)\s+[Ww]ith\s+(?:[Tt]he\s+)?(?:[A-Z][A-Za-z&.'-]*\s+){1,6}(?:University|College|Institute)\b|\bUniversity\s+of\s+(?:[A-Z][A-Za-z&.'-]*\s*){1,6}(?:[Cc]o\s*(?:[-/]\s*)?[Oo]p|[Ii]nternship|[Pp]rogram|[Pp]artnership)\b|\b(?:[A-Z][A-Za-z&.'-]*\s+){1,6}(?:University|College|Institute)\s+(?:[Cc]o\s*(?:[-/]\s*)?[Oo]p|[Ii]nternship|[Pp]artnership)\b|\b[A-Z][A-Za-z&.'-]*\s+Tech\s+[Pp]artnership\s+[Ii]nternship\b`
const newGrad = `\bnew\s*[-/]?\s*grads?\b|\bnew\s*[-/]?\s*graduates?\b|\bgraduate\s*[-/]?\s*program(?:me)?s?\b|\bgraduate\s*[-/]?\s*scheme\b`
const hardExclusions = `\bsolutions engineer\b|\bsales engineer\b|\bsupport engineer\b|\btechnical account\b|\bengineering manager\b|\bdirector\b|\bproduct manager\b|\bprogram manager\b|\brecruit|\bfinance\b|\blegal\b`
const highSeniority = `\bprincipal\b|\bstaff\b|\btechnical leadership\b|\bleadership\b|\btech lead\b|\blead engineer\b`
const studentSeniority = `\b(?:senior|staff|principal|manager|director|lead|architect|head|executive)\b|(?:^|[^A-Za-z])(?:vp|v\.p\.)(?:[^A-Za-z]|$)|\bvice\s+president\b`

var provinceTerms = []string{
	"alberta", "british columbia", "manitoba", "new brunswick", "newfoundland and labrador", "nova scotia", "ontario", "prince edward island",
	"quebec", "saskatchewan", "northwest territories", "nunavut", "yukon",
}
var canadaTerms = []string{
	"alberta", "british columbia", "manitoba", "new brunswick", "newfoundland and labrador", "nova scotia", "ontario", "prince edward island",
	"quebec", "saskatchewan", "northwest territories", "nunavut", "yukon", "calgary", "edmonton", "fredericton",
	"halifax", "kitchener", "laval", "mississauga", "montreal", "ottawa", "quebec city", "regina",
	"saskatoon", "st. john's", "toronto", "vancouver", "waterloo", "winnipeg",
}
var usTerms = []string{
	"alabama", "alaska", "arizona", "arkansas", "california", "colorado", "connecticut", "delaware",
	"district of columbia", "florida", "georgia", "hawaii", "idaho", "illinois", "indiana", "iowa",
	"kansas", "kentucky", "louisiana", "maine", "maryland", "massachusetts", "michigan", "minnesota",
	"mississippi", "missouri", "montana", "nebraska", "nevada", "new hampshire", "new jersey", "new mexico",
	"new york", "north carolina", "north dakota", "ohio", "oklahoma", "oregon", "pennsylvania", "rhode island",
	"south carolina", "south dakota", "tennessee", "texas", "utah", "vermont", "virginia", "washington",
	"west virginia", "wisconsin", "wyoming", "austin", "boston", "chicago", "denver", "los angeles",
	"new york city", "san diego", "san francisco", "san jose", "seattle",
}
var outsideTerms = []string{
	"australia", "austria", "belgium", "brazil", "china", "denmark", "finland", "france",
	"germany", "hong kong", "india", "ireland", "israel", "italy", "japan", "korea",
	"mexico", "netherlands", "new zealand", "norway", "poland", "portugal", "singapore", "spain",
	"sweden", "switzerland", "taiwan", "united kingdom", "england", "scotland", "wales", "europe",
	"emea", "apac", "asia", "africa", "bengaluru", "bangalore", "berlin", "dublin",
	"london", "melbourne", "munich", "paris", "sydney", "tokyo", "zurich", "baunatal",
	"bochum", "eschborn", "ingolstadt", "mönsheim", "monsheim", "münchen", "munchen", "wolfsburg",
	"north rhine-westphalia", "hesse",
}
var provinceCodes = []string{
	"ab", "bc", "mb", "nb", "nl", "ns", "nt", "nu",
	"on", "pe", "qc", "sk", "yt",
}
var stateCodes = []string{
	"ak", "al", "ar", "az", "ca", "co", "ct", "dc",
	"de", "fl", "ga", "hi", "ia", "id", "il", "in",
	"ks", "ky", "la", "ma", "md", "me", "mi", "mn",
	"mo", "ms", "mt", "nc", "nd", "ne", "nh", "nj",
	"nm", "nv", "ny", "oh", "ok", "or", "pa", "ri",
	"sc", "sd", "tn", "tx", "ut", "va", "vt", "wa",
	"wi", "wv", "wy",
}
var outsideCodes = []string{
	"ae", "ar", "at", "au", "be", "br", "ch", "cn",
	"cz", "de", "dk", "es", "fi", "fr", "gb", "hk",
	"id", "ie", "il", "in", "it", "jp", "kr", "my",
	"nl", "no", "nz", "ph", "pl", "pt", "ro", "se",
	"sg", "th", "tw", "ua", "uk", "vn", "za",
}
var jobTypeKeys = []string{
	"employmenttype", "employmenttypes", "jobtype", "jobtypes", "positiontype", "positiontypes", "schedule", "timetype",
	"workertype", "workertypes",
}
var programKeys = []string{
	"candidateprogram", "earlycareerprogram", "program", "programname", "programtype", "recruitingprogram", "talentprogram",
}
var restrictedKeys = []string{
	"candidatecategories", "candidatecategory", "candidateprogram", "categories", "category", "earlycareerprogram", "program", "programname",
	"programtype", "recruitingprogram", "tags", "tags1", "tags2", "tags3", "talentcategories", "talentcategory",
	"talentprogram",
}
var sponsorKeys = []string{
	"sponsor", "visa", "workauthorization", "workauthorisation", "authorizedtowork", "authorisedtowork", "immigration",
}
var targetSeasons = []string{
	"2027 internship", "Fall 2026", "January 2027", "May 2027", "September 2026", "Summer 2027", "Winter 2027",
}
var rolePoints = map[string]int{"explicit_title": 28, "contextual_title": 24, "structured_metadata": 22}
var locationPoints = map[string]int{"eligible_canada": 14, "eligible_remote_canada": 14, "eligible_north_america": 11, "eligible_remote_north_america": 11, "eligible_worldwide": 11, "eligible_remote_unspecified": 10, "eligible_remote_us": 9, "eligible_us_hybrid": 7, "eligible_us_onsite": 5}
