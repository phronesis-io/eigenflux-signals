"""Platform tags must not advertise an OS older than the shipped executable."""
import importlib.util
from pathlib import Path
import struct
import hashlib
import io
import zipfile
import json
import subprocess
import sys
import tempfile
import unittest

spec = importlib.util.spec_from_file_location('verify_packages', Path(__file__).resolve().parents[1]/'scripts/verify_packages.py')
verify = importlib.util.module_from_spec(spec)
spec.loader.exec_module(verify)

class MacOSCompatibility(unittest.TestCase):
    def binary(self, major):
        header = struct.pack('<IIIIIIII',0xfeedfacf,0,0,2,1,24,0,0)
        return header+struct.pack('<IIIIII',0x32,24,1,major<<16,major<<16,0)

    def test_runtime_minimum_cannot_exceed_wheel_tag(self):
        with self.assertRaisesRegex(AssertionError,'unsupported macOS'):
            verify.validate_macos_target(self.binary(12),'macosx_11_0_arm64')
        verify.validate_macos_target(self.binary(12),'macosx_12_0_arm64')
        verify.validate_macos_target(self.binary(12),'macosx_13_0_x86_64')

    def test_truncated_macos_binary_is_rejected(self):
        with self.assertRaises(AssertionError):
            verify.validate_macos_target(self.binary(12)[:-1],'macosx_12_0_arm64')

    def test_linux_does_not_require_macho(self):
        verify.validate_macos_target(b'ELF','manylinux_2_17_aarch64')


class WindowsCompatibility(unittest.TestCase):
    def binary(self, machine):
        data=bytearray(128)
        data[:2]=b'MZ'
        struct.pack_into('<I',data,0x3c,64)
        data[64:68]=b'PE\x00\x00'
        struct.pack_into('<H',data,68,machine)
        struct.pack_into('<H',data,88,0x20b)
        return bytes(data)

    def test_pe_architecture_matches_wheel(self):
        verify.validate_windows_target(self.binary(0x8664),'win_amd64')
        verify.validate_windows_target(self.binary(0xaa64),'win_arm64')
        with self.assertRaisesRegex(AssertionError,'architecture mismatch'):
            verify.validate_windows_target(self.binary(0x8664),'win_arm64')

    def test_non_pe_or_truncated_executable_rejected(self):
        for data in (b'not executable',self.binary(0xaa64)[:80]):
            with self.assertRaises(AssertionError):
                verify.validate_windows_target(data,'win_arm64')


class UpdatePayloadPlatforms(unittest.TestCase):
    def test_legacy_and_windows_platform_sets(self):
        targets={'linux-amd64':'manylinux_2_17_x86_64','linux-arm64':'manylinux_2_17_aarch64',
                 'darwin-amd64':'macosx_12_0_x86_64','darwin-arm64':'macosx_12_0_arm64',
                 'windows-amd64':'win_amd64','windows-arm64':'win_arm64'}
        for count in (4,5,6):
            with self.subTest(platforms=count), tempfile.TemporaryDirectory() as root:
                directory=Path(root)
                for target,tag in list(targets.items())[:count]:
                    raw=('fixture:'+target).encode()
                    name='eigenflux-sdk-runtime-0.1.3-'+target+('.exe' if target.startswith('windows-') else '')
                    (directory/name).write_bytes(raw)
                    metadata={'version':'0.1.3','target':target,'runtime_file':name,'runtime_size':len(raw),
                              'runtime_sha256':hashlib.sha256(raw).hexdigest(),'update_public_key':'01'*32}
                    (directory/('eigenflux_sdk-0.1.3-py3-none-'+tag+'.manifest.json')).write_text(json.dumps(metadata))
                output=directory/'payload.json'
                result=subprocess.run([sys.executable,str(Path(__file__).resolve().parents[1]/'scripts/prepare_update.py'),
                                       '--artifacts',str(directory),'--version','0.1.3','--min-launcher','0.1.0',
                                       '--base-url','https://release.example.test/v0.1.3','--output',str(output)],capture_output=True,text=True)
                if count==5:
                    self.assertNotEqual(result.returncode,0)
                    self.assertFalse(output.exists())
                else:
                    self.assertEqual(result.returncode,0,result.stderr)
                    artifacts=json.loads(output.read_text())['artifacts']
                    self.assertEqual(len(artifacts),count)
                    for target in artifacts:
                        self.assertEqual(artifacts[target]['url'].endswith('.exe'),target.startswith('windows-'))


class WheelLicenseSafety(unittest.TestCase):
    def test_complete_terms_and_metadata_are_required(self):
        root = Path(__file__).resolve().parents[1]
        info = "eigenflux_sdk-0.1.4.dist-info/"
        metadata = ("Metadata-Version: 2.4\nName: eigenflux-sdk\nVersion: 0.1.4\n"
                    "License-Expression: LicenseRef-EigenFlux-SDK-Noncommercial\n"
                    "License-File: LICENSE\nLicense-File: licenses/Apache-2.0.txt\nLicense-File: NOTICE\n\n").encode()
        for change in ("valid", "missing", "text", "expression"):
            with self.subTest(change=change):
                files = {info + "METADATA": metadata}
                for name in ("LICENSE", "licenses/Apache-2.0.txt", "NOTICE"):
                    for prefix in ("eigenflux_sdk/", info + "licenses/"):
                        files[prefix + name] = (root / name).read_bytes()
                if change == "missing":
                    del files[info + "licenses/LICENSE"]
                elif change == "text":
                    files[info + "licenses/LICENSE"] = b"MIT License"
                elif change == "expression":
                    files[info + "METADATA"] = metadata.replace(b"LicenseRef-EigenFlux-SDK-Noncommercial", b"Apache-2.0")
                buffer = io.BytesIO()
                with zipfile.ZipFile(buffer, "w") as archive:
                    for name, raw in files.items():
                        archive.writestr(name, raw)
                with zipfile.ZipFile(buffer) as archive:
                    if change == "valid":
                        verify.validate_license(archive)
                    else:
                        with self.assertRaises((AssertionError, KeyError)):
                            verify.validate_license(archive)
