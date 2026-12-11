import json
from uuid import UUID

import pytest

from src.scraper.company_careers.adapters.shopify import CAREERS_URL
from src.scraper.company_careers.registry import load_target_companies
from src.scraper.company_careers.scanner import CompanyCareersScanner
from tests.test_batch8_recovery import Response, Session, page, route


@pytest.fixture(scope="module")
def shopify_target():
    return next(
        item for item in load_target_companies(apply_reliability_repairs=True) if item.name == "Shopify"
    )


@pytest.mark.parametrize("defect", [
    None, "ordinary_comments", "count", "duplicate", "wrong_uuid", "foreign_module", "wrong_mount",
    "wrong_scope", "duplicate_role_browser", "duplicate_json_field", "competing_stream",
    "next", "wrong_prefix", "wrong_control",
])
def test_shopify_role_browser_reconciles_full_inventory(shopify_target, defect):
    ids = [str(UUID(int=index+1, version=4)) for index in range(123)]
    paths = [f"/careers/engineer-{i}_{job_id}" for i,job_id in enumerate(ids)]
    roles = [
        {"id": job_id, "href": path, "title": "Engineer", "location": "Canada"}
        for job_id,path in zip(ids,paths)
    ]
    scope = "other-listing" if defect == "wrong_scope" else "find-your-quest"
    mounted = "h12345678" if defect == "wrong_mount" else "hdeadbeef"
    host = "example.test" if defect == "foreign_module" else "shopify-assets.shopifycdn.com"
    module = (
        f"https://{host}/shopifycloud/world/brochure/"
        "shopify-dotcom-production/assets/remix3/RoleBrowser.island-fixture.js"
    )
    if defect == "duplicate":
        roles[-1] = roles[0].copy()
    if defect == "wrong_uuid":
        roles[-1]["href"] = "/careers/other_" + ids[0]
    component = {"exportName": "RoleBrowser", "moduleUrl": module, "props": {"id": scope, "roles": roles}}
    components = {"hdeadbeef": component}
    if defect == "duplicate_role_browser":
        components["h12345678"] = component
    script = json.dumps({"h": components})
    if defect == "duplicate_json_field":
        script = script.replace('"roles": [', '"roles": [], "roles": [', 1)
    count = 124 if defect == "count" else 123
    old = page(route()) if defect == "competing_stream" else ""
    next_page = '<link rel="next" href="?page=2">' if defect == "next" else ""
    rendered = paths[1:26] if defect == "wrong_prefix" else paths[:25]
    cards = "".join(f'<a href="{path}">Engineer</a>' for path in rendered)
    control = "other" if defect == "wrong_control" else "find-your-quest-results"
    before_listing = "<!-- Careers page notes -->" if defect == "ordinary_comments" else ""
    inside_results = "<!-- Results start here -->" if defect == "ordinary_comments" else ""
    document = f"""<html><head><link rel="canonical" href="{CAREERS_URL}">{next_page}</head>
    <body>{before_listing}<section id="find-your-quest"><!-- rmx:h:{mounted} -->
    <p role="status" aria-atomic="true">{count} roles</p>
    <div id="find-your-quest-results">{inside_results}{cards}</div>
    <button type="button" aria-controls="{control}">Load more</button>
    </section><script id="rmx-data" type="application/json">{script}</script>
    {old}</body></html>"""
    session = Session(Response(document))
    report = CompanyCareersScanner(
        targets=[shopify_target], session=session, parent_source_mappings=[],
    ).scan()
    result, = report.results
    assert not session.responses
    expected_complete = defect in {None, "ordinary_comments"}
    assert result.authoritative_for_absence is expected_complete
    if expected_complete:
        assert result.inventory_items_collected == result.total_available == 123
        assert result.terminal_evidence_type == "authoritative_total"
        assert [job.job_id for job in result.jobs] == ids
        assert [job.url for job in result.jobs] == [f"https://www.shopify.com{path}" for path in paths]
        assert {job.source for job in result.jobs} == {"custom:shopify"}
