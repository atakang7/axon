#!/usr/bin/env bash
# no_machine.sh < jobs.json: "again=true" when the only thing wrong with a test
# run is that GitHub had no machine for some of its jobs. jobs.json is GitHub's
# list of the run's jobs. A test that really failed is never run again.
set -euo pipefail
jq -r '
  [.jobs[] | select(.conclusion != "success" and .conclusion != "skipped")]
  | "again=\(length > 0 and all(.[]; .conclusion == "cancelled" and (.steps | length) == 0 and (.runner_name // "") == ""))"'
