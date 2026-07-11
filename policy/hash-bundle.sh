#!/usr/bin/env bash
# Regenerate policy/BUNDLE_HASH.txt — run after any .rego change.
set -euo pipefail
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
find "$SCRIPT_DIR" -name "*.rego" | sort | while IFS= read -r f; do
    sha256sum "$f"
done | sha256sum | awk '{print $1}' > "$SCRIPT_DIR/BUNDLE_HASH.txt"
echo "Bundle hash: $(cat "$SCRIPT_DIR/BUNDLE_HASH.txt")"
