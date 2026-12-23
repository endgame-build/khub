#!/bin/bash
# `test && pass "…" || fail "…"` throughout: pass is a printf and never fails,
# so fail runs exactly when the test is false — the if-then-else it reads as.
# shellcheck disable=SC2015
# Cross-version compatibility smoke: a workspace OLD wrote must survive NEW.
#
#   parity/compat/smoke.sh <old-khub> <new-khub> [workdir] [--forward]
#
# For each preset (build-hub, firm-ops, and the parity collections preset
# preset-cells through --preset-source) OLD scaffolds and authors a small fixed
# set of entities and edges using only verbs and flags every version since
# 0.24.0 has carried, then edits a layer file and deletes a template and a
# singleton where the preset has them, so the upgrade has backups and
# re-provisioning to do. The tree is committed. NEW then previews, upgrades,
# upgrades again, reads the graph, and writes one edit.
#
# Assertions are exit codes, the upgrade JSON against the tree (backups named
# == backups present; git status scoped to what the report names; the
# entity files modified are exactly the ones `migrated` names; the journal
# gone), idempotence (the second
# upgrade reports nothing and moves nothing), and the read surface (entity and
# edge counts the authoring set fixed). With --forward, NEW authors and OLD
# reads. That half only reports. A miss prints WARN and never fails the run,
# because a format change NEW makes is one OLD cannot read by design.
#
# Before the upgrade, NEW reads a raw tree in Ossie as it is — the common
# case, a user who bumped the npm pin and never ran `upgrade`. When OLD knows
# `schema snapshot` (0.27 and later) it takes the snapshot, and NEW's
# `schema diff` must then report nothing pending.
#
# A tree whose entities still carry the retired `draft` key predates OKF 0.2
# and migrates. The upgrade rewrites exactly the entity files its `migrated`
# names, and the schema diff against OLD's snapshot prints an uncounted
# note, because the base block moved. The authoring vocabulary is
# read from the schema OLD resolves (build-hub 0.7.0 records an adr's choice
# in `decision`), never from `--version`.
#
# Where the binary has `review --record` (0.37.0 and later), the build-hub
# set also records one lens verdict. One OLD wrote before 0.38.0 sits in
# `verified`, so the tree migrates: validate names it before the upgrade,
# the report moves it to `x-khub-lenses`, and NEW then reads it as a pass.
#
# A tree OLD wrote before 0.36.0 carries its ontology in khub's own
# vocabulary. NEW refuses every raw read there with `schema_needs_upgrade`,
# and the upgrade rewrites it as an Ossie ontology with the original as
# `.khub/ontology.yaml.bak`, under `--no-schema` too, where a type's own
# `status` (0.27.0 to 0.30.0 ship one on adr, api and repo) is renamed to
# `state` first. The types that need it come from OLD's schema, so a tree
# whose rename went missing fails at the dry run.
#
# Env pinned exactly as parity/runner does: KHUB_PARITY_NOW, the git identity,
# GIT_CONFIG_GLOBAL/SYSTEM, TTY_COMPATIBLE=0 (every call is a pipe). Needs
# bash, git, jq and GNU find; it runs on the ubuntu leg only, by design.
# With no registry at hand, an OLD binary also comes from a release asset:
#   curl -sSL -o khub.tar.gz https://github.com/endgame-build/khub/releases/download/v0.29.0/khub_linux_amd64.tar.gz
#   (verify against checksums.txt beside it, then tar xzf khub.tar.gz khub)
set -uo pipefail

OLD=${1:?old khub binary}
NEW=${2:?new khub binary}
# A run given no workdir takes one of its own, so two runs never share a folder.
# It goes when every case passed and stays to look at when one failed.
WORK=${3:-$(mktemp -d "${TMPDIR:-/tmp}/khub-compat.XXXXXX")} || exit 1
[ $# -gt 2 ] || trap '[ $? -ne 0 ] || { cd / && rm -rf "$WORK"; }' EXIT
FORWARD=0
case "${4:-}" in --forward) FORWARD=1 ;; esac
REPO=$(cd "$(dirname "$0")/../.." && pwd)
PRESETSRC="$REPO/parity/corpus"

