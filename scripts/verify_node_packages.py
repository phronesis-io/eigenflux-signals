#!/usr/bin/env python3
"""Verify platform npm archive contents, platform executables, checksums and package fences."""

import hashlib
import json
from pathlib import Path, PurePosixPath
import struct
import sys
import tarfile

import build_node_release
import build_release
import verify_packages


def validate_binary(data: bytes, target: str) -> None:
    tag = build_release.TARGETS[target]
    verify_packages.validate_windows_target(data, tag)
    verify_packages.validate_macos_target(data, tag)
    if target.startswith("linux-"):
        assert data[:5] == b"\x7fELF\x02" and len(data) >= 20, "expected ELF64 executable"
        assert data[5] == 1, "expected little-endian executable"
        assert struct.unpack_from("<H", data, 18)[0] == (62 if target.endswith("amd64") else 183), "Linux architecture mismatch"
    elif target.startswith("darwin-"):
        assert struct.unpack_from("<I", data, 4)[0] == (0x1000007 if target.endswith("amd64") else 0x100000C), "macOS architecture mismatch"


def allowed_file(name: str, target: str) -> bool:
    path = PurePosixPath(name)
    if path.is_absolute() or ".." in path.parts or "\\" in name or not name.startswith("package/"):
        return False
    relative = name.removeprefix("package/")
    if relative in {"package.json", "README.md", "NOTICE", "THIRD_PARTY_NOTICES.txt", "LICENSE", "licenses/Apache-2.0.txt"}:
        return True
    if relative.startswith("dist/"):
        return relative.endswith((".js", ".d.ts")) and not any(part.startswith(".") for part in path.parts)
    if relative.startswith("examples/"):
        return relative.removeprefix("examples/") in build_node_release.EXAMPLES
    suffix = ".exe" if target.startswith("windows-") else ""
    return relative in {f"bin/eigenflux-sdk-runtime{suffix}", f"bin/eigenflux-sdk-launcher{suffix}"}


def verify(artifact: Path) -> None:
    metadata = json.loads(artifact.with_suffix(".manifest.json").read_text())
    target = metadata["target"]
    assert target in build_node_release.TARGETS, "unknown package target"
    assert artifact.name == f'eigenflux-sdk-{metadata["version"]}-{target}.tgz' == metadata["package"], "package identity mismatch"
    assert hashlib.sha256(artifact.read_bytes()).hexdigest() == metadata["package_sha256"], "package checksum mismatch"
    with tarfile.open(artifact, "r:gz") as archive:
        members = archive.getmembers()
        names = [member.name for member in members]
        assert len(names) == len(set(names)), "duplicate package members"
        assert all(member.isfile() and allowed_file(member.name, target) for member in members), "unexpected package member"
        data = {member.name.removeprefix("package/"): archive.extractfile(member).read() for member in members}
        required = {"package.json", "README.md", "NOTICE", "THIRD_PARTY_NOTICES.txt", "LICENSE", "licenses/Apache-2.0.txt", "dist/index.js", "dist/index.d.ts"}
        required.update("examples/" + name for name in build_node_release.EXAMPLES)
        assert required.issubset(data), "missing package files"
        package = json.loads(data["package.json"])
        assert package["name"] == "@phronesis-io/eigenflux-sdk" and package["version"] == metadata["version"]
        assert package["os"] == [build_node_release.TARGETS[target][0]] and package["cpu"] == [build_node_release.TARGETS[target][1]], "package platform mismatch"
        assert package["private"] is True and package["license"] == "SEE LICENSE IN LICENSE", "SDK license declaration mismatch"
        for name in ("LICENSE", "licenses/Apache-2.0.txt"):
            assert data[name] == (build_release.ROOT / name).read_bytes(), "SDK license text mismatch"
        assert package["main"] == "dist/index.js" and package["types"] == "dist/index.d.ts"
        assert package["engines"]["node"] == "^22.13.0 || >=23.4.0", "unsupported Node.js engine range"
        assert not any(package.get(key) for key in ("scripts", "dependencies", "optionalDependencies", "devDependencies")), "runtime package must not execute installers or fetch dependencies"
        suffix = ".exe" if target.startswith("windows-") else ""
        for kind in ("runtime", "launcher"):
            name = f"bin/eigenflux-sdk-{kind}{suffix}"
            raw = data[name]
            assert hashlib.sha256(raw).hexdigest() == metadata[f"{kind}_sha256"], "binary checksum mismatch"
            validate_binary(raw, target)
            if not target.startswith("windows-"):
                assert next(member for member in members if member.name == "package/" + name).mode & 0o111, "binary is not executable"
    print(f"verified {artifact.name}")


def main() -> None:
    artifacts = sorted(Path(sys.argv[1]).glob("*.tgz"))
    assert artifacts, "no npm artifacts found"
    for artifact in artifacts:
        verify(artifact)


if __name__ == "__main__":
    main()
