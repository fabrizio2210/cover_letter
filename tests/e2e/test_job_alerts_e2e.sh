#!/usr/bin/env bash
# E2E test: Job Alert creation, scheduled digest, new/retired diffing, and
# retry-safe state updates.
#
# Usage:
#   bash tests/e2e/test_job_alerts_e2e.sh
#   bash tests/e2e/test_job_alerts_e2e.sh --keep

set -eux

KEEP=${1:-}
. "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/common.sh"
COMPOSE="docker compose -f $COMPOSE_FILE"

teardown() {
  if [[ "$KEEP" != "--keep" ]]; then
    e2e_cleanup_compose 1 mongo api redis alerter
  else
    e2e_dump_compose_logs mongo api redis alerter
  fi
}
trap teardown EXIT

$COMPOSE up -d mongo redis
$COMPOSE up -d api
e2e_prepare_artifacts
e2e_export_stack_env

e2e_run_python tests/e2e/check_job_alerts.py seed
e2e_run_python tests/e2e/check_job_alerts.py create

e2e_run_python tests/e2e/check_job_alerts.py prepare-new
$COMPOSE run --rm --no-deps alerter --once
e2e_run_python tests/e2e/check_job_alerts.py verify-new

# The alert advanced into the future, so a second tick must not duplicate mail.
$COMPOSE run --rm --no-deps alerter --once
e2e_run_python tests/e2e/check_job_alerts.py verify-no-email

e2e_run_python tests/e2e/check_job_alerts.py prepare-retire
$COMPOSE run --rm --no-deps alerter --once
e2e_run_python tests/e2e/check_job_alerts.py verify-retire

# Retirement must not be reported twice on the next tick.
$COMPOSE run --rm --no-deps alerter --once
e2e_run_python tests/e2e/check_job_alerts.py verify-no-email

echo "[e2e] Suite job_alerts PASSED"