export KHUB_PARITY_NOW=2026-01-15 KHUB_SESSION=''
export GIT_AUTHOR_NAME=Parity GIT_AUTHOR_EMAIL=parity@example.com
export GIT_COMMITTER_NAME=Parity GIT_COMMITTER_EMAIL=parity@example.com
export GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_SYSTEM=/dev/null
export TTY_COMPATIBLE=0 NO_COLOR=1

OLDV=$("$OLD" --version) NEWV=$("$NEW" --version)
FAILED=0 CASES=0 WARNED=0 REPORT_ONLY=0
say() { printf '\n== %s\n' "$*"; }
pass() { CASES=$((CASES + 1)); printf '  ok   %s\n' "$1"; }
# note <text> — prints, never counts: a value a check cannot hold this run.
note() { printf '  ..   %s\n' "$1"; }
# base_moved: OLD and NEW embed different base blocks, so a schema diff
# against OLD's snapshot reports the move as pending (0.38.0 widened the OKF
# timestamp pattern and added the `supersedes` edge). OLD's base is read once,
# by old_base, in a tree OLD wrote: after the upgrade converts the ontology to
# Ossie, a binary before 0.36 cannot read the workspace, and a failed read
# would pass for "not moved". Run in a workspace.
OLD_BASE=
old_base() { OLD_BASE=$("$OLD" schema base --format json 2>/dev/null) || OLD_BASE=; }
base_moved() {
  local b
  [ -n "$OLD_BASE" ] || return 1
  b=$("$NEW" schema base --format json 2>/dev/null) || return 1
  [ "$OLD_BASE" != "$b" ]
}
fail() {
  CASES=$((CASES + 1))
  if [ "$REPORT_ONLY" = 1 ]; then WARNED=$((WARNED + 1)); printf '  WARN %s\n       %s\n' "$1" "${2:-}"
  else FAILED=$((FAILED + 1)); printf '  FAIL %s\n       %s\n' "$1" "${2:-}"; fi
}
# ok <want-exit> <label> <cmd...>  — runs, captures stdout to $OUT, asserts exit
OUT=
ok() {
  local want=$1 label=$2; shift 2
  OUT=$("$@" 2>"$WORK/stderr"); local got=$?
  if [ "$got" = "$want" ]; then pass "$label"; else fail "$label" "want exit $want got $got: $(head -c 300 "$WORK/stderr" "$WORK/stderr" 2>/dev/null | tail -c 300; echo "$OUT" | head -c 300)"; fi
}
# jq_eq <label> <filter> <expected>  — over $OUT
jq_eq() {
  local got; got=$(printf '%s' "$OUT" | jq -c "$2" 2>&1)
  if [ "$got" = "$3" ]; then pass "$1"; else fail "$1" "want $3 got $got"; fi
}
# status_within <label> <regex-of-allowed-paths>  — every porcelain line's path matches
status_within() {
  local bad; bad=$(git status --porcelain | awk '{print $2}' | grep -Ev "$2" || true)
  if [ -z "$bad" ]; then pass "$1"; else fail "$1" "unexpected: $(echo "$bad" | tr '\n' ' ')"; fi
}

rm -rf "$WORK"; mkdir -p "$WORK"
printf 'compat: OLD=%s (%s) NEW=%s (%s)\n' "$OLDV" "$OLD" "$NEWV" "$NEW"

