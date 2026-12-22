#!/usr/bin/env bash
# Export a firm-ops and a build-hub workspace and check both bundles with the
# OKF 0.3 reference tools at a pinned commit: the conformance checker
# (validate.py --strict, where a warning fails too) and a trust cross-check
# against the reference parser (okf_validate.py over document.py). The
# workspaces hold what OKF 0.3 reads differently from 0.2: bundle metadata on
# the root index.md, a lens verdict beside a review, a `team:` verifier, and a
# deprecated entity another one supersedes. CI runs it informationally.
#
#   parity/tools/okf_reference.sh <khub binary> <dir holding validate.py and document.py>
set -euo pipefail

khub=$(cd "$(dirname "$1")" && pwd)/$(basename "$1")
ref=$(cd "$2" && pwd)
tools=$(cd "$(dirname "$0")" && pwd)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
export KHUB_ACTOR=process:okf-reference KHUB_SESSION=

mkdir "$work/firm-ops" "$work/build-hub"
(
  cd "$work/firm-ops"
  "$khub" init firm-ops .
  printf -- '---\ntitle: Acme engagement\nlicense: CC-BY-4.0\n---\n' > index.md
  "$khub" add client --name "Acme Corp" --industry manufacturing
  "$khub" add person --name "Dana Lee" --role partner
  "$khub" add project --title "Acme Diagnostic" --client acme-corp --owner dana-lee
  "$khub" verify acme-diagnostic --by human:reviewer
  "$khub" verify acme-corp --by team:delivery
  # A lens verdict as `khub review --record` writes it, by a person: the
  # bundle must not let a reader count it as a review.
  printf -- '---\ntype: person\nname: Sam Okafor\nrole: analyst\ncreated: 2026-01-15\nverified:\n- {by: human:dana, at: 2026-01-16T00:00:00Z, lens: single, verdict: pass, rev: 15dfd18b9df0, q: 651318ff2db7}\n---\n' \
    > identity/team/sam-okafor.md
  "$khub" reindex
) >/dev/null
(
  cd "$work/build-hub"
  "$khub" init build-hub .
  "$khub" add component --title Search --kind service --description "Finds documents"
  "$khub" add component --title Storage --kind service
  "$khub" add component --title "Old search" --kind service
  "$khub" link cmp-search depends_on cmp-storage
  "$khub" link cmp-search supersedes cmp-old-search
  "$khub" edit cmp-old-search status deprecated
  "$khub" add requirement --title "Answers fast" --kind functional --realized_in cmp-search
  "$khub" verify req-answers-fast --by process:ci
) >/dev/null

py() { uv run --no-project --with pyyaml==6.0.3 python -I "$@"; }
status=0
for ws in firm-ops build-hub; do
  echo "== $ws"
  "$khub" -C "$work/$ws" export --okf "$work/$ws-bundle" >/dev/null
  "$khub" -C "$work/$ws" query --format json > "$work/$ws-query.json"
  py "$ref/validate.py" --strict "$work/$ws-bundle" || status=1
  py "$tools/okf_validate.py" "$work/$ws-bundle" "$ref" "$work/$ws-query.json" || status=1
done
exit "$status"
