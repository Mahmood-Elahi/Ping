"""Job discovery, coverage artifacts and optional local job storage."""

from __future__ import annotations

import json
import os
import time
import yaml
from typing import Any, Callable, Dict, List, Optional, TYPE_CHECKING

if TYPE_CHECKING:
    import argparse
    from datetime import datetime
    from src.scraper.company_careers.candidate_profile import CandidateProfile
    from src.scraper.company_careers.freshness import FreshnessRuntime

from src.utils.job_database import JobDatabase


class JobSearchPipeline:
    """
    Complete job search pipeline using direct scrapers.
    """
    
    def __init__(self,
                 keywords: str, 
                 locations: List[str] = None, 
                 job_type: str = None, 
                 experience_level: str = None,
                 max_jobs_per_site: int = 3,
                 output_dir: str = "jobs",
                 scrapers: List[str] = None,
                 use_database: bool = True,
                 company_careers_scanner: Any = None,
                 company_careers_job_filter: Optional[
                     Callable[[Any], Optional[str]]
                 ] = None,
                 company_careers_location_filter: Optional[
                     Callable[[Any], Optional[str]]
                 ] = None,
                 company_careers_ranked_writer: Optional[Callable[..., None]] = None,
                 company_careers_diagnostics_builder: Optional[Callable[..., Dict[str, Any]]] = None,
                 company_careers_report_processor: Optional[Callable[[Any], Any]] = None):
        """
        Initialize the job search pipeline.
        
        Args:
            keywords: Job title or keywords to search for
            locations: List of locations to search in
            job_type: Type of job (full-time, contract, etc)
            experience_level: Experience level required
            max_jobs_per_site: Maximum number of jobs to collect per site
            output_dir: Directory to save results
            scrapers: List of scrapers to use (linkedin, company_careers)
            use_database: Whether to save jobs to database and check for duplicates
            company_careers_scanner: Optional injected direct-company scanner
            company_careers_job_filter: Optional opt-in title/filter callback
            company_careers_location_filter: Optional opt-in location callback
            company_careers_ranked_writer: Optional opt-in ranked-artifact writer
            company_careers_diagnostics_builder: Optional normalized-job diagnostics callback
            company_careers_report_processor: Optional report hook run before artifacts
        """
        with open("config/jobsearch_config.yaml", encoding="utf-8") as config:
            jobsearch_config = yaml.safe_load(config)
        self.keywords = keywords
        self.locations = locations or jobsearch_config.get('locations', ["remote"])
        self.job_type = job_type or jobsearch_config.get('job_type', "full-time")
        self.experience_level = experience_level or jobsearch_config.get('experience_level', "mid-level")
        self.max_jobs_per_site = max_jobs_per_site
        self.output_dir = output_dir
        self.scrapers = scrapers or ["linkedin"]  # Default to LinkedIn
        self.use_database = use_database
        self.company_careers_output_paths = None
        self.company_careers_scanner = company_careers_scanner
        self.company_careers_job_filter = company_careers_job_filter
        self.company_careers_location_filter = company_careers_location_filter
        self.company_careers_ranked_writer = company_careers_ranked_writer
        self.company_careers_diagnostics_builder = company_careers_diagnostics_builder
        self.company_careers_report_processor = company_careers_report_processor
        self.company_careers_processing_result = None
        self.company_careers_report = None
        self.company_careers_summary = None
        
        # Initialize database connection
        self.db = JobDatabase() if use_database else None
        if self.db:
            print("[INIT] Database connection established")
        
        # Create output directory if it doesn't exist
        os.makedirs(output_dir, exist_ok=True)
        
        self.linkedin_scraper = None

    def _company_careers_job_to_database_record(self, job: Dict[str, Any]) -> Dict[str, Any]:
        """Map normalized company-careers jobs to the existing database schema aliases."""
        return {
            "job_id": job.get("job_id"),
            "source_url": job.get("url"),
            "source": job.get("source", "company_careers"),
            "scraped_at": time.strftime("%Y-%m-%d %H:%M:%S"),
            "job_title": job.get("title"),
            "company_name": job.get("company"),
            "job_description": job.get("description"),
            "job_location": job.get("location"),
            "date_posted": job.get("updated_at"),
            "job_insights": {
                "departments": job.get("departments", []),
                "offices": job.get("offices", []),
                "company_careers_job_id": job.get("job_id"),
                "child_brands": job.get("child_brands", []),
                "raw_metadata": job.get("raw_metadata", {}),
            },
            "apply_info": {"apply_url": job.get("url")},
        }

    def _company_careers_output_paths(self) -> Dict[str, str]:
        timestamp = time.strftime("%Y%m%d_%H%M%S")
        return {
            "coverage_json": os.path.join(self.output_dir, f"company_careers_coverage_{timestamp}.json"),
            "coverage_md": os.path.join(self.output_dir, f"company_careers_coverage_{timestamp}.md"),
            "coverage_csv": os.path.join(self.output_dir, f"company_careers_coverage_{timestamp}.csv"),
            "failures_json": os.path.join(self.output_dir, f"company_careers_failures_{timestamp}.json"),
            "ranked_json": os.path.join(self.output_dir, f"company_careers_ranked_{timestamp}.json"),
            "ranked_csv": os.path.join(self.output_dir, f"company_careers_ranked_{timestamp}.csv"),
            "jobs_json": os.path.join(self.output_dir, f"job_postings_{timestamp}.json"),
            "diagnostics_json": os.path.join(self.output_dir, f"student_search_diagnostics_{timestamp}.json"),
        }

    def _write_company_careers_report(self, report, paths: Dict[str, str]) -> None:
        with open(paths["coverage_json"], "w", encoding="utf-8") as file:
            json.dump(report.to_dict(), file, indent=2, ensure_ascii=False)
        from src.scraper.company_careers.coverage_report import write_coverage_artifacts

        write_coverage_artifacts(
            report,
            markdown_path=paths["coverage_md"],
            csv_path=paths["coverage_csv"],
            failures_json_path=paths["failures_json"],
            jobs_path=paths.get("jobs_json") if not self.use_database else None,
            ranked_jobs_path=paths["ranked_json"],
            coverage_json_path=paths["coverage_json"],
        )
        ranked_writer = self.company_careers_ranked_writer
        if ranked_writer is None:
            from src.scraper.company_careers.relevance import (
                write_ranked_jobs_artifacts,
            )

            ranked_writer = write_ranked_jobs_artifacts

        ranked_writer(
            report.jobs,
            json_path=paths["ranked_json"],
            csv_path=paths["ranked_csv"],
            keywords=self.keywords,
            locations=self.locations,
        )

    def _search_company_careers(self) -> List[Dict[str, Any]]:
        """Run the reusable company career-site scanner and persist compatible jobs."""
        print(f"\n[SITE] Searching company career sites...")

        try:
            from src.scraper.company_careers.scanner import CompanyCareersScanner
        except Exception as e:
            print(f"  [ERROR] Failed to import company careers scanner: {e}")
            return []

        scanner = self.company_careers_scanner or CompanyCareersScanner()
        scan_started = time.monotonic()
        report = scanner.scan(
            keywords=self.keywords,
            locations=self.locations,
            max_jobs_per_company=self.max_jobs_per_site,
            job_filter=self.company_careers_job_filter,
            location_filter=self.company_careers_location_filter,
        )
        self.company_careers_report = report
        if self.company_careers_report_processor is not None:
            self.company_careers_processing_result = (
                self.company_careers_report_processor(report)
            )
        output_paths = self._company_careers_output_paths()
        self.company_careers_output_paths = output_paths
        self._write_company_careers_report(report, output_paths)

        for coverage in report.coverage():
            print(
                "  [COVERAGE] "
                f"{coverage['company']}: {coverage['status']} "
                f"({coverage['matched_count']}/{coverage['fetched_count']} matching)"
            )
            if coverage.get("error"):
                print(f"    [ERROR] {coverage['error']}")

        results = []
        successful_saves = 0
        skipped_existing = 0
        failed_saves = 0

        for job_record in report.jobs:
            job = job_record.to_dict()
            db_job = self._company_careers_job_to_database_record(job)
            source_url = db_job.get("source_url")

            if self.db:
                job_title = db_job.get("job_title")
                company_name = db_job.get("company_name")
                already_exists = (
                    self.db.job_exists(source_url=source_url)
                    if source_url
                    else self.db.job_exists(
                        job_title=job_title,
                        company_name=company_name,
                    )
                )
                if already_exists:
                    skipped_existing += 1
                    continue

                feedback = self.db.add_job_with_immediate_feedback(db_job)
                if feedback["success"]:
                    successful_saves += 1
                    results.append({"saved": True, "source": "company_careers"})
                else:
                    failed_saves += 1
            else:
                results.append(job)

        exclusion_counts: Dict[str, int] = {}
        for scan_result in report.results:
            for reason, count in scan_result.exclusion_counts.items():
                exclusion_counts[reason] = exclusion_counts.get(reason, 0) + count
        processing_summary = getattr(
            self.company_careers_processing_result, "summary", None
        )
        date_parse_failures = list(
            getattr(self.company_careers_processing_result, "date_parse_failures", ())
        )
        date_diagnostic_counts = dict(
            getattr(
                self.company_careers_processing_result,
                "date_diagnostic_counts",
                {},
            )
        )
        diagnostics = None
        if self.company_careers_diagnostics_builder is not None:
            diagnostics = self.company_careers_diagnostics_builder(
                report.normalized_jobs,
                locations=self.locations,
            )
            if processing_summary is not None:
                diagnostics["freshness"] = dict(processing_summary)
                diagnostics["date_parse_error_count"] = len(date_parse_failures)
                diagnostics["date_parse_failures"] = date_parse_failures
                diagnostics["date_diagnostic_counts"] = date_diagnostic_counts
            with open(output_paths["diagnostics_json"], "w", encoding="utf-8") as file:
                json.dump(diagnostics, file, indent=2, ensure_ascii=False)

        self.company_careers_summary = {
            "companies_checked": len(report.results),
            "canonical_sources_checked": len(report.results),
            "mapped_child_brands_covered": report.original_coverage.get(
                "mapped_child_brands_covered", 0
            ),
            "total_original_companies_covered": report.original_coverage.get(
                "total_original_companies_covered", 0
            ),
            "original_list_total": report.original_coverage.get("original_list_total", 0),
            "jobs_fetched": sum(item.fetched_count for item in report.results),
            "normalized_jobs": len(report.normalized_jobs),
            "jobs_retained": len(report.jobs),
            "eligible_student_jobs": len(report.jobs),
            "scan_health_counts": report.source_health_summary(),
            "exclusion_counts": exclusion_counts,
            "database_inserts": successful_saves,
            "existing_duplicates": skipped_existing,
            "database_failures": failed_saves,
            "coverage_report_path": output_paths["coverage_md"],
            "ranked_results_path": output_paths["ranked_json"],
            "diagnostics_path": output_paths["diagnostics_json"] if diagnostics is not None else None,
            "diagnostics": diagnostics,
            "scan_runtime_seconds": round(time.monotonic() - scan_started, 3),
        }
        if processing_summary is not None:
            self.company_careers_summary["freshness"] = dict(processing_summary)
            self.company_careers_summary["date_parse_error_count"] = len(
                date_parse_failures
            )
            self.company_careers_summary["date_parse_failures"] = date_parse_failures
            self.company_careers_summary["date_diagnostic_counts"] = (
                date_diagnostic_counts
            )

        print(
            "  [SUMMARY] Company careers legacy local-DB persistence: "
            f"{successful_saves} saved, {skipped_existing} skipped, "
            f"{failed_saves} failed, coverage report: {output_paths['coverage_json']}"
        )
        print(f"  [SUMMARY] Coverage summary: {output_paths['coverage_md']}")
        print(f"  [SUMMARY] Failure summary: {output_paths['failures_json']}")
        print(f"  [SUMMARY] Ranked review: {output_paths['ranked_json']}")
        if diagnostics is not None:
            print(f"  [SUMMARY] Search diagnostics: {output_paths['diagnostics_json']}")
        return results
    
    def _initialize_scrapers_sync(self):
        """Initialize scrapers synchronously with proper error handling"""
        if "linkedin" in self.scrapers:
            print("[INIT] Initializing LinkedIn scraper (sync mode)...")
            try:
                # Use the sync version of the Playwright-based scraper
                from src.scraper.search.linkedin_scraper.scraper import LinkedInScraperSync
                self.linkedin_scraper = LinkedInScraperSync(headless=True)
                print("[SUCCESS] LinkedIn scraper initialized (Playwright sync)")
            except Exception as e:
                print(f"[ERROR] Failed to initialize LinkedIn scraper: {e}")
                self.linkedin_scraper = None
    
    def search_jobs(self) -> List[Dict[str, Any]]:
        """
        Execute the complete job search pipeline using direct scrapers.
        
        Returns:
            List of job postings with complete details
        """
        start_time = time.time()
        print("[START] Starting job search pipeline...")
        all_results = []
        
        # Initialize scrapers if not already done
        if self.linkedin_scraper is None:
            self._initialize_scrapers_sync()
        
        # LinkedIn scraping
        if "linkedin" in self.scrapers and self.linkedin_scraper:
            print(f"\n[SITE] Searching LinkedIn jobs...")
            
            for location in self.locations:
                print(f"  [LOCATION] Location: {location}")
                
                try:
                    # Collect job links using LinkedIn scraper
                    print(f"  [SEARCH] Searching LinkedIn for: {self.keywords}")
                    
                    # Calculate number of pages based on max_jobs_per_site
                    # Assuming ~25 jobs per page, calculate pages needed
                    max_pages = max(1, (self.max_jobs_per_site + 24) // 25)
                    print(f"  [PAGES] Will scrape {max_pages} page(s) to get up to {self.max_jobs_per_site} jobs")
                    
                    job_links = self.linkedin_scraper.collect_job_links(
                        keywords=self.keywords,
                        location=location,
                        max_pages=max_pages
                    )
                    
                    print(f"  [LINKS] Found {len(job_links)} job links")
                    
                    # Limit the number of jobs
                    if len(job_links) > self.max_jobs_per_site:
                        job_links = job_links[:self.max_jobs_per_site]
                        print(f"  [LIMIT] Limited to {self.max_jobs_per_site} jobs")
                    location_results = []
                    successful_saves = 0
                    skipped_existing = 0
                    failed_scrapes = 0
                    
                    for i, job_url in enumerate(job_links):
                        print(f"  [SCRAPE] Processing job {i+1}/{len(job_links)}: {job_url}")
                        
                        # Check if job already exists in database
                        if self.db and self.db.job_exists(source_url=job_url):
                            print(f"    ⏭️  Job already exists in database, skipping...")
                            skipped_existing += 1
                            continue
                        
                        try:
                            job_details = self.linkedin_scraper.get_job_details(job_url)
                            if job_details:
                                # Add metadata
                                job_details['source'] = 'linkedin'
                                job_details['source_url'] = job_url
                                job_details['scraped_at'] = time.strftime("%Y-%m-%d %H:%M:%S")
                                if self.db:
                                    feedback = self.db.add_job_with_immediate_feedback(job_details)
                                    if feedback["success"]:
                                        successful_saves += 1
                                        print(f"    💾 {feedback['message']} ({feedback['duration_ms']}ms)")
                                    else:
                                        print(f"    ⚠️  {feedback['message']} ({feedback['duration_ms']}ms)")
                                        failed_scrapes += 1
                                else:
                                    # If no database, add to results for JSON output
                                    location_results.append(job_details)
                                
                                job_title = job_details.get('job_title', job_details.get('title', 'N/A'))
                                company_name = job_details.get('company_name', job_details.get('company', 'N/A'))
                                print(f"    ✅ {job_title} at {company_name}")
                            else:
                                print(f"    ❌ Failed to get job details")
                                failed_scrapes += 1
                        except Exception as e:
                            print(f"    ❌ Error getting job details: {str(e)}")
                            failed_scrapes += 1
                        
                        # Small delay between requests to avoid rate limiting
                        time.sleep(2)
                    
                    # Print summary for this location
                    print(f"  [SUMMARY] Location {location}: {successful_saves} saved, {skipped_existing} skipped, {failed_scrapes} failed")
                    
                    # For reporting purposes, create fake result entries for saved jobs
                    if self.db and successful_saves > 0:
                        # Add placeholder results to represent saved jobs
                        location_results = [{"saved": True}] * successful_saves
                    
                    all_results.extend(location_results)
                    print(f"  [SUCCESS] Found {len(location_results)} jobs in {location}")
                    
                except Exception as e:
                    print(f"  [ERROR] Error searching LinkedIn in {location}: {str(e)}")
                
                # Delay between locations
                time.sleep(3)
            
            print(f"  [TOTAL] LinkedIn total: {len([r for r in all_results if r.get('source') == 'linkedin'])} jobs")

        if "company_careers" in self.scrapers:
            all_results.extend(self._search_company_careers())

        # Only save JSON if database is not used or explicitly requested
        if not self.use_database and all_results:
            output_file = (
                self.company_careers_output_paths.get("jobs_json")
                if self.company_careers_output_paths
                else os.path.join(self.output_dir, f"job_postings_{time.strftime('%Y%m%d_%H%M%S')}.json")
            )
            
            print(f"\n💾 Saving {len(all_results)} job postings to {output_file}")
            with open(output_file, 'w', encoding='utf-8') as f:
                json.dump(all_results, f, indent=2, ensure_ascii=False)
        elif self.use_database:
            print(f"\n💾 Jobs saved to database only (no JSON output)")
        
        print(f"✅ Job search completed. Found {len(all_results)} job postings!")
        if self.db:
            stats = self.db.get_stats()
            print(f"\n📊 Final Database Statistics:")
            print(f"  Total jobs in database: {stats['total_jobs']}")
            print(f"  Jobs by source:")
            for source in stats['by_source']:
                print(f"    - {source['source']}: {source['count']} jobs")
            print(f"  Top companies:")
            for company in stats['top_companies'][:3]:
                print(f"    - {company['company']}: {company['count']} jobs")
        
        # Display session summary
        print(f"\n📈 Session Summary:")
        print(f"  Jobs scraped this session: {len(all_results)}")
        print(f"  Total processing time: {time.time() - start_time:.1f} seconds")
        if all_results:
            print(f"  Average time per job: {(time.time() - start_time) / len(all_results):.1f} seconds")
        
        # Close scrapers and database
        if self.linkedin_scraper:
            try:
                self.linkedin_scraper.close()
            except:
                pass
        
        if self.db:
            try:
                self.db.close()
            except:
                pass
        
        return all_results
    

def build_student_pipeline(
    args: argparse.Namespace,
    scanner: Any,
    candidate_profile: CandidateProfile | None,
    freshness_runtime: FreshnessRuntime | None = None,
    as_of: datetime | None = None,
    *,
    use_database: bool = False,
) -> JobSearchPipeline:
    """Configure the same student filtering, ranking and lifecycle hooks for both CLIs."""
    from functools import partial
    from src.scraper.company_careers.student_roles import (
        build_student_job_filter,
        build_student_location_filter,
        build_student_search_diagnostics,
        student_search_query,
        write_student_ranked_jobs_artifacts,
    )

    return JobSearchPipeline(
        keywords=student_search_query(args.include_new_grad),
        locations=args.locations,
        job_type="internship",
        experience_level="entry",
        max_jobs_per_site=args.max_jobs,
        scrapers=["company_careers"],
        use_database=use_database,
        company_careers_scanner=scanner,
        company_careers_job_filter=build_student_job_filter(
            include_new_grad=args.include_new_grad,
            candidate_profile=candidate_profile,
        ),
        company_careers_location_filter=build_student_location_filter(
            locations=args.locations,
            allow_international=bool(
                candidate_profile and candidate_profile.allows_international
            ),
        ),
        company_careers_ranked_writer=partial(
            write_student_ranked_jobs_artifacts,
            include_new_grad=args.include_new_grad,
            candidate_profile=candidate_profile,
            freshness_by_key=(
                freshness_runtime.annotations if freshness_runtime else None
            ),
            retention_policy=(
                freshness_runtime.config.retention if freshness_runtime else None
            ),
            now=as_of,
        ),
        company_careers_report_processor=(
            freshness_runtime.process_report if freshness_runtime else None
        ),
        company_careers_diagnostics_builder=partial(
            build_student_search_diagnostics,
            candidate_profile=candidate_profile,
        ),
    )
