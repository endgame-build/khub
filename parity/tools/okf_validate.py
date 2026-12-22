"""Cross-check an exported OKF bundle against the OKF reference parser (dev only).

validate.py, the reference conformance checker, judges the bundle's shape;
this asks the reference parser (document.py) what a reader concludes from it.
Every concept must parse and validate, no `verified` entry may be a lens
verdict (those travel as `x-khub-lenses`), and khub's own `trust` for each
entity must never rank above the tier document.trust_tier derives from the
concept: khub's `rev` rule may only make it stricter. The root index.md must
declare okf_version "0.3" and name the ontology the bundle carries. CI's
okf-reference job runs it, informationally, through okf_reference.sh.

    uv run --no-project --with pyyaml==6.0.3 python -I parity/tools/okf_validate.py \\
        <bundle> <dir holding document.py> <khub query --format json output>
"""

import importlib.util
import json
import sys
from pathlib import Path

REFERENCE_RANK = {"unverified": 0, "machine-confirmed": 1, "human-reviewed": 2}
KHUB_RANK = {"unverified": 0, "machine": 1, "human": 2}


def load_document(ref: Path):
    spec = importlib.util.spec_from_file_location("okf_document", ref / "document.py")
    doc = importlib.util.module_from_spec(spec)
    sys.modules[spec.name] = doc  # dataclasses resolve their module by name
    spec.loader.exec_module(doc)
    return doc


def entity_id(rel: Path, frontmatter: dict) -> str:
    """The khub id a concept holds: its type, then its file stem, or its
    folder's name for a folder entity's `_index.md`."""
    slug = rel.parent.name if rel.stem == "_index" else rel.stem
    return f"{frontmatter.get('type')}/{slug}"


def main(bundle: Path, ref: Path, query: Path) -> int:
    doc = load_document(ref)
    trust = {row["id"]: row["trust"] for row in json.loads(query.read_text(encoding="utf-8"))}
    failures, concepts, compared = [], 0, 0

    root = doc.OKFDocument.parse((bundle / "index.md").read_text(encoding="utf-8"))
    if root.frontmatter.get("okf_version") != "0.3":
        failures.append(f"index.md: okf_version is {root.frontmatter.get('okf_version')!r}, not '0.3'")
    ontology = root.frontmatter.get("x-khub-ontology")
    if not isinstance(ontology, str) or not (bundle / ontology.lstrip("/")).is_file():
        failures.append(f"index.md: x-khub-ontology {ontology!r} names no file in the bundle")

    for path in sorted(bundle.rglob("*.md")):
        rel = path.relative_to(bundle)
        if path.name in ("index.md", "log.md") or any(p.startswith(".") for p in rel.parts):
            continue
        try:
            parsed = doc.OKFDocument.parse(path.read_text(encoding="utf-8"))
            parsed.validate()
            concepts += 1
            fm = parsed.frontmatter
            if any("lens" in e for e in doc.normalize_verified(fm)):
                failures.append(f"{rel.as_posix()}: a lens verdict is in verified, where a reader counts it")
            want = entity_id(rel, fm)
            if want not in trust:
                failures.append(f"{rel.as_posix()}: khub query has no row {want}")
                continue
            compared += 1
            reference = doc.trust_tier(fm)
            if KHUB_RANK[trust[want]] > REFERENCE_RANK[reference]:
                failures.append(f"{rel.as_posix()}: khub reads {trust[want]}, the reference only {reference}")
        except Exception as e:  # the parser's own errors and anything it trips on
            failures.append(f"{rel.as_posix()}: {e}")
    for f in failures:
        print("FAIL", f)
    print(f"concepts={concepts} trust_compared={compared} failures={len(failures)}")
    return 1 if failures else 0


if __name__ == "__main__":
    sys.exit(main(Path(sys.argv[1]), Path(sys.argv[2]), Path(sys.argv[3])))
