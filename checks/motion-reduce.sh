#!/usr/bin/env bash
# check: motion-reduce
# born: 2026-12-01
# failure: registry items transitioned colour with no motion-reduce:transition-none, so gx fuzz measured colour contrast mid-transition (issue 39)
# rule: each registry class string with a transition utility holds motion-reduce:<same variants>transition-none
set -euo pipefail
root="$(git rev-parse --show-toplevel)"
cd "$root"
if ! go run ./internal/build/motioncheck registry; then
  echo "rule: a registry transition needs motion-reduce:<same variants>transition-none in the same class string" >&2
  exit 1
fi
