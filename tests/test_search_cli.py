"""Exercise public search commands without opening browsers or databases."""

import json
from unittest.mock import AsyncMock, Mock, patch

import pytest

import main
from src.scraper.search.linkedin_scraper import cli


def test_combined_search():
    argv = [
        "main.py", "search", "software", "--locations", "Canada", "Remote",
        "--max-jobs", "7", "--scrapers", "linkedin", "company_careers",
        "--output-dir", "results",
    ]
    with patch("sys.argv", argv), patch.object(main, "JobSearchPipeline") as pipeline:
        assert main.main() == 0
    pipeline.assert_called_once_with(
        keywords="software", locations=["Canada", "Remote"], job_type="full-time",
        experience_level="mid-level", max_jobs_per_site=3,
        scrapers=["linkedin", "company_careers"], output_dir="results",
    )
    pipeline.return_value.search_jobs.assert_called_once_with()


@pytest.mark.parametrize("sync", [True, False])
@pytest.mark.parametrize("mode", ["links", "details", "job"])
def test_linkedin_output(tmp_path, monkeypatch, sync, mode):
    monkeypatch.setenv("LINKEDIN_USERNAME", "synthetic")
    monkeypatch.setenv("LINKEDIN_PASSWORD", "synthetic")
    monkeypatch.setattr(cli, "load_dotenv", lambda: None)
    output = tmp_path / "results.json"
    argv = ["linkedin", "--output", str(output), "--max-jobs", "2"]
    if sync:
        argv.append("--sync")
    urls = [f"https://example.test/{i}" for i in range(3)]
    argv.extend(["--job-url", urls[0]] if mode == "job" else ["software", "Canada"])
    if mode == "links":
        argv.append("--links-only")
    proxy = "http://" + "user:synthetic@" + "example.test"
    argv.extend(["--proxy", proxy])
    job = {"title": "Engineering Intern", "company": "Example"}
    scraper = Mock() if sync else AsyncMock()
    scraper.collect_job_links.return_value = urls
    scraper.get_job_details.side_effect = [job, TimeoutError()]
    target = "LinkedInScraperSync" if sync else "LinkedInScraper"
    with patch("sys.argv", argv), patch.object(cli, target) as factory:
        if sync:
            factory.return_value = scraper
        else:
            factory.return_value.__aenter__.return_value = scraper
        cli.main()
    assert factory.call_args.kwargs["proxy"] == proxy
    if sync:
        scraper.close.assert_called_once()
    else:
        factory.return_value.__aexit__.assert_awaited_once()
    data = json.loads(output.read_text())
    if mode == "job":
        scraper.collect_job_links.assert_not_called()
        scraper.get_job_details.assert_called_once_with(urls[0])
        assert data == job
        return
    assert data["scraper_version"] == ("playwright-sync" if sync else "playwright")
    if mode == "links":
        scraper.get_job_details.assert_not_called()
        assert data["job_links"] == urls[:2]
        assert data["total_count"] == 2
    else:
        assert scraper.get_job_details.call_count == 2
        assert data["jobs"] == [job]
        assert data["total_jobs_found"] == 1
        assert data["search_params"]["proxy"] == "[redacted]"
