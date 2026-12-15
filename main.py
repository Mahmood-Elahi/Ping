"""Ping job discovery CLI."""

import argparse
import sys

from src.utils.job_search_pipeline import JobSearchPipeline


def parse_arguments():
    """Parse command line arguments."""
    parser = argparse.ArgumentParser(
        description="Search LinkedIn and company careers sites",
        formatter_class=argparse.ArgumentDefaultsHelpFormatter,
    )

    # Create subparsers for different commands
    subparsers = parser.add_subparsers(dest="command", help="Commands")

    # Search command
    search_parser = subparsers.add_parser("search", help="Search for jobs")
    search_parser.add_argument(
        "keywords",
        help='Job title or keywords to search for (e.g., "Python Developer, Mechanical Engineer")',
    )
    search_parser.add_argument(
        "-l",
        "--locations",
        nargs="+",
        default=["Remote"],
        help='Locations to search in (e.g., "New York" "London" "Remote")',
    )
    search_parser.add_argument(
        "-t",
        "--job-type",
        default="full-time",
        choices=["full-time", "part-time", "contract", "internship", "any"],
        help="Type of job",
    )
    search_parser.add_argument(
        "-e",
        "--experience",
        default="mid-level",
        choices=["entry", "mid-level", "senior", "any"],
        help="Experience level required",
    )
    search_parser.add_argument(
        "-m",
        "--max-jobs",
        type=int,
        default=3,
        help="Maximum number of jobs to fetch per site and location",
    )
    search_parser.add_argument(
        "-o", "--output-dir", default="jobs", help="Directory to save results"
    )
    search_parser.add_argument(
        "--scrapers",
        nargs="+",
        choices=["linkedin", "company_careers"],
        default=["linkedin"],
        help="Scrapers to use",
    )
    return parser.parse_args()


def main():
    """Main function to run the job search CLI."""
    args = parse_arguments()

    if args.command == "search":
        print(f"\n🔎 Searching for: {args.keywords}")
        print(f"📍 Locations: {', '.join(args.locations)}")
        print(f"💼 Job type: {args.job_type}")
        print(f"📊 Experience level: {args.experience}")
        print(f"🔢 Max jobs per site/location: {args.max_jobs}")
        print(f"🧭 Scrapers: {', '.join(args.scrapers)}")

        try:
            pipeline = JobSearchPipeline(
                keywords=args.keywords,
                locations=args.locations,
                job_type=args.job_type,
                experience_level=args.experience,
                max_jobs_per_site=max(1, args.max_jobs // len(args.scrapers)),
                scrapers=args.scrapers,
                output_dir=args.output_dir,
            )

            pipeline.search_jobs()
            print("\n✅ Job search completed successfully!")

        except Exception as e:
            print(f"\n❌ Error: {str(e)}")
            return 1

    else:
        print("❌ No command specified. Use --help for usage information.")
        return 1

    return 0


if __name__ == "__main__":
    sys.exit(main())
