#!/usr/bin/env bash
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
cd "$repo_root"

docker build -t fabrizio2210/coverletter-ai-scorer-dev -f docker/x86_64/Dockerfile-ai-scorer-dev .
docker build -t fabrizio2210/coverletter-web-crawler-dev -f docker/x86_64/Dockerfile-web-crawler-dev .
docker build -t fabrizio2210/coverletter-crawler-ycombinator-dev -f docker/x86_64/Dockerfile-crawler-ycombinator-dev .
docker build -t fabrizio2210/coverletter-crawler-hackernews-dev -f docker/x86_64/Dockerfile-crawler-hackernews-dev .
docker build -t fabrizio2210/coverletter-crawler-ats-job-extraction-dev -f docker/x86_64/Dockerfile-crawler-ats-job-extraction-dev .
docker build -t fabrizio2210/coverletter-crawler-levelsfyi-dev -f docker/x86_64/Dockerfile-crawler-levelsfyi-dev .
docker build -t fabrizio2210/coverletter-crawler-4dayweek-dev -f docker/x86_64/Dockerfile-crawler-4dayweek-dev .
docker build -t fabrizio2210/coverletter-enrichment-ats-enrichment-dev -f docker/x86_64/Dockerfile-enrichment-ats-enrichment-dev .
docker build -t fabrizio2210/coverletter-enrichment-heuristic-careers-dev -f docker/x86_64/Dockerfile-enrichment-heuristic-careers-dev .
docker build -t fabrizio2210/coverletter-enrichment-retiring-jobs-dev -f docker/x86_64/Dockerfile-enrichment-retiring-jobs-dev .
docker build -t fabrizio2210/coverletter-api-dev -f docker/x86_64/Dockerfile-api-dev .
docker build -t fabrizio2210/coverletter-emailer-dev -f docker/x86_64/Dockerfile-emailer .
docker build -t fabrizio2210/coverletter-frontend-dev -f docker/x86_64/Dockerfile-frontend-dev .

docker compose \
  --env-file "${HOME}/.docker/coverletter-dev.env" \
  --file docker/lib/stack-dev.yml \
  up \
  --force-recreate \
  --remove-orphans \
  --renew-anon-volumes
