#!/usr/bin/env node
'use strict';

// Run real-runtime acceptance against a fresh npm package installation.
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const { spawnSync } = require('node:child_process');
const target = process.argv[2] || process.env.EIGENFLUX_SDK_NODE_PACKAGE;
if (!target) throw new Error('Provide an SDK .tgz or an installed SDK package directory');
let packageRoot = path.resolve(target);
let temporary;
try {
  if (packageRoot.endsWith('.tgz')) {
    temporary = fs.mkdtempSync(path.join(os.tmpdir(), 'eigenflux-node-installed-'));
    const nodeDirectory = path.dirname(fs.realpathSync(process.execPath));
    const candidates = [process.env.npm_execpath,
      path.resolve(nodeDirectory, '../lib/node_modules/npm/bin/npm-cli.js'),
      path.resolve(nodeDirectory, 'node_modules/npm/bin/npm-cli.js'),
      '/usr/share/nodejs/npm/bin/npm-cli.js'];
    for (const item of (process.env.PATH || '').split(path.delimiter)) {
      for (const name of ['npm', 'npm.cmd']) {
        try {
          const real = fs.realpathSync(path.join(item, name));
          if (real.endsWith('npm-cli.js')) candidates.push(real);
          candidates.push(path.join(path.dirname(real), 'node_modules/npm/bin/npm-cli.js'));
        } catch { /* Ignore absent PATH entries. */ }
      }
    }
    const npm = candidates.find((file) => file && file.endsWith('npm-cli.js') && fs.existsSync(file));
    if (!npm) throw new Error('npm CLI unavailable for package acceptance');
    const installation = spawnSync(process.execPath, [npm, 'install', '--ignore-scripts', '--no-audit', '--no-fund', packageRoot], {
      cwd: temporary, stdio: 'inherit', windowsHide: true,
    });
    if (installation.status !== 0) throw new Error('SDK candidate installation failed');
    packageRoot = path.join(temporary, 'node_modules/@phronesis-io/eigenflux-sdk');
  }
  const metadata = JSON.parse(fs.readFileSync(path.join(packageRoot, 'package.json'), 'utf8'));
  if (metadata.name !== '@phronesis-io/eigenflux-sdk' || !packageRoot.split(path.sep).includes('node_modules')) {
    throw new Error('Installed acceptance requires the npm package inside node_modules');
  }
  const suffix = process.platform === 'win32' ? '.exe' : '';
  for (const name of ['eigenflux-sdk-launcher', 'eigenflux-sdk-runtime']) {
    if (!fs.statSync(path.join(packageRoot, 'bin', name + suffix)).isFile()) throw new Error('Installed runtime is missing');
  }
  const root = path.resolve(__dirname, '..');
  // An explicit relative entrypoint can select a version-specific fixture.
  const requested = process.argv[3] || process.env.EIGENFLUX_SDK_EXAMPLE_ENTRYPOINT;
  const candidates = fs.readdirSync(path.join(packageRoot, 'examples')).filter(name => name.endsWith('.mjs'));
  if (!requested && candidates.length !== 1) throw new Error('Select an unambiguous installed example entrypoint');
  const entry = path.resolve(packageRoot, requested || path.join('examples', candidates[0]));
  const real = fs.realpathSync(entry);
  if (!real.startsWith(fs.realpathSync(packageRoot) + path.sep) || !real.endsWith('.mjs')) {
    throw new Error('Example entrypoint must remain inside the installed package');
  }
  const current = metadata.license === 'SEE LICENSE IN LICENSE';
  const exampleFixture = current
    ? path.join(root, 'typescript/test/reference-agent-example.test.cjs')
    : path.join(root, 'scripts/tests/installed_example_compat.test.cjs');
  const result = spawnSync(process.execPath, ['--test', '--test-concurrency=1',
    path.join(root, 'typescript/test/runtime.test.cjs'),
    path.join(root, 'typescript/test/auto-update.test.cjs'),
    path.join(root, 'typescript/test/forced-stop.test.cjs'),
    exampleFixture], {
    cwd: root,
    env: { ...process.env, EIGENFLUX_SDK_NODE_PACKAGE: packageRoot, EIGENFLUX_SDK_EXAMPLE_ENTRYPOINT: entry },
    stdio: 'inherit',
    windowsHide: true,
  });
  process.exitCode = result.status ?? 1;
} finally {
  if (temporary) fs.rmSync(temporary, { recursive: true, force: true });
}
