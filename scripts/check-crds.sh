#!/usr/bin/env bash
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
diff -ru "$root/config/crd/bases" "$root/charts/alidade/crds"
