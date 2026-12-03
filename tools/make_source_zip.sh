#!/usr/bin/env bash
set -euo pipefail

cd "$(dirname "$0")/.."
zip_path=build/stadvdb-mco2-source.zip
draft_path=$zip_path.unscanned

mkdir -p build
rm -f "$zip_path" "$draft_path"
trap 'rm -f "$draft_path"' EXIT
git archive --format=zip --prefix=stadvdb-mco2/ -o "$draft_path" HEAD

python3 -I - "$draft_path" <<'PYTHON'
import gzip
import hashlib
import os
import re
import sys
import zipfile

PATTERNS = {
    "GitHub token": rb"ghp_[A-Za-z0-9]{10,}|github_pat_[A-Za-z0-9_]{10,}",
    "secret with a value": rb"(CLUSTER_SECRET|PUBLIC_CRASH_TOKEN)="
    rb"(?![\"']?(\s|$|\$|[\"'`]))",
    "private key header": rb"-----BEGIN [A-Z0-9 ]*PRIVATE KEY( BLOCK)?-----",
}

ALLOWED_ENV_FILES = {
    "deploy/env/central.env",
    "deploy/env/frag2.env",
    "deploy/env/frag3.env",
}
ALLOWED_SECRET_LINES = {
    ".env.example":
    "ed8b022c492d5bb96dd32043abad24b6bceab2f664748783f898d8d76eb9ec3e",
    "cmd/dev/cloudcheck_test.go":
    "94233e0901fac0898b3ff4801a5fc62d7ae306f34b732a1fcc4fb0a1ee056581",
    "deploy/env/central.env":
    "ed8b022c492d5bb96dd32043abad24b6bceab2f664748783f898d8d76eb9ec3e",
    "deploy/env/frag2.env":
    "ed8b022c492d5bb96dd32043abad24b6bceab2f664748783f898d8d76eb9ec3e",
    "deploy/env/frag3.env":
    "ed8b022c492d5bb96dd32043abad24b6bceab2f664748783f898d8d76eb9ec3e",
    "deploy/env/central.cloud.env.example":
    "45061596672b4d76270edb5cb4fc0164188676d3f0e5a10296b2ef86ea81342d",
    "deploy/env/frag2.cloud.env.example":
    "45061596672b4d76270edb5cb4fc0164188676d3f0e5a10296b2ef86ea81342d",
    "deploy/env/frag3.cloud.env.example":
    "45061596672b4d76270edb5cb4fc0164188676d3f0e5a10296b2ef86ea81342d",
}

path = sys.argv[1]
findings = []
allowed = []
with zipfile.ZipFile(path) as archive:
    names = [item.filename for item in archive.infolist() if not item.is_dir()]
    for name in names:
        short = name.partition("/")[2]
        if name.endswith(".env"):
            found = allowed if short in ALLOWED_ENV_FILES else findings
            found.append(f"{name}: file named *.env")
        data = archive.read(name)
        if name.endswith(".gz"):
            data = gzip.decompress(data)
        for kind, pattern in PATTERNS.items():
            for match in re.finditer(pattern, data):
                line = data.count(b"\n", 0, match.start()) + 1
                digest = hashlib.sha256(data.split(b"\n")[line - 1].strip()).hexdigest()
                known = kind == "secret with a value" and digest == ALLOWED_SECRET_LINES.get(short)
                (allowed if known else findings).append(f"{name}:{line}: {kind}")

print(f"files: {len(names)}")
print(f"size: {os.path.getsize(path) / 1e6:.1f} MB ({os.path.getsize(path)} bytes)")
print(f"scan: {f'FAIL, {len(findings)} findings (values not shown)' if findings else 'OK'}")
print(f"allowed: {len(allowed)} known development defaults, placeholders and test values")
for finding in findings:
    print(f"  {finding}")
sys.exit(1 if findings else 0)
PYTHON

mv "$draft_path" "$zip_path"
echo "wrote $zip_path from commit $(git rev-parse --short HEAD)"