# ---------------------------------------------------------------------------
# author <preset> <dir> <binary> [init-args...]: scaffold and write the fixed set
# with the given binary. Prints nothing; the caller asserts.
author() {
  local preset=$1 dir=$2 bin=$3; shift 3
  mkdir -p "$dir"; cd "$dir" || exit 1
  ok 0 "init $preset ($($bin --version))" "$bin" init "$preset" . "$@"
  local okf=0
  # Asked of the schema OLD resolved, never read from the file's text: the
  # ontology is khub's vocabulary before 0.36.0 and an Ossie document after.
  "$bin" schema show adr --format json 2>/dev/null |
    jq -e '[.fields[].name]|index("decision")!=null' >/dev/null 2>&1 && okf=1
  case $preset in
    build-hub)
      if [ "$okf" = 1 ]; then
        ok 0 "add repo"        "$bin" add repo --title "API" --repo acme/api
      else
        ok 0 "add repo"        "$bin" add repo --title "API" --repo acme/api --status active
      fi
      ok 0 "add component"   "$bin" add component --title "Public API" --kind service --repo rp-api
      ok 0 "add component"   "$bin" add component --title "Stripe" --kind external --stack Stripe
      ok 0 "add requirement" "$bin" add requirement --title "Pay by card" --kind functional
      if [ "$okf" = 1 ]; then
        ok 0 "add adr"         "$bin" add adr --title "Use Stripe" --decision accepted
        ok 0 "add adr --draft" "$bin" add adr --title "Drop Stripe" --decision proposed --draft
      else
        ok 0 "add adr"         "$bin" add adr --title "Use Stripe" --status accepted
        ok 0 "add adr --draft" "$bin" add adr --title "Drop Stripe" --status proposed --draft
      fi
      ok 0 "link realized_in" "$bin" link req-pay-by-card realized_in cmp-public-api
      ok 0 "link affects"     "$bin" link ad-2026-01-15-use-stripe affects cmp-public-api
      ok 0 "link depends_on"  "$bin" link cmp-public-api depends_on cmp-stripe
      ok 0 "link supersedes"  "$bin" link ad-2026-01-15-drop-stripe supersedes ad-2026-01-15-use-stripe
      if [ "$(printf '%s\n0.37.0\n' "$("$bin" --version)" | sort -V | head -1)" = "0.37.0" ]; then
        ok 0 "get requirement path" "$bin" get req-pay-by-card --format json
        local rpath; rpath=$(printf '%s' "$OUT" | jq -r .path)
        ok 0 "review prompt" "$bin" review --changed "$rpath" --format json
        printf '%s' "$OUT" | jq -c '.entities[0] as $e | {verdicts: [$e.lenses[0] | {id: $e.id, lens: .code, rev: $e.rev, q, verdict: "pass"}]}' > "$WORK/reply.json"
        ok 0 "review --record a lens verdict" "$bin" review --record "$WORK/reply.json" --by human:ana --format json
      fi
      AUTHORED=6 ANCHOR=cmp-public-api ANCHOR_EDGES=2 LINKED=req-pay-by-card STORAGE='^knowledge/' ;;
    firm-ops)
      ok 0 "add person"      "$bin" add person --name "Ada Lovelace" --role consultant
      ok 0 "add client"      "$bin" add client --name "Initech" --updated 2026-01-15
      ok 0 "add opportunity" "$bin" add opportunity --name "Initech platform" --stage prospect --client initech --owner ada-lovelace --updated 2026-01-15
      ok 0 "add project"     "$bin" add project --title "Initech build" --client initech --owner ada-lovelace --updated 2026-01-15
      ok 0 "add fragment --draft" "$bin" add fragment --title "Initech wants SSO" --stage raw --owner ada-lovelace --draft --body "Heard on the call."
      ok 0 "link origin_opportunity" "$bin" link initech-build origin_opportunity initech-platform
      ok 0 "link team"       "$bin" link initech-build team ada-lovelace
      ok 0 "link related"    "$bin" link initech-wants-sso related initech-build
      AUTHORED=5 ANCHOR=initech-build ANCHOR_EDGES=4 LINKED=initech-build STORAGE='^(opportunities|projects|meetings|transcripts|fragments|case-studies|partnerships|identity|clients)/' ;;
    preset-cells)
      ok 0 "add note"        "$bin" add note --title "Plain note"
      ok 0 "add card (json)" "$bin" add card --title "Json card"
      ok 0 "add sheet (yaml)" "$bin" add sheet --title "Yaml sheet"
      ok 0 "add dossier (folder)" "$bin" add dossier --title "Folder dossier"
      ok 0 "add repo (jsonl row)" "$bin" add repo --title "khub" --stack go
      ok 0 "add vendor (yaml row)" "$bin" add vendor --title "Neon"
      ok 0 "add account (json row)" "$bin" add account --title "Acme" --amount 12.5 --due 2026-02-01
      ok 0 "link related (row -> file)" "$bin" link repo/khub related plain-note
      ok 0 "link related (file -> row)" "$bin" link json-card related vendor/neon
      AUTHORED=7 ANCHOR=repo/khub ANCHOR_EDGES=1 LINKED=json-card STORAGE='^(notes|cards|sheets|dossiers|charter\.md|repos\.jsonl|vendors\.yaml|accounts\.json)' ;;
  esac
  # An entity file under a storage root that carries the retired `draft` key
  # means this tree migrates. Read from the files, not from khub, so the
  # upgrade report is checked against it rather than trusted.
  local legacy
  legacy=$(find . -type f ! -path './.git/*' ! -path './.khub/*' | sed 's|^\./||' | grep -E "$STORAGE" \
    | while read -r f; do if grep -qE '^[ -]*draft: |"draft": ' "$f"; then echo "$f"; fi; done)
  MIGRATES=0
  [ -n "$legacy" ] && MIGRATES=1
  # A lens verdict under `verified` (written before 0.38.0) migrates too.
  LENSED=0
  # shellcheck disable=SC2016 # an awk program, not a shell expansion
  find . -type f -name '*.md' ! -path './.git/*' ! -path './.khub/*' -print0 |
    xargs -0 awk 'FNR == 1 { key = "" } /^[^ -]/ { key = $1 } key == "verified:" && /^  lens: / { found = 1 } END { exit !found }' 2>/dev/null &&
    LENSED=1 MIGRATES=1
  return 0
}

