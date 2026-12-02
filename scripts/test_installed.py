#!/usr/bin/env python3
"""Run the compiled-runtime acceptance fixture using the installed wheel."""

import os
from pathlib import Path
import unittest

import eigenflux_sdk

package = Path(eigenflux_sdk.__file__).resolve().parent
assert "site-packages" in str(package), "run from a wheel-installed virtualenv"
binary = package / "bin" / ("eigenflux-sdk-launcher.exe" if os.name == "nt" else "eigenflux-sdk-launcher")
assert binary.is_file()
os.environ["EIGENFLUX_SDK_RUNTIME"] = str(binary)
tests = Path(__file__).resolve().parents[1] / "tests"
result = unittest.TextTestRunner(verbosity=2).run(unittest.defaultTestLoader.discover(str(tests)))
raise SystemExit(not result.wasSuccessful())
