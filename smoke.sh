#!/bin/bash
# $KHUB is deliberately unquoted at every call: it is word-split so a wrapped
# binary (`KHUB="env GOCOVERDIR=/tmp/cov ./khub-cover"`) runs as written.
# shellcheck disable=SC2086
# Extensive smoke over khub's CLI surface: build-hub and firm-ops, every command,
# every exit code asserted. The unit suite proves the core; this proves the binary.
#
# Lived in kb/smoke.sh until kb moved to its own repo and took it along; khub needs
# its own. `bash smoke.sh [workdir]`.
set -uo pipefail

REPO=$(cd "$(dirname "$0")" && pwd)
# A run given no workdir takes one of its own, so two runs never share a folder.
# It goes when every case passed and stays to look at when one failed.
WORK=${1:-$(mktemp -d "${TMPDIR:-/tmp}/khub-smoke.XXXXXX")} || exit 1
[ $# -gt 0 ] || trap '[ $? -ne 0 ] || { cd / && rm -rf "$WORK"; }' EXIT
KHUB="${KHUB:-$REPO/khub}"   # the built binary; override to smoke another build
# Dated ids (adr) carry the mint day; pin the clock so the ids below are
# stable — the same seam the parity recorder uses.
export KHUB_PARITY_NOW=2026-01-15 KHUB_ACTOR=khub KHUB_SESSION=''
FAILED=0
CASES=0

say() { printf '\n\033[1m== %s\033[0m\n' "$*"; }
# ok <expected-exit> <label> <command...>
ok() {
  local want=$1 label=$2; shift 2
  CASES=$((CASES + 1))
  local out; out=$("$@" 2>&1); local got=$?
  if [ "$got" != "$want" ]; then
    FAILED=$((FAILED + 1))
    printf '  \033[31mFAIL\033[0m %-50s want=%s got=%s\n' "$label" "$want" "$got"
    printf '       %s\n' "$(echo "$out" | tail -3)"
  else
    printf '  ok   %-50s\n' "$label"
  fi
}
# has <label> <file> <literal string>
has() {
  CASES=$((CASES + 1))
  if grep -qF "$3" "$2"; then printf '  ok   %-50s\n' "$1"
  else
    FAILED=$((FAILED + 1))
    printf '  \033[31mFAIL\033[0m %-50s (missing from %s)\n       %s\n' "$1" "$2" "$3"
  fi
}
# hasnt <label> <file> <literal string>
hasnt() {
  CASES=$((CASES + 1))
  if grep -qF "$3" "$2"; then
    FAILED=$((FAILED + 1))
    printf '  \033[31mFAIL\033[0m %-50s (unexpectedly in %s)\n' "$1" "$2"
  else printf '  ok   %-50s\n' "$1"; fi
}
# same <label> <got> <want> — two strings must match.
same() {
  CASES=$((CASES + 1))
  if [ "$2" == "$3" ]; then printf '  ok   %-50s\n' "$1"
  else
    FAILED=$((FAILED + 1))
    printf '  \033[31mFAIL\033[0m %-50s\n       got=  %s\n       want= %s\n' "$1" "$2" "$3"
  fi
}

# tree_sum <dir> — a checksum line per file, lock files aside, so a file
# rewritten in place shows as well as one added or removed.
tree_sum() { find "$1" -type f ! -path '*/.khub/generated/*' -exec cksum {} + | sort; }
# body_of — a Markdown entity on stdin, minus its frontmatter.
body_of() { awk 'n >= 2 { print } /^---$/ { n++ }'; }

rm -rf "$WORK"; mkdir -p "$WORK"

# -------------------------------------------------------------------- build-hub
say "khub · build-hub"
L=$WORK/hub; mkdir -p "$L"; cd "$L" || exit 1
ok 0 "init"                        $KHUB init build-hub .
ok 0 "add repo"                    $KHUB -C "$L" add repo --title "API" --repo acme/api
ok 0 "add component (service)"     $KHUB -C "$L" add component --title "Public API" --kind service --repo rp-api
ok 0 "add component (external)"    $KHUB -C "$L" add component --title "Stripe" --kind external --stack Stripe
ok 0 "add requirement functional"  $KHUB -C "$L" add requirement --title "Pay by card" --kind functional
ok 0 "add requirement constraint"  $KHUB -C "$L" add requirement --title "Settle in 2s" --kind constraint
ok 0 "add adr"                     $KHUB -C "$L" add adr --title "Use Stripe" --decision accepted
ok 0 "add capability"              $KHUB -C "$L" add capability --title "Checkout"
ok 0 "add actor"                   $KHUB -C "$L" add actor --title "Shopper"
ok 0 "add system (--owner)"        $KHUB -C "$L" add system --title "Storefront" --owner team-payments
ok 0 "add api (vendor's, provider)" $KHUB -C "$L" add api --title "Stripe Charges" --kind rest --provider cmp-stripe
ok 0 "add api without --provider"  $KHUB -C "$L" add api --title "Orders Feed" --kind events
ok 1 "check: required edge unset"  $KHUB -C "$L" check --format json
ok 0 "link provider closes it"     $KHUB -C "$L" link api-orders-feed provider cmp-public-api
ok 0 "add use-case"                $KHUB -C "$L" add use-case --title "Pay for a basket" --trigger human --actor act-shopper --capability cap-checkout
ok 2 "add: bad enum refused"       $KHUB -C "$L" add adr --title "Bad" --decision bogus
ok 2 "add: bad trigger refused"    $KHUB -C "$L" add use-case --title "Bad" --trigger cron
ok 2 "add: dangling target refused" $KHUB -C "$L" add adr --title "Ghost" --decision proposed --affects nope
ok 2 "add: same title refused"     $KHUB -C "$L" add adr --title "Use Stripe" --decision proposed
ok 0 "add: same title with --id"   $KHUB -C "$L" add adr --title "Use Stripe" --decision proposed --id ad-2026-01-15-use-stripe-again
ok 0 "link affects"                $KHUB -C "$L" link ad-2026-01-15-use-stripe affects cmp-public-api
ok 0 "link affects (--id adr)"     $KHUB -C "$L" link ad-2026-01-15-use-stripe-again affects cmp-public-api
ok 0 "link realized_in (fr)"       $KHUB -C "$L" link req-pay-by-card realized_in cmp-public-api
ok 0 "link realized_in (cst)"      $KHUB -C "$L" link req-settle-in-2s realized_in cmp-public-api
ok 0 "link use_cases"              $KHUB -C "$L" link req-pay-by-card use_cases uc-pay-for-a-basket
ok 0 "link capabilities"           $KHUB -C "$L" link req-pay-by-card capabilities cap-checkout
ok 0 "link served_by"              $KHUB -C "$L" link uc-pay-for-a-basket served_by cmp-public-api
ok 0 "link consumes"               $KHUB -C "$L" link cmp-public-api consumes api-stripe-charges
ok 0 "link system"                 $KHUB -C "$L" link cmp-public-api system sys-storefront
ok 0 "link depends_on"             $KHUB -C "$L" link cmp-public-api depends_on cmp-stripe
ok 0 "unlink is idempotent"        $KHUB -C "$L" unlink cmp-public-api depends_on cmp-stripe
ok 0 "relink"                      $KHUB -C "$L" link cmp-public-api depends_on cmp-stripe
ok 0 "edit decision"               $KHUB -C "$L" edit adr/ad-2026-01-15-use-stripe decision proposed
# gofmt's loop, for the writer: the same edit twice leaves the bytes alone,
# and a value that is already set is a no-op on disk (the clock is pinned,
# so `updated` cannot move between the two).
ADR=$L/knowledge/decisions/ad-2026-01-15-use-stripe.md
ok 0 "edit decision again (same value)" $KHUB -C "$L" edit adr/ad-2026-01-15-use-stripe decision proposed
cp "$ADR" "$L/adr.first"
ok 0 "edit decision a third time"    $KHUB -C "$L" edit adr/ad-2026-01-15-use-stripe decision proposed
ok 0 "edit is idempotent on disk"    cmp "$ADR" "$L/adr.first"
ok 0 "get --edges"                 $KHUB -C "$L" get cmp-public-api --edges --format json
ok 0 "query --type"                $KHUB -C "$L" query --type requirement --format json
ok 0 "query --missing"             $KHUB -C "$L" query --missing realized_in --format json
ok 0 "neighbors"                   $KHUB -C "$L" neighbors cmp-public-api --format json
ok 0 "impact --reverse"            $KHUB -C "$L" impact cmp-stripe --reverse --format json
$KHUB -C "$L" impact cmp-public-api --reverse --predicate served_by --format json > "$L/impact.json"
has  "impact --reverse served_by: use case" "$L/impact.json" "uc-pay-for-a-basket"
$KHUB -C "$L" impact api-stripe-charges --reverse --predicate consumes --format json > "$L/consumers.json"
has  "impact --reverse consumes: consumer" "$L/consumers.json" "cmp-public-api"
ok 0 "history"                     $KHUB -C "$L" history ad-2026-01-15-use-stripe --format json
ok 0 "search"                      $KHUB -C "$L" search stripe --format json
ok 0 "status"                      $KHUB -C "$L" status --format json
ok 0 "schema types"                $KHUB -C "$L" schema types --format json
ok 0 "schema show"                 $KHUB -C "$L" schema show adr --format json
ok 0 "stale"                       $KHUB -C "$L" stale --format json
ok 0 "recent"                      $KHUB -C "$L" recent --format json
ok 0 "validate"                    $KHUB -C "$L" validate --format json
$KHUB -C "$L" validate adr/ad-2026-01-15-use-stripe --format json > "$L/v.json"
has  "validate one target: gaps"   "$L/v.json" '"gaps"'
has  "validate one target: body"   "$L/v.json" '"body"'
has  "validate one target: lenses" "$L/v.json" '"lenses"'
$KHUB -C "$L" check --format json > "$L/c.json"
has  "check: thin bucket"          "$L/c.json" '"thin"'
ok 0 "check"                       $KHUB -C "$L" check --format json
ok 0 "check --strict (all wired)"  $KHUB -C "$L" check --strict --format json
ok 0 "reindex"                     $KHUB -C "$L" reindex
ok 0 "viz"                         $KHUB -C "$L" viz --out "$L/viz.html"
ok 0 "backfill --dry-run"          $KHUB -C "$L" backfill --dry-run
ok 0 "wire"                        $KHUB -C "$L" wire
ok 2 "remove refuses on inbound"   $KHUB -C "$L" remove cmp-public-api

# ------------------------------------------------------------ unicode titles
# The same visible title in its composed (NFC) and decomposed (NFD) forms.
# Slugify spells Latin accents out, so both mint one slug and the second add
# refuses as taken (.claude/rules/testing.md, "Unicode filesystems"). Lookup
# folds case and composition, not accents: the accented id does not resolve.
# What must hold on every filesystem, APFS's normalisation-insensitive lookup
# included, is the invariant below: the index agrees with the directory, one
# row per file, and check still passes.
say "khub · unicode titles, NFC and NFD"
NFC=$(printf 'Caf\303\251 menu'); NFD=$(printf 'Cafe\314\201 menu')
ok 0 "add the NFC title"           $KHUB -C "$L" add requirement --title "$NFC" --kind functional
ok 2 "the NFD title mints the same slug" $KHUB -C "$L" add requirement --title "$NFD" --kind functional
same "one slug, accents spelled out" "$($KHUB -C "$L" query --type requirement --format ids | grep -c '^req-cafe-menu$')" "1"
same "index rows match files on disk" \
  "$($KHUB -C "$L" query --type requirement --format ids | wc -l | tr -d ' ')" \
  "$(find "$L/knowledge/requirements" -name '*.md' | wc -l | tr -d ' ')"
ok 2 "the accented id does not resolve" $KHUB -C "$L" get "req-$(printf 'caf\303\251')-menu"
ok 0 "check still passes"          $KHUB -C "$L" check
ok 0 "remove --force"              $KHUB -C "$L" remove cmp-stripe --force
ok 1 "check now dangles"           $KHUB -C "$L" check --format json

say "khub · build-hub · the wired block"
has  "CLAUDE: capture cues"        "$L/CLAUDE.md" "Record as you go"
has  "CLAUDE: prd links its file"  "$L/CLAUDE.md" "[knowledge/prd.md](knowledge/prd.md)"
has  "CLAUDE: arc42 links its file" "$L/CLAUDE.md" "[knowledge/arc42.md](knowledge/arc42.md)"
has  "CLAUDE: schema import"       "$L/CLAUDE.md" "@.khub/ontology.yaml"
has  "AGENTS: same links"          "$L/AGENTS.md" "[knowledge/prd.md](knowledge/prd.md)"
hasnt "AGENTS: no import directive" "$L/AGENTS.md" "@.khub/ontology.yaml"
ok 0 "re-wire is a no-op"          $KHUB -C "$L" wire
rm -f "$L/AGENTS.md"
ok 0 "bare wire recreates the missing file" $KHUB -C "$L" wire
has "AGENTS.md is back"            "$L/AGENTS.md" "Record as you go"

# --------------------------------------------------------------------- firm-ops
say "khub · firm-ops (no singletons)"
F=$WORK/firm; mkdir -p "$F"; cd "$F" || exit 1
ok 0 "init"                        $KHUB init firm-ops .
ok 0 "add client"                  $KHUB -C "$F" add client --name "Acme Corp"
ok 0 "validate"                    $KHUB -C "$F" validate --format json
has   "capture cues still render"  "$F/AGENTS.md" "Record as you go"
hasnt "no singleton link"          "$F/AGENTS.md" "](knowledge/"

# ---------------------------------------------------------------------- upgrade
say "khub · upgrade"
U=$WORK/upgrade; mkdir -p "$U"; cd "$U" || exit 1
ok 0 "init (build-lite, the alias)" $KHUB init build-lite .
has  "alias records build-hub"     "$U/.khub/config.yaml" "preset: build-hub"
has  "init writes index.md"        "$U/index.md" "okf_version: '0.3'"
ok 0 "upgrade on a fresh init"     $KHUB -C "$U" upgrade
ok 1 "fresh upgrade leaves no .bak" test -e "$U/.khub/storage.yaml.bak"
printf '\n# mine\n' >> "$U/.khub/storage.yaml"
ok 0 "upgrade replaces an edited file" $KHUB -C "$U" upgrade
has   "the edit is in the .bak"    "$U/.khub/storage.yaml.bak" "# mine"
hasnt "storage.yaml is shipped again" "$U/.khub/storage.yaml" "# mine"
printf '\n# mine\n' >> "$U/.khub/ontology.yaml"
ok 0 "upgrade --no-schema"         $KHUB -C "$U" upgrade --no-schema
has  "--no-schema keeps the edit"  "$U/.khub/ontology.yaml" "# mine"
ok 0 "upgrade --no-wire"           $KHUB -C "$U" upgrade --no-wire
$KHUB -C "$U" upgrade --format json > "$U/upgrade.json"
has  "json: version_to"            "$U/upgrade.json" '"version_to"'
has  "json: index tail"            "$U/upgrade.json" '"index": "unchanged"'
$KHUB -C "$U" upgrade --format json > "$U/again.json"
has  "idempotent: nothing replaced" "$U/again.json" '"config": []'
has  "idempotent: no singletons"   "$U/again.json" '"singletons_created": []'
ok 2 "upgrade outside a workspace" $KHUB -C "$WORK" upgrade

# ---------------------------------------------------------------------- OKF 0.3
# One chain over the OKF surface parity pins piece by piece. A review raises
# trust (any scheme but human: to machine), a content edit supersedes it and a
# tag edit does not, stale_after expires an entity (a date alone included),
# status publishes a draft, reindex keeps the root index.md's metadata, and
# export then import carry the workspace into a fresh one as drafts with the
# reviews quarantined.
say "khub · OKF 0.3: trust, freshness, lifecycle"
O=$WORK/okf; mkdir -p "$O"; cd "$O" || exit 1
ok 0 "init"                        $KHUB init build-hub .
ok 0 "add component"               $KHUB -C "$O" add component --title "Public API" --kind service
ok 0 "add requirement"             $KHUB -C "$O" add requirement --title "Pay by card" --kind functional
ok 0 "link realized_in"            $KHUB -C "$O" link req-pay-by-card realized_in cmp-public-api
$KHUB -C "$O" get cmp-public-api --format json > "$O/get.json"
has  "a new entity is unverified"  "$O/get.json" '"trust": "unverified"'
has  "add stamps generated"        "$O/get.json" '"generated": {"by": "khub"'
ok 2 "verify needs --by"           $KHUB -C "$O" verify cmp-public-api
ok 0 "verify --by human:"          $KHUB -C "$O" verify cmp-public-api --by human:ada
$KHUB -C "$O" get cmp-public-api --format json > "$O/get.json"
has  "a human review: trust human" "$O/get.json" '"trust": "human"'
same "query --trust human"         "$($KHUB -C "$O" query --trust human --format ids)" "cmp-public-api"
ok 0 "verify --by team:"           $KHUB -C "$O" verify req-pay-by-card --by team:payments
same "a team: review is machine"   "$($KHUB -C "$O" query --trust machine --format ids)" "req-pay-by-card"
ok 1 "check --require-verified --tier human" $KHUB -C "$O" check --require-verified --tier human --format json
ok 0 "edit content, --by"          $KHUB -C "$O" edit cmp-public-api --title "Public API v2" --by agent/smoke
$KHUB -C "$O" get cmp-public-api --format json > "$O/get.json"
has  "the edit is stamped --by"    "$O/get.json" '"by": "agent/smoke"'
has  "a content edit supersedes the review" "$O/get.json" '"trust": "unverified"'
$KHUB -C "$O" check --format json > "$O/check.json"
has  "check lists the superseded review" "$O/check.json" '"superseded_verifications": [{"id": "component/cmp-public-api"'
ok 0 "verify again"                $KHUB -C "$O" verify cmp-public-api --by human:ada
ok 0 "edit tags"                   $KHUB -C "$O" edit cmp-public-api --tags edge
$KHUB -C "$O" get cmp-public-api --format json > "$O/get.json"
has  "a tag edit keeps the review" "$O/get.json" '"trust": "human"'
$KHUB -C "$O" check --stale --format json > "$O/check.json"
has  "nothing expired yet"         "$O/check.json" '"expired": []'
ok 0 "edit stale_after (past)"     $KHUB -C "$O" edit req-pay-by-card stale_after 2025-01-01T00:00:00Z
$KHUB -C "$O" stale --format json > "$O/stale.json"
has  "stale says expired"          "$O/stale.json" '"reason": "expired"'
ok 1 "check --stale fails on it"   $KHUB -C "$O" check --stale --format json
$KHUB -C "$O" check --format json > "$O/check.json"
hasnt "plain check has no expired bucket" "$O/check.json" '"expired"'
$KHUB -C "$O" status --format json > "$O/status.json"
has  "status counts it"            "$O/status.json" '"expired": 1'
ok 0 "edit stale_after (a past date alone)" $KHUB -C "$O" edit cmp-public-api stale_after 2025-06-01
$KHUB -C "$O" status --format json > "$O/status.json"
has  "a past date alone expires"   "$O/status.json" '"expired": 2'
ok 0 "add --draft"                 $KHUB -C "$O" add requirement --title "Refunds" --kind functional --draft
ok 2 "edit draft is retired"       $KHUB -C "$O" edit req-refunds draft false
ok 0 "edit status stable publishes" $KHUB -C "$O" edit req-refunds status stable
same "no draft left"               "$($KHUB -C "$O" query --draft --format ids | wc -l | tr -d ' ')" "0"

say "khub · OKF 0.3: export and import"
B=$WORK/okf-bundle
printf -- '---\ntitle: Payments hub\nokf_version: "0.2"\n---\n' > "$O/index.md"
ok 0 "reindex"                     $KHUB -C "$O" reindex
has  "reindex keeps the root title" "$O/index.md" "title: Payments hub"
has  "and stamps 0.3"              "$O/index.md" "okf_version: '0.3'"
ok 0 "export --okf"                $KHUB -C "$O" export --okf "$B"
has  "the bundle root declares 0.3" "$B/index.md" "okf_version: '0.3'"
has  "the bundle root keeps the title" "$B/index.md" "title: Payments hub"
has  "the bundle root names the ontology" "$B/index.md" "x-khub-ontology: /ontology.yaml"
ok 0 "the bundle lists what it wrote" test -f "$B/.khub-export"
has  "the marker lists the ontology" "$B/.khub-export" " ontology.yaml"
has  "a concept keeps its review"  "$B/knowledge/components/cmp-public-api.md" "by: human:ada"
ok 2 "export refuses a non-empty target" $KHUB -C "$O" export --okf "$B"
ok 0 "export --force replaces its own bundle" $KHUB -C "$O" export --okf "$B" --force
ok 2 "export refuses a target inside the workspace" $KHUB -C "$O" export --okf "$O/knowledge" --force
I=$WORK/okf-import; mkdir -p "$I"; cd "$I" || exit 1
ok 0 "init the importing workspace" $KHUB init build-hub .
TREE=$(tree_sum "$I")
ok 0 "import --dry-run"            $KHUB -C "$I" import --okf "$B" --dry-run
same "the dry run wrote nothing"   "$(tree_sum "$I")" "$TREE"
ok 0 "import --okf"                $KHUB -C "$I" import --okf "$B"
same "concepts land as drafts"     "$($KHUB -C "$I" query --draft --format ids | sort | tr '\n' ' ')" "cmp-public-api req-pay-by-card req-refunds "
$KHUB -C "$I" get cmp-public-api --format json > "$I/get.json"
has  "the bundle's review is quarantined" "$I/get.json" '"okf_verified"'
has  "and never counted"           "$I/get.json" '"trust": "unverified"'
$KHUB -C "$I" get req-pay-by-card --edges --format json > "$I/edges.json"
has  "the relation round-trips"    "$I/edges.json" '"predicate": "realized_in"'
has  "stale_after round-trips"     "$I/edges.json" '"stale_after": "2025-01-01T00:00:00Z"'
has  "the title round-trips"       "$I/get.json" '"title": "Public API v2"'
same "the body round-trips" \
  "$($KHUB -C "$I" get cmp-public-api --format raw | body_of)" \
  "$($KHUB -C "$O" get cmp-public-api --format raw | body_of)"
ok 0 "the imported workspace validates" $KHUB -C "$I" validate
TREE=$(tree_sum "$I")
ok 0 "import again"                $KHUB -C "$I" import --okf "$B"
same "a second import writes nothing" "$(tree_sum "$I")" "$TREE"

# ------------------------------------------------------- the misplaced-entity gate
say "khub · a file the scan cannot reach"
M=$WORK/misplaced; mkdir -p "$M"; cd "$M" || exit 1
$KHUB init build-hub . >/dev/null 2>&1
$KHUB -C "$M" add component --title "API" --kind service >/dev/null 2>&1
# sed to a temp file, not sed -i: GNU and BSD disagree on -i's argument.
S=$M/.khub/storage.yaml
sed 's|path: knowledge/components|path: knowledge/architecture/components|' "$S" >"$S.tmp" && mv "$S.tmp" "$S"
ok 1 "check reports the misplaced entity" $KHUB -C "$M" check --format json


# ------------------------------------------- concurrent writers on one collection
# Collections share the one workspace lock with every other mutation, and a
# write publishes through a unique .khub-write-* sibling plus rename. Eight
# writers, three rounds, distinct titles: every add must land, in each of
# the three collection formats. With the lock disabled this loses two rows
# in three while every add still exits 0 — the bug class is silent data
# loss, which no byte-pinned fixture can see. It runs on Windows too through
# smoke-windows.sh, the one place LockFileEx is exercised for collections.
# No shipped preset holds a collection; preset-cells is the corpus preset.
say "khub · concurrent writers on one collection"
WRITERS=8; ROUNDS=3
for spec in repo:repos.jsonl vendor:vendors.yaml account:accounts.json; do
  type=${spec%%:*}; file=${spec#*:}
  C=$WORK/cells-$type; mkdir -p "$C"
  ok 0 "$type: init preset-cells"  $KHUB init preset-cells "$C" --no-wire --preset-source "$REPO/parity/corpus"
  RACE=$(mktemp -d "${TMPDIR:-/tmp}/khub-coll-race.XXXXXX")
  n=0
  for _r in $(seq "$ROUNDS"); do
    for _w in $(seq "$WRITERS"); do
      n=$((n + 1))
      ( $KHUB -C "$C" add "$type" --title "Row $n" --format json >"$RACE/$n.out" 2>&1
        echo $? >"$RACE/$n.exit" ) &
    done
    wait
  done
  same "$type: $n concurrent adds all exited 0" "$(cat "$RACE"/*.exit | grep -c '^0$')" "$n"
  ok 0 "$type: $file still parses"    $KHUB -C "$C" validate
  same "$type: no row lost"            "$($KHUB -C "$C" query --type "$type" --format ids | wc -l | tr -d ' ')" "$n"
  same "$type: no duplicate slug"      "$($KHUB -C "$C" query --type "$type" --format ids | sort | uniq -d | wc -l | tr -d ' ')" "0"
  same "$type: every reported id is a row" \
    "$(grep -ho '"id": "[^"]*"' "$RACE"/*.out | sed 's/.*"\([^"]*\)"$/\1/; s#^[^/]*/##' | sort | tr '\n' ' ')" \
    "$($KHUB -C "$C" query --type "$type" --format ids | sort | tr '\n' ' ')"
  same "$type: no publication temporaries left" "$(find "$C" -name '.khub-write-*' | wc -l | tr -d ' ')" "0"
  rm -rf "$RACE"
done
printf '\n\033[1m%s cases, %s failed\033[0m\n' "$CASES" "$FAILED"
[ "$FAILED" = 0 ] || printf 'workspaces kept in %s\n' "$WORK"
exit $((FAILED > 0))
