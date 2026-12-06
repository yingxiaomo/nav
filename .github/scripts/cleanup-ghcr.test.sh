#!/usr/bin/env bash
# Run offline with bash .github/scripts/cleanup-ghcr.test.sh.
set -euo pipefail

script="$(dirname "$0")/cleanup-ghcr.sh"

fixture_digest() { printf 'sha256:%064d' "$1"; }

gh() {
  local id created tags
  if [[ "$*" == *' -X DELETE '* ]]; then
    printf 'DELETE %s\n' "${*: -1}" >&2
    return
  fi
  # 1 is a grace-only untagged index, 2 is protected, and 3 takes the KEEP slot.
  for id in 1 2 3 {5..10}; do
    created=2000-01-01T00:00:00Z
    tags=
    case $id in
      1) created=$(date -u +%Y-%m-%dT%H:%M:%SZ) ;;
      2) tags=latest ;;
      3) created=2001-01-01T00:00:00Z; tags=kept-sha ;;
      7) tags=expired-sha ;;
    esac
    printf '%s\t%s\t%s\t%s\n' "$created" "$id" "$(fixture_digest "$id")" "$tags"
  done
}

curl() {
  local refs id separator
  case "${*: -1}" in
    */token\?*) printf '{"token":"fixture"}\n'; return ;;
  esac
  case "${*: -1}" in
    *"$(fixture_digest 1)") refs=(4) ;;
    *"$(fixture_digest 2)") refs=(6) ;;
    *"$(fixture_digest 4)") refs=(5) ;;
    *"$(fixture_digest 6)")
      printf '{"schemaVersion":2,"mediaType":"application/vnd.oci.image.manifest.v1+json","config":{},"layers":[],"subject":{"digest":"%s"}}\n' "$(fixture_digest 10)"
      return
      ;;
    *"$(fixture_digest 3)"|*"$(fixture_digest 5)"|*"$(fixture_digest 10)")
      case "${*: -1}:${MISSING_CHILD:-}" in
        *"$(fixture_digest 5):1") return 22 ;;
        *"$(fixture_digest 5):2") printf '{"schemaVersion":2,"manifests":null}\n'; return ;;
      esac
      # 8 and 9 have version records but are referenced solely as config and layer blobs.
      printf '{"schemaVersion":2,"config":{"digest":"%s"},"layers":[{"digest":"%s"}]}\n' "$(fixture_digest 8)" "$(fixture_digest 9)"
      return
      ;;
    *) return 22 ;;
  esac
  printf '{"schemaVersion":2,"manifests":['
  separator=
  for id in "${refs[@]}"; do
    printf '%s{"digest":"%s"}' "$separator" "$(fixture_digest "$id")"
    separator=,
  done
  printf ']}\n'
}

export -f fixture_digest gh curl
export GH_TOKEN=fixture
output=$(DRY_RUN=1 bash "$script" fixture nav 1)
expected=$(for id in 9 8 7; do printf 'ID=%s\n' "$id"; done)
[[ $(grep -o 'ID=[0-9]*' <<< "$output") == "$expected" ]] || { printf '%s\n' "$output"; exit 1; }
for failure in 1 2; do
  output=$(DRY_RUN=0 MISSING_CHILD=$failure bash "$script" fixture nav 1 2>&1)
  [[ "$output" == *"::warning::"* && "$output" != *"DELETE "* && "$output" != *"ID="* ]] || { printf '%s\n' "$output"; exit 1; }
done
printf 'Offline GHCR retention checks passed.\n'
