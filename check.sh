#!/usr/bin/env bash
# The repo's verification oracle. Run by the turn-end Stop gate; exit 0 means the
# work is verified. Slow or model-invoking checks belong in check-full.sh.
# Authoring guide for the managed checks: steer check guide
set -euo pipefail

root="$(cd "$(dirname "$0")" && pwd)"

steer="${STEER_BIN:-$(command -v steer || true)}"
if [ -z "$steer" ]; then
  echo "check.sh: steer was not found; install it or set STEER_BIN to its path" >&2
  exit 1
fi

cd "$root/cli"

unformatted="$(gofmt -l . ../scripts)"
if [ -n "$unformatted" ]; then
  echo "gofmt: needs formatting:" >&2
  echo "$unformatted" >&2
  exit 1
fi

go build ./...
go vet ./...
# No Windows binary ships, so this is the only compile of the Windows build-tag files.
GOOS=windows GOARCH=amd64 go vet ./...
# Unused unexported code. The matrix merges both targets with the e2e tag, so an
# identifier is reported only when no configuration that builds its file uses it.
go tool staticcheck -checks U1000 -matrix ./... <<'EOF'
default: -tags e2e
windows: GOOS=windows GOARCH=amd64 -tags e2e
EOF
# Known vulnerabilities in the toolchain and the modules the code reaches; reads vuln.go.dev.
# A finding, or a govulncheck that cannot run, warns and does not fail the run.
go tool govulncheck ./... || echo "check.sh: warning: govulncheck reported a finding or could not run (exit $?)" >&2
go test ./...
# The built binary end to end, in throwaway homes with stub reviewer CLIs.
go test -tags e2e ./e2e/...

cd "$root"
# The shipped binaries as build.sh writes them, into a scratch directory.
built="$(mktemp -d)"
trap 'rm -rf "$built"' EXIT
VERSION=check-build BIN_DIR="$built" cli/build.sh >/dev/null
python3 scripts/check-binaries.py --bin-dir "$built" --version check-build \
  --commit "$(git rev-parse --short=7 HEAD)"
python3 tests/test_check_binaries.py
python3 scripts/third-party-licenses.py --bin-dir "$built"
python3 tests/test_third_party_licenses.py
# Release preparation tools use fixture repositories and fake reviewer replies.
python3 tests/test_release_tools.py
python3 tests/test_replay_reviewers.py
python3 tests/test_repair_rulings.py
python3 tests/test_ci_base.py
python3 tests/test_revert_moves.py
python3 tests/test_revert_rejudge.py
python3 tests/test_revert_cache.py
# The Claude Code mod: the validator's reading of its handlers, and its own tests.
python3 scripts/check-mod.py
status=0
"$steer" check exec --all || status=1
exit "$status"
