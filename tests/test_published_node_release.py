"""Historical compatibility never relaxes current package verification."""
import copy
import json
from pathlib import Path
import sys
import tempfile
import unittest

SCRIPTS = Path(__file__).resolve().parents[1] / 'scripts'
sys.path.insert(0, str(SCRIPTS))
import verify_published_node


class PublishedNodeProfiles(unittest.TestCase):
    def test_only_reviewed_immutable_releases_have_a_profile(self):
        profiles = json.loads(verify_published_node.PROFILES.read_text())
        self.assertEqual(set(profiles), {'0.1.4'})
        self.assertEqual(len(profiles['0.1.4']), 6)
        self.assertIsNone(verify_published_node.profile('0.1.5', 'linux-amd64'))

    def test_metadata_change_and_repacked_archive_fail_closed(self):
        approved = verify_published_node.profile('0.1.4', 'linux-amd64')
        with tempfile.TemporaryDirectory() as directory:
            artifact = Path(directory) / approved['package']
            artifact.write_bytes(b'repacked archive')
            changed = copy.deepcopy(approved)
            changed['launcher_sha256'] = '00' * 32
            with self.assertRaisesRegex(AssertionError, 'metadata differs'):
                verify_published_node.verify(artifact, changed)
            with self.assertRaisesRegex(AssertionError, 'archive differs'):
                verify_published_node.verify(artifact, approved)
