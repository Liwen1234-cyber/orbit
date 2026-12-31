#!/usr/bin/env python3
"""Validate that a release has a clear, version-scoped changelog section.

Usage:
  python3 scripts/check-release-notes.py 1.0.3

The release workflow calls this before compiling any artifact. If the section
for the requested version is missing or empty, the build fails instead of
publishing a release whose changes the user cannot identify.
"""

import re
import sys
from pathlib import Path

NOTES = Path(__file__).resolve().parents[1] / "docs/release-notes/RELEASE-NOTES.md"


def main() -> int:
    if len(sys.argv) != 2:
        print("usage: check-release-notes.py <version>", file=sys.stderr)
        return 2
    version = sys.argv[1].removeprefix("v")
    if not re.fullmatch(r"\d+\.\d+\.\d+(-[0-9A-Za-z.-]+)?", version):
        print(f"invalid version: {version!r}", file=sys.stderr)
        return 2
    if not NOTES.is_file():
        print(f"missing {NOTES}", file=sys.stderr)
        return 1
    text = NOTES.read_text(encoding="utf-8")
    heading = re.compile(rf"^## v?{re.escape(version)}\b", re.M)
    match = heading.search(text)
    if not match:
        print(
            f"missing release notes for v{version} in {NOTES.relative_to(NOTES.parents[2])}; "
            "add a '## v<version>' section describing what changed before tagging",
            file=sys.stderr,
        )
        return 1
    next_heading = re.search(r"^## ", text[match.end():], re.M)
    body = text[match.end():match.end() + next_heading.start()] if next_heading else text[match.end():]
    if not re.search(r"^### 修改内容", body, re.M):
        print(f"release notes for v{version} need a '### 修改内容' section", file=sys.stderr)
        return 1
    content = body.split("### 修改内容", 1)[1]
    if next_heading:
        content = content.split("---", 1)[0]
    if not re.search(r"^\s*[-*]\s+\S", content, re.M):
        print(f"release notes for v{version} need at least one concrete change bullet", file=sys.stderr)
        return 1
    print(f"release notes OK: v{version}")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
