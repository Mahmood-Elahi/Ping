"""
Command-line interface for LinkedIn scraper using Playwright.
"""

import argparse
import asyncio
import json
import os
import sys
from datetime import datetime
from typing import List

from dotenv import load_dotenv

from .scraper import LinkedInScraper, LinkedInScraperSync


def parse_experience_levels(experience_str: str) -> List[str]:
    """Parse comma-separated experience levels."""
    if not experience_str:
        return []
    return [level.strip() for level in experience_str.split(',') if level.strip()]


def parse_args():
    """Parse LinkedIn search and detail options."""
    parser = argparse.ArgumentParser(
        description='LinkedIn Job Scraper (Playwright)',
        formatter_class=argparse.RawDescriptionHelpFormatter,
        epilog="""
Examples:
  # Basic job search
  python -m src.scraper.search.linkedin_scraper "Python Developer" "Berlin"
  
  # Search with filters and options
  python -m src.scraper.search.linkedin_scraper "Data Scientist" "New York" \\
    --experience-levels "entry_level,mid_senior" \\
    --date-posted "past_week" \\
    --max-jobs 20 \\
    --headless
  
  # With anonymization and proxy
  python -m src.scraper.search.linkedin_scraper "Software Engineer" "Remote" \\
    --browser firefox \\
    --proxy "http://proxy:8080" \\
    --no-anonymize
  
  # Extract from specific job URL
  python -m src.scraper.search.linkedin_scraper \\
    --job-url "https://www.linkedin.com/jobs/view/4243594281/"
  
  # Links only (faster)
  python -m src.scraper.search.linkedin_scraper "DevOps" "Austin" \\
    --links-only \\
    --max-pages 3
        """
    )
    
    # Required arguments (made optional when using --job-url)
    parser.add_argument('keywords', nargs='?', help='Job search keywords')
    parser.add_argument('location', nargs='?', help='Job search location')
    
    # Optional arguments
    parser.add_argument('--max-pages', type=int, default=1, help='Maximum pages to scrape (default: 1)')
    parser.add_argument('--max-jobs', type=int, help='Maximum number of jobs to extract (overrides max-pages if specified)')
    parser.add_argument('--headless', action='store_true', help='Run browser in headless mode')
    parser.add_argument('--browser', choices=['chromium', 'firefox', 'webkit'], default='chromium', help='Browser to use (default: chromium)')
    parser.add_argument('--timeout', type=int, default=20, help='Timeout in seconds (default: 20)')
    parser.add_argument('--output', help='Output file path (default: auto-generated)')
    
    # Filter arguments
    parser.add_argument('--experience-levels', type=str, help='Comma-separated experience levels (internship,entry_level,associate,mid_senior,director,executive)')
    parser.add_argument('--date-posted', choices=['any_time', 'past_month', 'past_week', 'past_24_hours'], help='Date posted filter')
    parser.add_argument('--sort-by', choices=['relevance', 'recent'], help='Sort results by')
    
    # Action arguments
    parser.add_argument('--links-only', action='store_true', help='Only collect job links, not detailed information')
    parser.add_argument('--job-url', help='Get details for a specific job URL')
    parser.add_argument('--sync', action='store_true', help='Use synchronous mode (backwards compatibility)')
    
    # Proxy and anonymization arguments
    parser.add_argument('--proxy', help='Proxy server (e.g., http://proxy:port or socks5://proxy:port)')
    parser.add_argument('--no-anonymize', action='store_true', help='Disable anonymization features (user agent randomization, WebGL blocking, etc.)')
    
    args = parser.parse_args()
    
    # Validate arguments
    if args.job_url:
        # When using --job-url, keywords and location are not required
        if not args.keywords:
            args.keywords = "N/A"
        if not args.location:
            args.location = "N/A"
    else:
        # When not using --job-url, keywords and location are required
        if not args.keywords or not args.location:
            parser.error("keywords and location are required when not using --job-url")
    
    return args


def _browser_options(args):
    return dict(headless=args.headless, timeout=args.timeout * 1000, browser=args.browser,
                proxy=args.proxy, anonymize=not args.no_anonymize)