# disturb: edits the OLD side makes so the upgrade has work to do.
disturb() {
  printf '\n# mine\n' >> .khub/storage.yaml
  sed -i.orig 's/^\(  stale_days: [0-9]*\).*/\1   # tuned/' .khub/config.yaml && rm -f .khub/config.yaml.orig
  [ -f .khub/templates/adr.yaml ] && rm .khub/templates/adr.yaml
  [ -f knowledge/arc42.md ] && rm knowledge/arc42.md
  return 0
}

backward() {
  local preset=$1; shift
  local dir="$WORK/back-$preset"
  say "$preset: $OLDV writes, $NEWV upgrades and reads"
  author "$preset" "$dir" "$OLD" "$@"
  old_base
  # The types whose own `status` holds a value outside the OKF lifecycle, as
  # OLD resolves them: `upgrade --no-schema` must rename each one to `state`.
  local own_status
  own_status=$("$OLD" schema --format json 2>/dev/null | jq -c '[.types[]
    | select(any(.fields[]?; .name=="status" and ((.enum // []) | any(. as $v | ["draft","stable","deprecated"] | index($v) | not))))
    | .name] | sort')
  [ -n "$own_status" ] || own_status='[]'
  disturb
  # OLD records the schema it wrote under, where it can (0.27+).
  local old_snapshot=0
  if [ "$(printf '%s\n0.27.0\n' "$OLDV" | sort -V | head -1)" = "0.27.0" ]; then
    ok 0 "OLD schema snapshot" "$OLD" schema snapshot --format json
    old_snapshot=1
  fi
  git init -q . && git add -A && git commit -qm "authored by $OLDV"
  local before_cfg; before_cfg=$(cat .khub/config.yaml)
  local singletons_glob='knowledge/arc42.md'

  # ---- read without upgrading: refused in khub's own vocabulary, else the common case
  local own_vocabulary=0
  grep -qE '^ontology:$' .khub/ontology.yaml && grep -qE '^  entities:' .khub/ontology.yaml && own_vocabulary=1
  if [ "$own_vocabulary" = 1 ]; then
    local calls=("validate" "check" "query" "get $ANCHOR --edges" "status") call
    [ "$old_snapshot" = 1 ] && calls+=("schema diff")
    for call in "${calls[@]}"; do
      # shellcheck disable=SC2086 # each entry is a command and its arguments
      ok 2 "raw tree: $call refuses" "$NEW" $call --format json
      jq_eq "raw tree: $call refuses as schema_needs_upgrade" '.error.code' '"schema_needs_upgrade"'
      jq_eq "raw tree: $call names khub upgrade" '.error.message|test("khub upgrade")' 'true'
    done
  else
    # Only a tree in khub's own vocabulary carries legacy entity shapes, so
    # this tree's reads pass as written, but for a lens verdict in
    # `verified`, which validate names until the upgrade moves it.
    if [ "$LENSED" = 1 ]; then
      ok 1 "raw tree: validate names the lens verdict" "$NEW" validate --format json
      jq_eq "raw tree: every error is a lens verdict upgrade moves" '[.errors[]|.field=="verified" and (.reason|test("khub upgrade"))]|unique' '[true]'
    else
      ok 0 "raw tree: validate" "$NEW" validate --format json
      jq_eq "raw tree: no errors" '.errors' '[]'
    fi
    ok 0 "raw tree: check" "$NEW" check --format json
    jq_eq "raw tree: check passed" '.passed' 'true'
    ok 0 "raw tree: query" "$NEW" query --format json
    jq_eq "raw tree: query sees the authored set" 'length' "$((AUTHORED + $(find . -path ./.git -prune -o -name '*.md' -print | grep -cE '^\./(knowledge/(prd|arc42)|charter)\.md$' || true)))"
    ok 0 "raw tree: get --edges" "$NEW" get "$ANCHOR" --edges --format json
    jq_eq "raw tree: anchor edges" '[.edges[]|select(.derived==false)]|length' "$ANCHOR_EDGES"
    ok 0 "raw tree: status" "$NEW" status --format json
    if [ "$old_snapshot" = 1 ]; then
      ok 0 "raw tree: schema diff against OLD's snapshot" "$NEW" schema diff --format json
      if base_moved; then
        note "the base block moved: schema diff reports pending=$(printf '%s' "$OUT" | jq -r .pending)"
      else
        jq_eq "raw tree: nothing pending across versions" '.pending' 'false'
      fi
    fi
  fi
  [ -z "$(git status --porcelain)" ] && pass "reads moved nothing" || fail "a read moved files" "$(git status --porcelain)"

  # ---- preview is pure
  ok 0 "upgrade --dry-run" "$NEW" upgrade --dry-run --format json
  jq_eq "dry-run says dry_run" '.dry_run' 'true'
  jq_eq "dry-run names the edited layer backup" '[.config[]|select(.backup!=null)|.backup]|index(".khub/storage.yaml.bak")!=null' 'true'
  printf '       plan: %s -> %s config=%s singletons=%s wire=%s index=%s\n' "$(printf '%s' "$OUT" | jq -r .version_from)" "$(printf '%s' "$OUT" | jq -r .version_to)" "$(printf '%s' "$OUT" | jq -c '[.config[]|.action+" "+.name]')" "$(printf '%s' "$OUT" | jq -c .singletons_created)" "$(printf '%s' "$OUT" | jq -c '[.wire[].action]')" "$(printf '%s' "$OUT" | jq -r .index)"
  [ -z "$(git status --porcelain)" ] && pass "dry-run moved nothing (git status clean)" || fail "dry-run moved files" "$(git status --porcelain)"
  [ -z "$(ls -d .khub/generated/upgrade-* 2>/dev/null)" ] && pass "dry-run left no journal" || fail "dry-run left a journal"
  # An ontology in khub's vocabulary is converted to Ossie even here, where
  # the workspace keeps its own types. A type whose own `status` holds values
  # outside the OKF lifecycle (an older preset's adr or api) has it renamed to
  # `state` first, with the original kept as the .bak; the conversion then
  # keeps that .bak. Those are the only changes --no-schema plans.
  local backup='".khub/ontology.yaml.bak"'
  ok 0 "upgrade --no-schema --dry-run" "$NEW" upgrade --no-schema --dry-run --format json
  jq_eq "--no-schema renames status to state on exactly the types OLD gave their own ($own_status)" \
    '[.config[]|select(.action=="renamed" and .name==".khub/ontology.yaml")|.types[]]|sort' "$own_status"
  jq_eq "each renamed file keeps its original as its .bak" \
    '[.config[]|select(.action=="renamed")|select(.backup!=.name+".bak")]' '[]'
  [ "$own_status" != '[]' ] && backup=null
  local wants_conversion='[]'
  grep -qE '^ontology:$' .khub/ontology.yaml && grep -qE '^  entities:' .khub/ontology.yaml &&
    wants_conversion='[{"name":".khub/ontology.yaml","action":"converted","backup":'"$backup"'}]'
  # --no-schema reports the types NEW's preset ships that this tree lacks, so a
  # preset that gained types since OLD drifts by exactly those. Both sides are
  # asked of the binaries, never spelled here.
  local shipped have want_drift
  shipped=$("$NEW" init "$preset" "$WORK/shipped-$preset" "$@" >/dev/null 2>&1 &&
    cd "$WORK/shipped-$preset" && "$NEW" schema --format json | jq -c '[.types[].name]')
  have=$("$OLD" schema --format json 2>/dev/null | jq -c '[.types[].name]')
  want_drift=$(jq -cn --argjson s "$shipped" --argjson h "$have" '$s - $h')
  jq_eq "--no-schema reports the shipped types this tree lacks" '.schema_drift' "$want_drift"
  jq_eq "--no-schema converts the ontology's language and replaces no layer file" '[.config[]|select(.action!="renamed")]' "$wants_conversion"

  # ---- the upgrade
  ok 0 "upgrade" "$NEW" upgrade --format json
  local report=$OUT
  jq_eq "exit 0 and dry_run false" '.dry_run' 'false'
  jq_eq "removed_types empty" '.removed_types' '[]'
  jq_eq "no tail error" '[.wire_error?,.index_error?]|map(select(.!=null))' '[]'
  jq_eq "storage.yaml replaced with a backup" '[.config[]|select(.name==".khub/storage.yaml")|.action,.backup]' '["replaced",".khub/storage.yaml.bak"]'
  # backups named == backups present
  local named present
  named=$(printf '%s' "$report" | jq -r '.config[]|select(.backup!=null)|.backup' | sort)
  present=$(find .khub -name '*.bak' | sort)
  [ "$named" = "$present" ] && pass ".bak set == config[].backup" || fail ".bak set != config[].backup" "named=[$named] present=[$present]"
  # the backup holds the OLD bytes
  tail -c 8 .khub/storage.yaml.bak | grep -q '# mine' && pass "backup carries the edit" || fail "backup lacks the edit"
  ! grep -q '# mine' .khub/storage.yaml && pass "replaced layer is the shipped one" || fail "layer still carries the edit"
  # the entity files the migration rewrote
  local migrated; migrated=$(printf '%s' "$report" | jq -r '.migrated[].path' | sort -u)
  if [ "$MIGRATES" = 1 ]; then
    [ -n "$migrated" ] && pass "migrated names the legacy entities" || fail "a legacy tree migrated nothing"
    jq_eq "no migration conflicts" '.migration_conflicts' '[]'
  else
    [ -z "$migrated" ] && pass "nothing to migrate" || fail "migrated a current tree" "$migrated"
  fi
  if [ "$LENSED" = 1 ]; then
    jq_eq "upgrade moves the lens verdict to x-khub-lenses" '[.migrated[].changes[]|select(.op=="move_entries" and .field=="verified")|.to]' '["x-khub-lenses"]'
    local lpath; lpath=$(printf '%s' "$report" | jq -r '[.migrated[]|select(any(.changes[]; .field=="verified"))|.path][0]')
    ok 0 "NEW reads the moved verdict" "$NEW" review --changed "$lpath" --format json
    jq_eq "the moved verdict passes" '[.entities[0].lenses[]|select(.state=="pass")]|length' '1'
  fi
  # git status within what the report names
  local allowed='^(\.khub/(ontology|policy|storage)\.yaml(\.bak)?|\.khub/templates/.*|\.khub/config\.yaml|index\.md|CLAUDE\.md|AGENTS\.md)$'
  local created; created=$(printf '%s' "$report" | jq -r '.singletons_created[]')
  [ -n "$created" ] && allowed="$allowed|^$singletons_glob$"
  local m
  for m in $migrated; do allowed="$allowed|^$(printf '%s' "$m" | sed 's/[.[*^()+?{|]/\\&/g')$"; done
  status_within "git status within .khub/, index.md, agent files, named singletons, migrated" "$allowed"
  # MODIFIED under a storage root == migrated; nothing DELETED (creations are singletons, asserted above)
  local touched; touched=$(git status --porcelain | grep -E '^ ?M' | awk '{print $2}' | grep -E "$STORAGE" | sort -u || true)
  [ "$touched" = "$migrated" ] && pass "entities modified == migrated" || fail "entities moved" "modified=[$touched] migrated=[$migrated]"
  local gone; gone=$(git status --porcelain | grep -E '^ ?D' | awk '{print $2}' | grep -E "$STORAGE" || true)
  [ -z "$gone" ] && pass "no entity deleted under storage roots" || fail "entities deleted" "$gone"
  # untracked under storage == singletons_created
  local newfiles; newfiles=$(git status --porcelain | grep '^??' | awk '{print $2}' | grep -E "$STORAGE" || true)
  if [ -z "$created" ]; then [ -z "$newfiles" ] && pass "no new entity files" || fail "unreported new files" "$newfiles"
  else [ "$newfiles" = "$singletons_glob" ] && pass "only the named singleton was created ($created)" || fail "new files != singletons_created" "$newfiles"; fi
  # config.yaml: restamp touches version only; an unchanged version leaves the edited comment
  if [ "$(printf '%s' "$report" | jq -r '.version_from')" = "$(printf '%s' "$report" | jq -r '.version_to')" ]; then
    [ "$(cat .khub/config.yaml)" = "$before_cfg" ] && pass "config.yaml untouched (version unchanged, comment kept)" || fail "config.yaml rewritten" "$(diff <(echo "$before_cfg") .khub/config.yaml)"
  else
    grep -q '# tuned' .khub/config.yaml && pass "config.yaml restamped, stale_days comment kept" || fail "restamp lost the comment"
  fi
  [ "$(ls .khub/generated)" = "locks" ] && pass "journal removed; generated/ holds only locks/" || fail "generated/ holds more" "$(ls .khub/generated)"
  if git status --porcelain | grep -qF .gitignore; then fail ".gitignore moved"; else pass ".gitignore untouched"; fi

  # ---- idempotence
  local after1; after1=$(git status --porcelain)
  ok 0 "upgrade again" "$NEW" upgrade --format json
  jq_eq "second upgrade: nothing to do" '[.config,.singletons_created,.schema_drift,([.wire[].action]|unique),.index,.migrated]' '[[],[],[],["unchanged"],"unchanged",[]]'
  [ "$(git status --porcelain)" = "$after1" ] && pass "second upgrade moved nothing" || fail "second upgrade moved files"
  ok 0 "dry-run after upgrade" "$NEW" upgrade --dry-run --format json
  jq_eq "dry-run after upgrade: nothing pending" '[.config,.singletons_created,([.wire[].action]|unique),.index,.migrated]' '[[],[],["unchanged"],"unchanged",[]]'
  git add -A && git commit -qm "upgraded by $NEWV"

  # ---- read surface on the upgraded tree
  ok 0 "validate" "$NEW" validate --format json
  jq_eq "validate: no errors" '.errors' '[]'
  ok 0 "check" "$NEW" check --format json
  jq_eq "check passed" '.passed' 'true'
  ok 0 "query" "$NEW" query --format json
  local total; total=$(printf '%s' "$OUT" | jq 'length')
  local singles; singles=$(find . -path ./.git -prune -o -name '*.md' -print | grep -cE '^\./(knowledge/(prd|arc42)|charter)\.md$' || true)
  [ "$total" = "$((AUTHORED + singles))" ] && pass "query sees $AUTHORED authored + $singles singletons" || fail "query count" "got $total want $((AUTHORED + singles))"
  ok 0 "query --draft" "$NEW" query --draft --format json
  [ "$preset" = preset-cells ] && jq_eq "no drafts in cells" 'length' '0' || jq_eq "the one draft survives" 'length' '1'
  ok 0 "get --edges" "$NEW" get "$ANCHOR" --edges --format json
  jq_eq "anchor edges" '[.edges[]|select(.derived==false)]|length' "$ANCHOR_EDGES"
  ok 0 "neighbors" "$NEW" neighbors "$LINKED" --format json
  ok 0 "search" "$NEW" search --plain "api initech note" --format json
  ok 0 "status" "$NEW" status --format json
  jq_eq "status total" '.total' "$((AUTHORED + singles))"
  ok 0 "reindex --dry-run" "$NEW" reindex --dry-run
  [ "$OUT" = "index.md is up to date" ] && pass "index current after upgrade" || fail "index stale after upgrade" "$OUT"
  ok 0 "schema" "$NEW" schema --format json
  if [ "$old_snapshot" = 1 ]; then
    ok 0 "schema diff after upgrade" "$NEW" schema diff --format json
    if [ "$MIGRATES" = 0 ] && [ "$(printf '%s' "$report" | jq -r '.version_from')" = "$(printf '%s' "$report" | jq -r '.version_to')" ] && ! base_moved; then
      jq_eq "preset version unchanged: nothing pending" '.pending' 'false'
    else
      note "preset or base moved: schema diff reports pending=$(printf '%s' "$OUT" | jq -r .pending)"
    fi
  fi
  ok 0 "schema snapshot" "$NEW" schema snapshot --format json
  ok 0 "schema diff" "$NEW" schema diff --format json
  jq_eq "snapshot by NEW: nothing pending" '.pending' 'false'

  # ---- one write on an OLD-authored entity is a minimal diff
  git add -A && git commit -qm snapshot
  ok 0 "edit OLD entity" "$NEW" edit "$LINKED" --tags compat --format json
  local files; files=$(git diff --name-only | wc -l | tr -d " ")
  [ "$files" = 1 ] && pass "edit touched one file" || fail "edit touched $files files" "$(git diff --name-only)"
  ok 0 "validate after edit" "$NEW" validate --format json
  jq_eq "edit validates" '.errors' '[]'
  cd "$WORK" || exit 1
}

forward() {
  local preset=$1; shift
  local dir="$WORK/fwd-$preset"
  say "$preset (forward, report-only): $NEWV writes, $OLDV reads"
  author "$preset" "$dir" "$NEW" "$@"
  ok 0 "reindex" "$NEW" reindex
  git init -q . && git add -A && git commit -qm "authored by $NEWV"
  REPORT_ONLY=1
  ok 0 "OLD validate" "$OLD" validate --format json
  jq_eq "OLD validate: no errors" '.errors' '[]'
  ok 0 "OLD check" "$OLD" check --format json
  jq_eq "OLD check passed" '.passed' 'true'
  ok 0 "OLD query" "$OLD" query --format json
  ok 0 "OLD get --edges" "$OLD" get "$ANCHOR" --edges --format json
  jq_eq "OLD anchor edges" '[.edges[]|select(.derived==false)]|length' "$ANCHOR_EDGES"
  ok 0 "OLD status" "$OLD" status --format json
  ok 0 "OLD reindex --dry-run" "$OLD" reindex --dry-run
  if [ "$OUT" = "index.md is up to date" ]; then
    pass "OLD agrees NEW's index is current"
  elif [ "$(printf '%s\n0.38.0\n' "$OLDV" | sort -V | head -1)" != "0.38.0" ]; then
    # Before 0.38.0 reindex stamped OKF 0.2 and kept no root frontmatter.
    note "OLD stamps index.md for OKF 0.2, so it would rewrite NEW's 0.3 index"
  else
    fail "OLD would rewrite NEW's index" "$(echo "$OUT" | head -5)"
  fi
  ok 0 "OLD upgrade --dry-run" "$OLD" upgrade --dry-run --format json
  printf '       OLD upgrade would: config=%s wire=%s index=%s extra=%s\n' \
    "$(printf '%s' "$OUT" | jq -c .config)" "$(printf '%s' "$OUT" | jq -c '[.wire[].action]')" "$(printf '%s' "$OUT" | jq -r .index)" \
    "$(printf '%s' "$OUT" | jq -c 'del(.path,.preset,.version_from,.version_to,.config,.singletons_created,.schema_drift,.wire,.index,.dry_run,.removed_types)')"
  [ -z "$(git status --porcelain)" ] && pass "OLD dry-run moved nothing" || fail "OLD dry-run moved files" "$(git status --porcelain)"
  REPORT_ONLY=0
  cd "$WORK" || exit 1
}

backward build-hub
backward firm-ops
backward preset-cells --no-wire --preset-source "$PRESETSRC"
if [ "$FORWARD" = 1 ]; then
  forward build-hub
  forward firm-ops
fi

[ "$WARNED" = 0 ] || printf '\n%d forward checks warned (report-only)\n' "$WARNED"
printf '\n%s -> %s: %d checks, %d failed\n' "$OLDV" "$NEWV" "$CASES" "$FAILED"
[ "$FAILED" = 0 ] || printf 'workspaces kept in %s\n' "$WORK"
[ "$FAILED" = 0 ]
