#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
trap 'mkdir -p .state/evidence; bash hack/demo-status.sh > .state/evidence/debug.log 2>&1 || true; tail -n 100 .state/evidence/debug.log >&2' ERR
bash hack/demo-up.sh
bash hack/demo-verify.sh
