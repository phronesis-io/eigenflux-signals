"""Verify immutable historical packages against an explicit reviewed release profile.

Current build verification remains strict in verify_node_packages. Historical
license and example layouts are accepted only for exact approved archive hashes.
"""
import hashlib
import json
from pathlib import Path, PurePosixPath
import tarfile

import verify_node_packages

PROFILES = Path(__file__).with_name('published-node-releases.json')


def profile(version: str, target: str):
    return json.loads(PROFILES.read_text()).get(version, {}).get(target)


def verify(artifact: Path, metadata: dict) -> None:
    approved = profile(metadata['version'], metadata['target'])
    assert approved is not None, 'no approved historical release profile'
    assert metadata == approved, 'historical release metadata differs from reviewed profile'
    assert hashlib.sha256(artifact.read_bytes()).hexdigest() == approved['package_sha256'], 'historical archive differs from reviewed release'
    with tarfile.open(artifact, 'r:gz') as archive:
        members = archive.getmembers()
        names = [m.name for m in members]
        assert len(names) == len(set(names)), 'duplicate historical archive members'
        for member in members:
            path = PurePosixPath(member.name)
            assert member.isfile() and not path.is_absolute() and '..' not in path.parts and '\\' not in member.name
            assert member.name.startswith('package/')
        package = json.loads(archive.extractfile('package/package.json').read())
        assert package['version'] == approved['version'] and package['private'] is True
        assert package['license'] == 'UNLICENSED', 'historical license policy mismatch'
        assert not any(package.get(key) for key in ('scripts', 'dependencies', 'optionalDependencies', 'devDependencies'))
        suffix = '.exe' if approved['target'].startswith('windows-') else ''
        for kind in ('runtime', 'launcher'):
            raw = archive.extractfile(f'package/bin/eigenflux-sdk-{kind}{suffix}').read()
            assert hashlib.sha256(raw).hexdigest() == approved[f'{kind}_sha256']
            verify_node_packages.validate_binary(raw, approved['target'])
        assert archive.extractfile('package/THIRD_PARTY_NOTICES.txt').read()
        assert archive.extractfile('package/examples/LICENSE').read().startswith(b'MIT License')
