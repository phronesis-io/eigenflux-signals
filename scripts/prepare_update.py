#!/usr/bin/env python3
"""Prepare a local release payload from verified binary artifacts; never upload."""
import argparse
import hashlib
import json
from pathlib import Path
import re
import time
from urllib.parse import urlparse


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--artifacts", type=Path, required=True)
    parser.add_argument("--version", required=True)
    parser.add_argument("--min-launcher", required=True)
    parser.add_argument("--base-url", required=True)
    parser.add_argument("--output", type=Path, required=True)
    args = parser.parse_args()
    for version in (args.version, args.min_launcher):
        if not re.fullmatch(r"(?:0|[1-9][0-9]{0,8})\.(?:0|[1-9][0-9]{0,8})\.(?:0|[1-9][0-9]{0,8})", version):
            parser.error("numeric major.minor.patch required")
    url = urlparse(args.base_url)
    if url.scheme != "https" or not url.hostname or url.username or url.password or url.query or url.fragment:
        parser.error("HTTPS release base URL required")
    targets = {"linux-amd64": "manylinux_2_17_x86_64", "linux-arm64": "manylinux_2_17_aarch64",
               "darwin-amd64": "macosx_12_0_x86_64", "darwin-arm64": "macosx_12_0_arm64"}
    windows = {"windows-amd64": "win_amd64", "windows-arm64": "win_arm64"}
    present = [tag for tag in windows.values() if (args.artifacts / f"eigenflux_sdk-{args.version}-py3-none-{tag}.manifest.json").exists()]
    if present and len(present) != len(windows):
        parser.error("both Windows architectures are required for a Windows update channel")
    if present:
        targets.update(windows)
    artifacts = {}
    keys = set()
    for target, tag in targets.items():
        metadata = json.loads((args.artifacts / f"eigenflux_sdk-{args.version}-py3-none-{tag}.manifest.json").read_text())
        name = f"eigenflux-sdk-runtime-{args.version}-{target}" + (".exe" if target.startswith("windows-") else "")
        assert metadata["runtime_file"] == name and metadata["target"] == target and metadata["version"] == args.version
        raw = (args.artifacts / name).read_bytes()
        digest = hashlib.sha256(raw).hexdigest()
        assert metadata["runtime_size"] == len(raw) and metadata["runtime_sha256"] == digest
        assert 0 < len(raw) <= 32 << 20
        assert re.fullmatch(r"[0-9a-f]{64}", metadata["update_public_key"]), "build release artifacts with a pinned public key"
        keys.add(metadata["update_public_key"])
        artifacts[target] = {"url": args.base_url.rstrip("/") + "/" + name, "sha256": digest, "size": len(raw)}
    assert len(keys) == 1, "mixed trust roots"
    now = int(time.time())
    payload = {"schema": 1, "version": args.version, "min_launcher": args.min_launcher,
               "ipc": 1, "state_schema": 1, "issued_at": now, "expires_at": now + 30 * 86400, "artifacts": artifacts}
    with args.output.open("x") as file:
        file.write(json.dumps(payload, indent=2) + "\n")


if __name__ == "__main__":
    main()
