#!/usr/bin/env bash
# Fails if the number of TypeScript errors exceeds the committed baseline.
# Lower .tsc-baseline as errors are fixed; never raise it.
# NOTE: use tsconfig.app.json — the root tsconfig.json has files:[] and checks nothing.
set -uo pipefail
cd "$(dirname "$0")/.."
baseline=$(tr -dc '0-9' < .tsc-baseline)
count=$(npx tsc -p tsconfig.app.json --noEmit 2>&1 | grep -c "error TS" || true)
echo "TypeScript errors: ${count} (baseline ${baseline})"
if [ "${count}" -gt "${baseline}" ]; then
  echo "::error::TypeScript errors increased above the baseline. Fix the new errors."
  exit 1
fi
if [ "${count}" -lt "${baseline}" ]; then
  echo "Errors decreased - please lower .tsc-baseline to ${count}."
fi
