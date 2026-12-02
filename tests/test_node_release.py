"""Node artifacts must retain platform fences and exclude private source/secrets."""

import hashlib
import io
import json
from pathlib import Path
import struct
import sys
import tarfile
import tempfile
import unittest
import zipfile

SCRIPTS = Path(__file__).resolve().parents[1] / "scripts"
sys.path.insert(0, str(SCRIPTS))
import build_node_release as build_node
import verify_node_packages as verify_node


class NodeReleaseSafety(unittest.TestCase):
    def test_release_requires_pinned_key_and_https(self):
        with self.assertRaisesRegex(ValueError, "pinned update key"):
            build_node.validate_options("0.1.3", "", "https://release.example.test/manifest", True)
        with self.assertRaisesRegex(ValueError, "HTTPS"):
            build_node.validate_options("0.1.3", "01" * 32, "http://release.example.test/manifest", True)
        for version in ("0.1.3 beta", "0.1.3 -X unsafe", "../0.1.3"):
            with self.assertRaises(ValueError):
                build_node.validate_options(version, "", "https://release.example.test/manifest", False)
        build_node.validate_options("0.1.3", "01" * 32, "https://release.example.test/manifest", True)

    def test_archive_member_allowlist_excludes_source_and_credentials(self):
        for name in ("package/src/client.ts", "package/dist/client.js.map", "package/private/key.pem",
                     "package/.env", "package/bin/../secret", "package/examples/credential.env",
                     "package/dist/private/../../src.ts", "package\\dist\\index.js"):
            with self.subTest(name=name):
                self.assertFalse(verify_node.allowed_file(name, "linux-amd64"))
        self.assertTrue(verify_node.allowed_file("package/dist/index.d.ts", "linux-amd64"))
        self.assertTrue(verify_node.allowed_file("package/examples/reference-agent.mts", "linux-amd64"))
        self.assertFalse(verify_node.allowed_file("package/bin/eigenflux-sdk-runtime", "windows-amd64"))

    def files(self):
        binary = bytearray(64)
        binary[:6] = b"\x7fELF\x02\x01"
        struct.pack_into("<H", binary, 18, 62)
        package = {
            "name": "@phronesis-io/eigenflux-sdk", "version": "0.1.3", "private": True,
            "license": "SEE LICENSE IN LICENSE", "main": "dist/index.js", "types": "dist/index.d.ts",
            "engines": {"node": "^22.13.0 || >=23.4.0"}, "os": ["linux"], "cpu": ["x64"],
        }
        files = {name: b"fixture" for name in ("README.md", "NOTICE", "THIRD_PARTY_NOTICES.txt", "dist/index.js", "dist/index.d.ts")}
        files.update({"examples/" + name: b"fixture" for name in build_node.EXAMPLES})
        files["package.json"] = json.dumps(package).encode()
        for name in ("LICENSE", "licenses/Apache-2.0.txt"):
            files[name] = (SCRIPTS.parent / name).read_bytes()
        for kind in ("runtime", "launcher"):
            files[f"bin/eigenflux-sdk-{kind}"] = bytes(binary)
        return files

    def artifact(self, directory, files, duplicate=False, link=False):
        artifact = Path(directory) / "eigenflux-sdk-0.1.3-linux-amd64.tgz"
        with tarfile.open(artifact, "w:gz") as archive:
            for name, raw in files.items():
                member = tarfile.TarInfo("package/" + name)
                member.mode = 0o755 if name.startswith("bin/") else 0o644
                member.size = len(raw)
                archive.addfile(member, io.BytesIO(raw))
            if duplicate:
                member = tarfile.TarInfo("package/README.md")
                archive.addfile(member, io.BytesIO(b""))
            if link:
                member = tarfile.TarInfo("package/dist/linked.js")
                member.type = tarfile.SYMTYPE
                member.linkname = "/private/secret"
                archive.addfile(member)
        metadata = {"version": "0.1.3", "target": "linux-amd64", "package": artifact.name,
                    "package_sha256": hashlib.sha256(artifact.read_bytes()).hexdigest()}
        for kind in ("runtime", "launcher"):
            metadata[f"{kind}_sha256"] = hashlib.sha256(files[f"bin/eigenflux-sdk-{kind}"]).hexdigest()
        artifact.with_suffix(".manifest.json").write_text(json.dumps(metadata))
        return artifact

    def test_well_formed_package_and_wrong_architecture(self):
        with tempfile.TemporaryDirectory() as directory:
            verify_node.verify(self.artifact(directory, self.files()))
            files = self.files()
            binary = bytearray(files["bin/eigenflux-sdk-runtime"])
            struct.pack_into("<H", binary, 18, 183)
            files["bin/eigenflux-sdk-runtime"] = bytes(binary)
            with self.assertRaisesRegex(AssertionError, "architecture mismatch"):
                verify_node.verify(self.artifact(directory, files))

    def test_archive_rejects_source_duplicates_and_links(self):
        for change in ("source", "duplicate", "link"):
            with self.subTest(change=change), tempfile.TemporaryDirectory() as directory:
                files = self.files()
                if change == "source":
                    files["src/client.ts"] = b"private implementation"
                artifact = self.artifact(directory, files, duplicate=change == "duplicate", link=change == "link")
                with self.assertRaises(AssertionError):
                    verify_node.verify(artifact)

    def test_package_rejects_install_scripts_dependencies_and_wrong_platform(self):
        for field, value in (("scripts", {"postinstall": "download"}), ("dependencies", {"runtime": "latest"}),
                             ("os", ["darwin"]), ("cpu", ["arm64"])):
            with self.subTest(field=field), tempfile.TemporaryDirectory() as directory:
                files = self.files()
                package = json.loads(files["package.json"])
                package[field] = value
                files["package.json"] = json.dumps(package).encode()
                with self.assertRaises(AssertionError):
                    verify_node.verify(self.artifact(directory, files))

    def test_package_checksum_prevents_tamper(self):
        with tempfile.TemporaryDirectory() as directory:
            artifact = self.artifact(directory, self.files())
            artifact.write_bytes(artifact.read_bytes() + b"tamper")
            with self.assertRaisesRegex(AssertionError, "checksum mismatch"):
                verify_node.verify(artifact)

    def test_package_rejects_node_range_that_includes_flag_required_sqlite(self):
        with tempfile.TemporaryDirectory() as directory:
            files = self.files()
            package = json.loads(files["package.json"])
            package["engines"]["node"] = ">=22.13.0"
            files["package.json"] = json.dumps(package).encode()
            with self.assertRaisesRegex(AssertionError, "unsupported Node.js engine range"):
                verify_node.verify(self.artifact(directory, files))

    def test_package_rejects_missing_or_conflicting_sdk_license(self):
        for change in ("missing", "text", "declaration"):
            with self.subTest(change=change), tempfile.TemporaryDirectory() as directory:
                files = self.files()
                if change == "missing":
                    del files["LICENSE"]
                elif change == "text":
                    files["LICENSE"] = b"MIT License"
                else:
                    package = json.loads(files["package.json"])
                    package["license"] = "Apache-2.0"
                    files["package.json"] = json.dumps(package).encode()
                with self.assertRaises(AssertionError):
                    verify_node.verify(self.artifact(directory, files))

    def test_reused_wheel_must_match_pinned_key_and_hash(self):
        with tempfile.TemporaryDirectory() as directory:
            wheel = Path(directory) / "fixture.whl"
            binaries = {f"eigenflux_sdk/bin/eigenflux-sdk-{kind}": kind.encode() for kind in ("runtime", "launcher")}
            with zipfile.ZipFile(wheel, "w") as archive:
                for name, raw in binaries.items():
                    archive.writestr(name, raw)
                archive.writestr("eigenflux_sdk/THIRD_PARTY_NOTICES.txt", "notices")
                for name in ("LICENSE", "licenses/Apache-2.0.txt"):
                    archive.writestr("eigenflux_sdk/" + name, (SCRIPTS.parent / name).read_bytes())
            metadata = {"version": "0.1.3", "target": "linux-amd64", "update_public_key": "01" * 32,
                        "wheel_sha256": hashlib.sha256(wheel.read_bytes()).hexdigest(),
                        "update_manifest_url": build_node.DEFAULT_MANIFEST_URL,
                        "runtime_sha256": hashlib.sha256(b"runtime").hexdigest(),
                        "launcher_sha256": hashlib.sha256(b"launcher").hexdigest()}
            wheel.with_suffix(".manifest.json").write_text(json.dumps(metadata))
            build_node.wheel_binaries(wheel, "0.1.3", "linux-amd64", "01" * 32)
            with self.assertRaisesRegex(AssertionError, "public key mismatch"):
                build_node.wheel_binaries(wheel, "0.1.3", "linux-amd64", "02" * 32)
            for cached_url, requested_url in (("https://other.example.test/manifest", build_node.DEFAULT_MANIFEST_URL),
                                               (build_node.DEFAULT_MANIFEST_URL, "https://other.example.test/manifest")):
                metadata["update_manifest_url"] = cached_url
                wheel.with_suffix(".manifest.json").write_text(json.dumps(metadata))
                with self.assertRaisesRegex(AssertionError, "update manifest URL mismatch"):
                    build_node.wheel_binaries(wheel, "0.1.3", "linux-amd64", "01" * 32, requested_url)
            metadata.pop("update_manifest_url")
            wheel.with_suffix(".manifest.json").write_text(json.dumps(metadata))
            with self.assertRaisesRegex(AssertionError, "missing update manifest URL"):
                build_node.wheel_binaries(wheel, "0.1.3", "linux-amd64", "01" * 32)
            metadata["update_manifest_url"] = build_node.DEFAULT_MANIFEST_URL
            wheel.with_suffix(".manifest.json").write_text(json.dumps(metadata))
            wheel.write_bytes(wheel.read_bytes() + b"tamper")
            with self.assertRaisesRegex(AssertionError, "checksum mismatch"):
                build_node.wheel_binaries(wheel, "0.1.3", "linux-amd64", "01" * 32)


if __name__ == "__main__":
    unittest.main()
