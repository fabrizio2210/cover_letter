#!/usr/bin/env python3
"""Idempotently rebuild materialized top-job lists for every user database."""

from __future__ import annotations

import argparse
import os
import sys

from pymongo import MongoClient

from src.python.ai_scorer.top_jobs import (
    DEFAULT_TOP_JOBS_LIMIT,
    rebuild_all_top_job_lists,
    resolve_top_jobs_limit,
)


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument(
        "--limit",
        default=os.environ.get("TOP_JOBS_LIMIT", str(DEFAULT_TOP_JOBS_LIMIT)),
        help="Maximum number of job ids per identity list (default: TOP_JOBS_LIMIT or 100)",
    )
    parser.add_argument(
        "--mongo-host",
        default=os.environ.get("MONGO_HOST", "mongodb://localhost:27017/"),
        help="MongoDB connection URI (default: MONGO_HOST)",
    )
    parser.add_argument(
        "--global-db",
        default=os.environ.get("DB_NAME", "cover_letter_global"),
        help="Global database name (default: cover_letter_global)",
    )
    args = parser.parse_args(argv)

    limit = resolve_top_jobs_limit(args.limit)
    client = MongoClient(args.mongo_host)
    try:
        summary = rebuild_all_top_job_lists(
            client,
            limit=limit,
            global_db_name=args.global_db,
        )
    finally:
        client.close()

    print(
        "Backfilled top job lists: "
        f"databases={summary['databases']} identities={summary['identities']} "
        f"lists={summary['lists']} limit={limit}"
    )
    return 0


if __name__ == "__main__":
    sys.exit(main())
