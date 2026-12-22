#!/bin/bash
set -euo pipefail
source "$(dirname "$0")/common.sh"
ci_run 'Desktop TypeScript and policy tests' 600 npm --prefix desktop ci --ignore-scripts
ci_run 'Desktop typecheck' 180 npm --prefix desktop run typecheck
ci_run 'Desktop tests' 180 npm --prefix desktop test
ci_run 'Desktop dependency audit' 180 npm --prefix desktop audit --audit-level=high
case "$(uname -s)" in
  MINGW*|MSYS*|CYGWIN*)
    # The scan compares exact file contents and a Windows checkout rewrites line endings; the Linux lane of the same
    # workflow scans the same commit.
    printf 'SKIP Desktop privacy scan (runs in the Linux lane; a Windows checkout changes line endings)\n' ;;
  *) # The full-tree scan cost grows with the tracked tree: 77s on the
     # 2026-12-13 macOS runner and ~300s on a loaded host by 2026-12-22. Keep
     # a generous wall-clock budget so a cold macOS runner is not killed at the
     # old 120s boundary; the scan itself and every gate stay unchanged.
     ci_run 'Desktop privacy scan' 420 python3 scripts/privacy_check.py ;;
esac
