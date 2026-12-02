"""Published license bytes must match checkouts with Windows autocrlf enabled."""
from pathlib import Path
import subprocess
import tempfile
import unittest

ROOT = Path(__file__).resolve().parents[1]


class LicenseCheckout(unittest.TestCase):
    def test_autocrlf_keeps_published_license_bytes(self):
        names = ("LICENSE", "NOTICE", "licenses/Apache-2.0.txt")
        for attributes in (False, True):
            with self.subTest(attributes=attributes), tempfile.TemporaryDirectory() as temporary:
                repo = Path(temporary)
                subprocess.run(["git", "init", "--quiet", str(repo)], check=True)
                subprocess.run(["git", "config", "core.autocrlf", "true"], cwd=repo, check=True)
                if attributes:
                    (repo / ".gitattributes").write_bytes((ROOT / ".gitattributes").read_bytes())
                for name in names:
                    file = repo / name
                    file.parent.mkdir(parents=True, exist_ok=True)
                    raw = (ROOT / name).read_bytes().replace(b"\r\n", b"\n")
                    file.write_bytes(raw)
                image = b"\x89PNG\r\n\x1a\n\x00fixture\r\n"
                (repo / "fixture.png").write_bytes(image)
                subprocess.run(["git", "add", "--all"], cwd=repo, check=True,
                               stdout=subprocess.PIPE, stderr=subprocess.PIPE)
                checkout = repo / "checkout"
                subprocess.run(["git", "checkout-index", "--all", "--prefix=" + checkout.as_posix() + "/"],
                               cwd=repo, check=True, stdout=subprocess.PIPE, stderr=subprocess.PIPE)
                for name in names:
                    expected = (repo / name).read_bytes()
                    actual = (checkout / name).read_bytes()
                    self.assertEqual(actual.replace(b"\r\n", b"\n"), expected)
                    if attributes:
                        self.assertEqual(actual, expected, name)
                    else:
                        self.assertNotEqual(actual, expected, "negative control must reproduce CRLF mismatch")
                self.assertEqual((checkout / "fixture.png").read_bytes(), image)
