#!/usr/bin/env python3
"""Validate anonymous Node packages and run installed, isolated host acceptance."""

import argparse
import hashlib
import json
from pathlib import Path
import platform
import re
import subprocess
import tempfile

import build_release
import verify_node_packages
import verify_published_node
from validate_public_release import PUBLIC, PUBLIC_KEY, ROOT, download


MANIFEST_URL = f"{PUBLIC}/sdk-stable/manifest.json"


def validate(version: str) -> dict:
    arch = "arm64" if platform.machine().lower() in ("arm64", "aarch64") else "amd64"
    system = {"Windows": "windows", "Darwin": "darwin", "Linux": "linux"}[platform.system()]
    target = f"{system}-{arch}"
    name = f"eigenflux-sdk-{version}-{target}.tgz"
    origin = f"{PUBLIC}/v{version}"
    metadata = json.loads(download(f"{origin}/{name.removesuffix('.tgz')}.manifest.json"))
    assert metadata["version"] == version and metadata["target"] == target, "release identity mismatch"
    assert metadata["package"] == name, "package filename mismatch"
    assert metadata["update_public_key"] == PUBLIC_KEY, "publisher key mismatch"
    assert metadata["update_manifest_url"] == MANIFEST_URL, "update channel mismatch"
    wheel = f"eigenflux_sdk-{version}-py3-none-{build_release.TARGETS[target]}.manifest.json"
    wheel_metadata = json.loads(download(f"{origin}/{wheel}"))
    assert wheel_metadata["version"] == version and wheel_metadata["target"] == target
    assert wheel_metadata["update_public_key"] == PUBLIC_KEY, "wheel publisher key mismatch"
    assert wheel_metadata["update_manifest_url"] == MANIFEST_URL, "wheel update channel mismatch"
    for kind in ("runtime", "launcher"):
        assert metadata[f"{kind}_sha256"] == wheel_metadata[f"{kind}_sha256"], "Node/wheel binary mismatch"
    assert metadata["source_wheel_sha256"] == wheel_metadata["wheel_sha256"], "source wheel mismatch"
    with tempfile.TemporaryDirectory(prefix="sdk-public-node-") as directory:
        artifact = Path(directory) / name
        artifact.write_bytes(download(f"{origin}/{name}"))
        assert hashlib.sha256(artifact.read_bytes()).hexdigest() == metadata["package_sha256"], "package checksum mismatch"
        artifact.with_suffix(".manifest.json").write_text(json.dumps(metadata))
        # Verifies archive allowlist, hashes of both embedded Go binaries,
        # architecture, executable permissions and dependency/install fences.
        historical = verify_published_node.profile(version, target) is not None
        if historical:
            verify_published_node.verify(artifact, metadata)
        else:
            verify_node_packages.verify(artifact)
        subprocess.run(["node", str(ROOT / "scripts/test_node_installed.cjs"), str(artifact)], cwd=ROOT, check=True)
    return {
        "version": version,
        "target": target,
        "anonymous_node_package_install": True,
        "package_sha256": metadata["package_sha256"],
        "same_go_binaries_as_public_wheel": True,
        "publisher_key_and_stable_url_pinned": True,
        "installed_fixture_suite": ["delivery_and_restart", "signed_upgrade_and_rollback", "forced_stop_and_worker_cleanup", "installed_example_durable_inbox"],
        "archive_policy": "reviewed_immutable_release" if historical else "current_noncommercial_build",
    }


def main() -> None:
    parser = argparse.ArgumentParser()
    parser.add_argument("--version", required=True)
    args = parser.parse_args()
    assert re.fullmatch(r"\d+\.\d+\.\d+", args.version), "invalid numeric release version"
    evidence = validate(args.version)
    Path("public-node-release-evidence.json").write_text(json.dumps(evidence, indent=2) + "\n")


if __name__ == "__main__":
    main()
