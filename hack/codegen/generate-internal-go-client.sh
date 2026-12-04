#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
## Using `internalclient` name instead of `internal` because Go hides packages with `internal` in their names
export CLIENT_PATH="pkg/client/internalclient"
export CONFIG="${SCRIPT_DIR}/internal-go-client-config.yaml"

"${SCRIPT_DIR}/generate-go-client.sh"