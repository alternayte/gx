#!/usr/bin/env bash
# check: e2e
# born: 2026-10-03
# failure: a browser test fails in the example app
# rule: every spec file passes in its own process; the known playwright-core
# previewUpdated teardown race is ignored only when no test failed
#
# usage: run.sh                      every *.spec.ts
#        run.sh a.spec.ts b.spec.ts  the named spec files
#        run.sh --except a.spec.ts   every *.spec.ts but the named ones
# A CI shard names its spec files and the last shard runs the rest with
# --except, so a new spec file always runs in some shard.
set -uo pipefail
cd "$(dirname "$0")"
except=false
if [ "${1:-}" = "--except" ]; then
  except=true
  shift
fi
for f in "$@"; do
  if [ ! -f "$f" ]; then
    echo "e2e: no spec file $f" >&2
    exit 2
  fi
done
specs=()
if [ "$#" -eq 0 ] || $except; then
  for f in *.spec.ts; do
    skip=false
    for x in "$@"; do
      if [ "$f" = "$x" ]; then
        skip=true
      fi
    done
    if ! $skip; then
      specs+=("$f")
    fi
  done
else
  specs=("$@")
fi
log=""
code=0
for f in "${specs[@]}"; do
  start=$SECONDS
  out="$(bash record.sh "$f" 2>&1)"
  rc=$?
  printf '%s\n' "$out"
  echo "e2e: $f took $((SECONDS - start))s"
  log+="$out"$'\n'
  if [ "$rc" -ne 0 ]; then
    code="$rc"
  fi
done
if [ "$code" -eq 0 ]; then
  exit 0
fi
if ! grep -qE '\(fail\)' <<<"$log" && grep -q 'Cannot find object to "previewUpdated"' <<<"$log"; then
  echo "e2e: ignored the playwright-core previewUpdated teardown race"
  exit 0
fi
exit "$code"
