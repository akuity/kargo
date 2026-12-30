#!/usr/bin/env bash
set -euo pipefail

# Lists the resource types of api/v1alpha1: base types, which hold
# metav1.ObjectMeta, and list types, which hold metav1.ListMeta. For each, it
# tells whether it is a CRD (marked +kubebuilder:object:root=true) and whether
# swagger.json defines it, so whether the generated client has a model of it
# to override. Run from anywhere; needs jq (set JQ to override).

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../../.." && pwd)"
API_DIR="${REPO_ROOT}/api/v1alpha1"
SWAGGER="${REPO_ROOT}/swagger.json"
JQ="${JQ:-jq}"

printf "%-34s %-26s %-5s %-4s %s\n" FILE TYPE KIND CRD SWAGGER
for file in "${API_DIR}"/*.go; do
  case "$(basename "$file")" in
    *_test.go|zz_generated*) continue ;;
  esac
  # Each struct holding metadata within its first few lines, with its kind.
  awk '
    /^type [A-Z][A-Za-z0-9]* struct/ { name = $2; line = 0 }
    name != "" && line++ < 6 && /metav1\.(ObjectMeta|ListMeta)/ {
      print name, ($0 ~ /ListMeta/ ? "list" : "base")
      name = ""
    }
  ' "$file" |
  while read -r type kind; do
    # A root marker counts for the first type declared after it.
    crd=$(awk -v type="$type" '
      /\+kubebuilder:object:root=true/ { marked = 1 }
      /^type / { if (marked && $2 == type) { print "yes"; exit } marked = 0 }
    ' "$file")
    in_swagger=$("$JQ" --arg type "$type" '.definitions | has($type)' "$SWAGGER")
    printf "%-34s %-26s %-5s %-4s %s\n" \
      "$(basename "$file")" "$type" "$kind" "${crd:-no}" "$in_swagger"
  done
done | sort -k1,1 -k3,3
