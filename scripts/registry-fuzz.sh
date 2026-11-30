#!/usr/bin/env bash
# gx fuzz on a new app that copies items of the registry with gx add
# (issue 27). It needs Chrome.
#
# usage: registry-fuzz.sh [--seed N] [--sets N] [--shard K/N] [item ...]
#   no item        each item of registry/items
#   item ...       the named items (and the items that they need)
#   --shard K/N    shard K of N: the items go to N shards by their number of
#                  components, largest first, each to the shard with the
#                  fewest components so far. The shards cover each item, so
#                  a new item always runs in one shard.
# The seed is 1 and the number of prop sets is 10 when not given, so a run
# repeats; another seed looks further.
set -euo pipefail
root="$(cd "$(dirname "$0")/.." && pwd)"
cd "$root"
seed=1
sets=10
shard=""
items=()
while [ "$#" -gt 0 ]; do
  case "$1" in
    --seed) seed="$2"; shift 2 ;;
    --sets) sets="$2"; shift 2 ;;
    --shard) shard="$2"; shift 2 ;;
    -*) echo "registry-fuzz: unknown flag $1" >&2; exit 2 ;;
    *) items+=("$1"); shift ;;
  esac
done
if [ -n "$shard" ] && [ "${#items[@]}" -gt 0 ]; then
  echo "registry-fuzz: give --shard or items, not both" >&2
  exit 2
fi
for item in ${items[@]+"${items[@]}"}; do
  if [ ! -f "registry/items/$item.json" ]; then
    echo "registry-fuzz: no registry item $item" >&2
    exit 2
  fi
done
if [ "${#items[@]}" -eq 0 ]; then
  k=1
  n=1
  if [ -n "$shard" ]; then
    k="${shard%/*}"
    n="${shard#*/}"
    if ! [[ "$k" =~ ^[0-9]+$ && "$n" =~ ^[0-9]+$ ]] || [ "$k" -lt 1 ] || [ "$k" -gt "$n" ]; then
      echo "registry-fuzz: --shard is K/N with 1 <= K <= N, not $shard" >&2
      exit 2
    fi
  fi
  while read -r item; do
    items+=("$item")
  done < <(
    for f in registry/items/*.json; do
      printf '%s %s\n' "$(grep -c '"path": "[^"]*\.gx"' "$f" || true)" "$(basename "$f" .json)"
    done | sort -k1,1nr -k2,2 | awk -v n="$n" -v k="$k" '{
      min = 0
      for (i = 1; i < n; i++) if (load[i] < load[min]) min = i
      load[min] += $1
      if (min == k - 1) print $2
    }'
  )
fi
echo "registry-fuzz: ${items[*]}"
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT
go build -o "$tmp/gx" ./cmd/gx
"$tmp/gx" init --adapter datastar --module example.com/demo --replace "$root" --registry "$root/registry" "$tmp/demo" >/dev/null
for item in "${items[@]}"; do
  "$tmp/gx" add "$item" "$tmp/demo" >/dev/null
done
GOFLAGS=-mod=mod "$tmp/gx" fuzz --seed "$seed" --sets "$sets" --app "$tmp/demo"
