#!/usr/bin/env python3
"""Reject source-bearing SDK artifacts and verify wheel member hashes."""

import base64
import csv
from email.parser import BytesParser
import hashlib
import io
import json
import re
import struct
from pathlib import Path
import sys
import zipfile

def validate_macos_target(data: bytes, tag: str) -> None:
    target = re.search(r"macosx_(\d+)_(\d+)_", tag)
    if not target:
        return
    assert data[:4] == b"\xcf\xfa\xed\xfe", "expected 64-bit little-endian Mach-O"
    assert len(data) >= 32, "truncated Mach-O header"
    count = struct.unpack_from("<I", data, 16)[0]
    offset = 32
    minimums = []
    for _ in range(count):
        assert offset + 8 <= len(data), "truncated load command"
        command, size = struct.unpack_from("<II", data, offset)
        assert size >= 8 and offset + size <= len(data), "invalid load command size"
        if command == 0x32:
            assert size >= 24, "invalid LC_BUILD_VERSION"
            value = struct.unpack_from("<I", data, offset + 12)[0]
            minimums.append((value >> 16, (value >> 8) & 255))
        elif command == 0x24:
            assert size >= 16, "invalid LC_VERSION_MIN_MACOSX"
            value = struct.unpack_from("<I", data, offset + 8)[0]
            minimums.append((value >> 16, (value >> 8) & 255))
        offset += size
    assert minimums, "missing macOS minimum version"
    advertised = tuple(map(int, target.groups()))
    assert max(minimums) <= advertised, "wheel advertises unsupported macOS version"


def validate_windows_target(data: bytes, tag: str) -> None:
    machine = 0x8664 if "win_amd64" in tag else (0xAA64 if "win_arm64" in tag else None)
    if machine is None:
        return
    assert len(data) >= 64 and data[:2] == b"MZ", "expected Windows PE executable"
    offset = struct.unpack_from("<I", data, 0x3C)[0]
    assert offset >= 64 and offset + 26 <= len(data), "truncated PE header"
    assert data[offset:offset+4] == b"PE\x00\x00", "invalid PE signature"
    assert struct.unpack_from("<H", data, offset+4)[0] == machine, "Windows wheel architecture mismatch"
    assert struct.unpack_from("<H", data, offset+24)[0] == 0x20B, "expected PE32+ executable"


def validate_license(archive: zipfile.ZipFile) -> None:
    info = next(name.removesuffix("METADATA") for name in archive.namelist() if name.endswith(".dist-info/METADATA"))
    metadata = BytesParser().parsebytes(archive.read(info + "METADATA"))
    assert metadata["Metadata-Version"] == "2.4", "license metadata version mismatch"
    assert metadata["License-Expression"] == "LicenseRef-EigenFlux-SDK-Noncommercial", "license expression mismatch"
    assert metadata["License"] is None, "conflicting legacy license field"
    assert metadata.get_all("License-File") == ["LICENSE", "licenses/Apache-2.0.txt", "NOTICE"], "missing license file declarations"
    root = Path(__file__).resolve().parents[1]
    for name in ("LICENSE", "licenses/Apache-2.0.txt", "NOTICE"):
        expected = (root / name).read_bytes()
        assert archive.read("eigenflux_sdk/" + name) == expected, "SDK license text mismatch"
        assert archive.read(info + "licenses/" + name) == expected, "wheel license text mismatch"


def main():
    wheels = sorted(Path(sys.argv[1]).glob("*.whl"))
    assert wheels, "no wheel artifacts found"
    for wheel in wheels:
        with zipfile.ZipFile(wheel) as archive:
            names = archive.namelist()
            assert len(names) == 14 and len(set(names)) == 14, names
            validate_license(archive)
            assert "eigenflux_sdk/THIRD_PARTY_NOTICES.txt" in names
            assert not any(name.endswith((".go", ".mod", ".sum", ".a", ".c", ".h")) for name in names), names
            runtime = [name for name in names if name.startswith("eigenflux_sdk/bin/")]
            assert len(runtime) == 2
            assert any("launcher" in name for name in runtime)
            for name in runtime:
                assert archive.getinfo(name).external_attr >> 16 & 0o111
            binary_contents = {name: archive.read(name) for name in runtime}
            for content in binary_contents.values():
                validate_macos_target(content, wheel.name)
                validate_windows_target(content, wheel.name)
            if "-win_" in wheel.name:
                assert all(name.endswith(".exe") for name in runtime)
            record = next(name for name in names if name.endswith(".dist-info/RECORD"))
            for name, digest, size in csv.reader(io.StringIO(archive.read(record).decode())):
                if name == record:
                    continue
                content = archive.read(name)
                actual = base64.urlsafe_b64encode(hashlib.sha256(content).digest()).rstrip(b"=").decode()
                assert digest == f"sha256={actual}" and len(content) == int(size), name
        metadata = json.loads(wheel.with_suffix(".manifest.json").read_text())
        binary_path = wheel.parent / metadata["runtime_file"]
        assert binary_path.parent == wheel.parent
        assert binary_path.stat().st_size == metadata["runtime_size"]
        assert hashlib.sha256(binary_path.read_bytes()).hexdigest() == metadata["runtime_sha256"]
        assert hashlib.sha256(wheel.read_bytes()).hexdigest() == metadata["wheel_sha256"]
        core = next(data for name, data in binary_contents.items() if "eigenflux-sdk-runtime" in name)
        launcher = next(data for name, data in binary_contents.items() if "eigenflux-sdk-launcher" in name)
        assert hashlib.sha256(core).hexdigest() == metadata["runtime_sha256"]
        assert hashlib.sha256(launcher).hexdigest() == metadata["launcher_sha256"]
        print(f"verified {wheel.name}")


if __name__ == "__main__":
    main()