def _search_options(args):
    print(f"Searching for {args.keywords!r} in {args.location!r}")
    return dict(
        keywords=args.keywords, location=args.location, max_pages=args.max_pages,
        experience_levels=parse_experience_levels(args.experience_levels) if args.experience_levels else None,
        date_posted=args.date_posted, sort_by=args.sort_by,
    )


def _write_json(path, data):
    os.makedirs(os.path.dirname(path) or ".", exist_ok=True)
    with open(path, "w", encoding="utf-8") as output:
        json.dump(data, output, indent=2, ensure_ascii=False)
    print(f"Saved results to {path}")


def _save_job(args, job):
    _write_json(args.output or datetime.now().strftime("job_details_%Y%m%d_%H%M%S.json"), job)


def _save_search(args, options, links, jobs, version):
    if args.links_only:
        results = {"job_links": links, "total_count": len(links)}
    else:
        results = {
            "search_params": {
                **options, "max_jobs": args.max_jobs, "browser": args.browser,
                "headless": args.headless, "anonymize": not args.no_anonymize,
                "proxy": "[redacted]" if args.proxy and "@" in args.proxy else args.proxy,
            },
            "total_jobs_found": len(jobs),
            "jobs": jobs,
        }
    results.update(scraped_at=datetime.now().isoformat(), scraper_version=version)
    _write_json(get_output_filename(args, "links" if args.links_only else "details"), results)


def _limit_links(args, links):
    return links[:args.max_jobs] if args.max_jobs and args.max_jobs > 0 else links


async def async_scrape(args):
    async with LinkedInScraper(**_browser_options(args)) as scraper:
        if args.job_url:
            _save_job(args, await scraper.get_job_details(args.job_url))
            return
        options = _search_options(args)
        links = _limit_links(args, await scraper.collect_job_links(**options))
        jobs = []
        if not args.links_only:
            for url in links:
                try:
                    jobs.append(await scraper.get_job_details(url))
                except Exception as exc:
                    print(f"Error getting details for {url}: {exc}")
        _save_search(args, options, links, jobs, "playwright")


def sync_scrape(args):
    scraper = LinkedInScraperSync(**_browser_options(args))
    try:
        if args.job_url:
            _save_job(args, scraper.get_job_details(args.job_url))
            return
        options = _search_options(args)
        links = _limit_links(args, scraper.collect_job_links(**options))
        jobs = []
        if not args.links_only:
            for url in links:
                try:
                    jobs.append(scraper.get_job_details(url))
                except Exception as exc:
                    print(f"Error getting details for {url}: {exc}")
        _save_search(args, options, links, jobs, "playwright-sync")
    finally:
        scraper.close()


def get_output_filename(args, file_type: str) -> str:
    """Generate output filename based on arguments."""
    if args.output:
        return args.output
    
    timestamp = datetime.now().strftime("%Y%m%d_%H%M%S")
    safe_keywords = "".join(c for c in args.keywords if c.isalnum() or c in (' ', '-', '_')).rstrip()
    safe_location = "".join(c for c in args.location if c.isalnum() or c in (' ', '-', '_')).rstrip()
    
    # Create output directory
    output_dir = "output/linkedin"
    os.makedirs(output_dir, exist_ok=True)
    
    filename = f"linkedin_jobs_{file_type}_{safe_keywords.replace(' ', '_')}_{safe_location.replace(' ', '_')}_{timestamp}.json"
    return os.path.join(output_dir, filename)


def main(*, sync: bool = False):
    args = parse_args()
    load_dotenv()
    if not os.getenv("LINKEDIN_USERNAME") or not os.getenv("LINKEDIN_PASSWORD"):
        print("Please set LINKEDIN_USERNAME and LINKEDIN_PASSWORD in your .env file")
        sys.exit(1)

    try:
        if sync or args.sync:
            sync_scrape(args)
        else:
            asyncio.run(async_scrape(args))
    except KeyboardInterrupt:
        print("Scraping interrupted by user")
        sys.exit(1)
    except Exception as exc:
        print(f"Error: {exc}")
        sys.exit(1)


def sync_main():
    main(sync=True)


if __name__ == "__main__":
    main()
