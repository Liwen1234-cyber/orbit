#!/usr/bin/env python3
"""Print a version's release notes section as a GitHub Actions output."""

import re
import sys
from pathlib import Path

NOTES = Path(__file__).resolve().parents[1] / "docs/release-notes/RELEASE-NOTES.md"


def main() -> int:
    if len(sys.argv) != 2:
        print("usage: extract-release-notes.py <version>", file=sys.stderr)
        return 2
    version = sys.argv[1].removeprefix("v")
    text = NOTES.read_text(encoding="utf-8")
    match = re.search(rf"^## v?{re.escape(version)}\b.*$", text, re.M)
    if not match:
        print(f"missing release notes for v{version}", file=sys.stderr)
        return 1
    rest = text[match.end():]
    next_heading = re.search(r"^## ", rest, re.M)
    body = rest[:next_heading.start()] if next_heading else rest
    lines = body.strip().splitlines()
    # The section tail carries the document's `---` separator before the next
    # version's heading; the release body must not inherit it.
    while lines and lines[-1].strip() in ("---", ""):
        lines.pop()
    print("notes<<RELEASE_NOTES_EOF")
    print("\n".join(lines))
    print("RELEASE_NOTES_EOF")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
