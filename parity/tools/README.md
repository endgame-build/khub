# parity/tools

Standalone dev tools that regenerate corpora. They run only when you extend a
corpus — never on a build, test, or release path. khub itself needs no Python.

Run them with whatever Python you have. Two need `ruamel.yaml`, and
`gen_emit_cases.py` also `pyyaml`; a throwaway environment is the easiest way
to get them, e.g.
`uv run --with ruamel.yaml==0.19.1 --with pyyaml==6.0.3 python parity/tools/gen_emit_cases.py`,
but `pip install` in any venv works identically. Those are the versions the
committed corpora were last generated with.

| Tool | What it does | How to run |
|---|---|---|
| `gen_emit_cases.py` | Regenerates `parity/corpus/emit-cases.jsonl`, the T3 emitter differential, with khub's 1.1 quoting rule taught to ruamel | needs `ruamel.yaml` and `pyyaml` |
| `gen_load_cases.py` | Regenerates the YAML 1.1-vs-1.2 scalar resolution corpus | needs `ruamel.yaml` |
| `gen_json_cases.py` | Regenerates the JSON-dialect corpus | stdlib only |
| `gen_mdparse_cases.py` | Regenerates the frontmatter-split corpus | stdlib only |
| `gen_cli_reference.sh` | Regenerates `docs/cli-reference.md` from the built binary | `KHUB=./khub` |
| `okf_validate.py` | Cross-checks an exported bundle with the OKF 0.3 reference parser (`document.py`): every concept parses and validates, no `verified` entry is a lens verdict, khub's `trust` for each entity never ranks above the reference's `trust_tier`, and the root `index.md` declares `okf_version: '0.3'` and names the ontology it carries. CI's `okf-reference` job runs it informationally through `okf_reference.sh` | needs `pyyaml`, the reference `document.py` and `khub query --format json` output: `uv run --no-project --with pyyaml==6.0.3 python -I parity/tools/okf_validate.py <bundle> <dir holding document.py> <query.json>` |
| `okf_reference.sh` | Builds a firm-ops and a build-hub workspace with linked and reviewed entities, bundle metadata on the root `index.md`, a lens verdict, a `team:` verifier and a deprecated entity another supersedes; exports each with `khub export --okf`, then runs the reference checker `validate.py --strict` and `okf_validate.py` over both bundles. CI pins both reference files to an open-knowledge-format commit | `uv` and the reference `validate.py` and `document.py`: `parity/tools/okf_reference.sh <khub binary> <dir holding both>` |
| `presetdocs/` | Regenerates the `GENERATED` regions of `docs/<preset>-preset.md` from `khub schema --format json`; fails on a preset with no doc or a type with no generated section | `go run ./parity/tools/presetdocs` builds khub fresh from the checkout (`-bin` uses a given binary, which must be built from this checkout; `-check` writes nothing) |

The scale fixture is not here: `parity/scale/` is Go (generator, timed smoke,
growth bench over a ~550-entity corpus) and needs only the toolchain — see its
README.

The generators exist because **khub's on-disk format is ruamel-shaped**: a
property of the file format, so that entities written by khub stay readable
and diff-stable for anything else that touches them. `internal/canon`
reproduces ruamel's emitter byte-for-byte and these corpora are what pin it.

The recorded fixtures under `parity/cases/` do **not** depend on any of this.
They are bytes on disk, and `parity/runner` verifies the Go binary against them
with nothing else installed.
