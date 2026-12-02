'use strict';

const { test } = require('node:test');
const assert = require('node:assert/strict');
const { mkdtempSync, rmSync, statSync, symlinkSync, writeFileSync } = require('node:fs');
const { tmpdir } = require('node:os');
const { dirname, join, resolve } = require('node:path');
const { pathToFileURL } = require('node:url');
const { DatabaseSync } = require('node:sqlite');
const { spawn, spawnSync } = require('node:child_process');
const { once } = require('node:events');

const example = process.env.EIGENFLUX_SDK_EXAMPLE_ENTRYPOINT || (process.env.EIGENFLUX_SDK_NODE_PACKAGE
  ? join(process.env.EIGENFLUX_SDK_NODE_PACKAGE, 'examples/reference-agent.mjs')
  : resolve(__dirname, '../build/examples/reference-agent.mjs'));

function delivery(batchId, overrides = {}) {
  const items = [{ item_id: '9223372036854775806', summary: 'Original information', url: 'https://example.org/source' }];
  return {
    batchId, sequence: 1, agentId: '9223372036854775805',
    feed: { schema_version: '2', impression_id: 'fixture', matching_version: 1, items },
    items, deadlineAt: Date.now() + 30_000, cancelled: false,
    signal: new AbortController().signal, ...overrides,
  };
}

test('Example Agent inbox durably deduplicates batches and cross-batch items across restart', async () => {
  const { ReferenceInbox } = await import(pathToFileURL(example).href);
  const directory = mkdtempSync(join(tmpdir(), 'reference-agent-inbox-'));
  const path = join(directory, 'inbox.sqlite');
  try {
    let inbox = new ReferenceInbox(path);
    const first = inbox.accept(delivery('batch-1'));
    assert.equal(first.status, 'accepted');
    assert.equal(inbox.accept(delivery('batch-1')).receipt, first.receipt);
    inbox.close();
    inbox = new ReferenceInbox(path);
    assert.equal(inbox.status('batch-1').receipt, first.receipt);
    assert.equal(inbox.accept(delivery('batch-2', { sequence: 2 })).status, 'accepted');
    inbox.close();
    const inspect = new DatabaseSync(path);
    assert.equal(inspect.prepare('SELECT count(*) AS n FROM batches').get().n, 2);
    assert.equal(inspect.prepare('SELECT count(*) AS n FROM items').get().n, 1);
    const item = inspect.prepare('SELECT item_id, payload FROM items').get();
    assert.equal(item.item_id, '9223372036854775806');
    assert.equal(JSON.parse(item.payload).url, 'https://example.org/source');
    inspect.close();
    if (process.platform !== 'win32') assert.equal(statSync(path).mode & 0o777, 0o600);
  } finally { rmSync(directory, { recursive: true, force: true }); }
});

test('Example Agent does not acknowledge cancelled or partially written work', async () => {
  const { ReferenceInbox } = await import(pathToFileURL(example).href);
  const directory = mkdtempSync(join(tmpdir(), 'reference-agent-cancel-'));
  const inbox = new ReferenceInbox(join(directory, 'inbox.sqlite'));
  try {
    assert.equal(inbox.accept(delivery('cancelled', { cancelled: true })).status, 'busy');
    assert.equal(inbox.status('cancelled').status, 'not_accepted');
    const invalid = delivery('invalid', { items: [{ item_id: 42 }] });
    assert.equal(inbox.accept(invalid).status, 'unknown');
    assert.equal(inbox.status('invalid').status, 'not_accepted');
    assert.equal(inbox.accept(delivery('invalid')).status, 'accepted');
  } finally { inbox.close(); rmSync(directory, { recursive: true, force: true }); }
});

test('Example Agent resolves storage failures as unknown without exposing private data', async () => {
  const { ReferenceInbox } = await import(pathToFileURL(example).href);
  const directory = mkdtempSync(join(tmpdir(), 'reference-agent-storage-'));
  const inbox = new ReferenceInbox(join(directory, 'inbox.sqlite'));
  inbox.close();
  try {
    assert.equal(inbox.status('unresolved').status, 'unknown');
    assert.equal(inbox.accept(delivery('unresolved')).status, 'unknown');
  } finally { rmSync(directory, { recursive: true, force: true }); }
});

test('failed commit and rollback cannot expose uncommitted rows as accepted receipts', async () => {
  const { ReferenceInbox } = await import(pathToFileURL(example).href);
  const directory = mkdtempSync(join(tmpdir(), 'reference-agent-uncertain-'));
  const path = join(directory, 'inbox.sqlite');
  let inbox = new ReferenceInbox(path);
  const execute = DatabaseSync.prototype.exec;
  try {
    DatabaseSync.prototype.exec = function (statement) {
      if (statement === 'COMMIT' || statement === 'ROLLBACK') throw new Error('injected_storage_failure');
      return execute.call(this, statement);
    };
    assert.equal(inbox.accept(delivery('uncertain')).status, 'unknown');
    assert.equal(inbox.status('uncertain').status, 'unknown');
    assert.equal(inbox.accept(delivery('another')).status, 'unknown');
    const independent = new DatabaseSync(path);
    assert.equal(independent.prepare('SELECT count(*) AS n FROM batches').get().n, 0);
    independent.close();
    DatabaseSync.prototype.exec = execute;
    inbox.close();
    inbox = new ReferenceInbox(path);
    assert.equal(inbox.status('uncertain').status, 'not_accepted');
    assert.equal(inbox.accept(delivery('uncertain')).status, 'accepted');
  } finally {
    DatabaseSync.prototype.exec = execute;
    inbox.close();
    rmSync(directory, { recursive: true, force: true });
  }
});

test('invalid Example Agent configuration leaves no process signal listeners behind', async () => {
  const { main } = await import(pathToFileURL(example).href);
  const settings = {
    EIGENFLUX_BASE_URL: 'https://fixture.invalid',
    EIGENFLUX_APP_CREDENTIAL: 'fixture-credential',
    EXAMPLE_AGENT_POLL_SECONDS: 'not-a-number',
    EXAMPLE_AGENT_STATE_DIR: tmpdir(), EXAMPLE_AGENT_INBOX_FILE: join(tmpdir(), 'fixture-inbox.sqlite'),
    EXAMPLE_AGENT_CONTEXT_FILE: join(tmpdir(), 'context.json'), EXAMPLE_AGENT_ID: 'fixture-agent',
    EXAMPLE_AGENT_PRODUCT_NAME: 'reference-agent', EXAMPLE_AGENT_PRODUCT_VERSION: '2.0.0',
  };
  const previous = Object.fromEntries(Object.keys(settings).map((key) => [key, process.env[key]]));
  const interrupts = process.listenerCount('SIGINT');
  const terminations = process.listenerCount('SIGTERM');
  try {
    Object.assign(process.env, settings);
    await assert.rejects(main(), /invalid SDK client options/);
    assert.equal(process.listenerCount('SIGINT'), interrupts);
    assert.equal(process.listenerCount('SIGTERM'), terminations);
  } finally {
    for (const [key, value] of Object.entries(previous)) {
      if (value === undefined) delete process.env[key];
      else process.env[key] = value;
    }
  }
});

test('Example Agent CLI starts main through ordinary and linked example directories', async (t) => {
  const directory = mkdtempSync(join(tmpdir(), 'reference-agent-cli-'));
  const environment = join(directory, 'reference-agent.env');
  const linked = join(directory, 'linked-examples');
  writeFileSync(environment, '# Application configuration is intentionally absent.\n', { mode: 0o600 });
  symlinkSync(dirname(resolve(example)), linked, process.platform === 'win32' ? 'junction' : 'dir');
  const childEnvironment = { ...process.env };
  delete childEnvironment.EIGENFLUX_BASE_URL;
  delete childEnvironment.EIGENFLUX_APP_CREDENTIAL;
  try {
    for (const [name, entrypoint] of [['ordinary', example], ['linked', join(linked, 'reference-agent.mjs')]]) {
      await t.test(name, () => {
        const result = spawnSync(process.execPath, ['--env-file=' + environment, entrypoint], {
          cwd: directory, env: childEnvironment, encoding: 'utf8', timeout: 10_000, windowsHide: true,
        });
        assert.ifError(result.error);
        assert.equal(result.status, 1, result.stderr);
        assert.match(result.stderr, /Example Agent SDK stopped; inspect private configuration and local state\./);
      });
    }
  } finally { rmSync(directory, { recursive: true, force: true }); }
});

test('Example Agent stdin import exposes the inbox without starting main', () => {
  const childEnvironment = { ...process.env };
  delete childEnvironment.EIGENFLUX_BASE_URL;
  delete childEnvironment.EIGENFLUX_APP_CREDENTIAL;
  const result = spawnSync(process.execPath, ['--input-type=module', '-'], {
    input: `import { ReferenceInbox } from ${JSON.stringify(pathToFileURL(example).href)};
      if (typeof ReferenceInbox !== 'function') throw new Error('inbox_export_missing');
      console.info('inbox_imported');`,
    env: childEnvironment, encoding: 'utf8', timeout: 10_000, windowsHide: true,
  });
  assert.ifError(result.error);
  assert.equal(result.status, 0, result.stderr);
  assert.equal(result.stdout.trim(), 'inbox_imported');
  assert.doesNotMatch(result.stderr, /Example Agent SDK stopped/);
});

test('installed Example Agent main uses private configuration and receives Feed through the bundled launcher', {
  timeout: 45_000,
  skip: process.env.EIGENFLUX_SDK_NODE_PACKAGE ? false : 'Runs during fresh npm package acceptance',
}, async (t) => {
  const { RuntimeFixture, waitFor } = require('./fixture-runtime.cjs');
  const fixture = await new RuntimeFixture().start();
  const context = join(fixture.directory, 'context.json');
  const environment = join(fixture.directory, 'reference-agent.env');
  writeFileSync(context, JSON.stringify({ summary: 'Private Example Agent fixture focus' }), { mode: 0o600 });
  writeFileSync(environment,
    `EIGENFLUX_BASE_URL='${fixture.baseUrl}'\nEIGENFLUX_APP_CREDENTIAL='private-fixture-credential'\n`,
    { mode: 0o600 });
  // Import the actual installed main. The harness emits SIGINT in-process so
  // Windows exercises graceful shutdown too, rather than forced TerminateProcess.
  const harness = `import { main } from ${JSON.stringify(pathToFileURL(example).href)};
    process.stdin.once('data', () => { process.stdin.pause(); process.emit('SIGINT'); });
    await main();`;
  const childEnvironment = {
    ...process.env,
    EXAMPLE_AGENT_STATE_DIR: fixture.directory,
    EXAMPLE_AGENT_INBOX_FILE: join(fixture.directory, "explicit-receipts.sqlite"),
    EXAMPLE_AGENT_PRODUCT_NAME: "reference-agent",
    EXAMPLE_AGENT_CONTEXT_FILE: context,
    EXAMPLE_AGENT_ID: 'reference-agent-fixture-agent',
    EXAMPLE_AGENT_PRODUCT_VERSION: '2.0.0',
    EXAMPLE_AGENT_POLL_SECONDS: '3600',
  };
  delete childEnvironment.EIGENFLUX_BASE_URL;
  delete childEnvironment.EIGENFLUX_APP_CREDENTIAL;
  const child = spawn(process.execPath, ['--env-file=' + environment, '--input-type=module', '-e', harness], {
    cwd: fixture.directory,
    env: childEnvironment,
    stdio: ['pipe', 'pipe', 'pipe'], windowsHide: true,
  });
  let output = '';
  child.stdout.on('data', (bytes) => { output += bytes.toString(); });
  child.stderr.on('data', () => {});
  const closed = once(child, 'close');
  t.after(async () => {
    if (child.exitCode === null) { child.stdin.end('stop\n'); await closed; }
    await fixture.close();
  });
  await waitFor(() => fixture.state()?.delivery?.phase === 'accepted', 'Example Agent example did not durably accept Feed', 25_000);
  child.stdin.end('stop\n');
  const [code] = await closed;
  assert.equal(code, 0);
  assert.equal(fixture.feedCalls, 1);
  const database = new DatabaseSync(join(fixture.directory, 'explicit-receipts.sqlite'));
  assert.equal(database.prepare('SELECT count(*) AS n FROM batches').get().n, 1);
  assert.equal(database.prepare('SELECT item_id FROM items').get().item_id, '9007199254740993');
  database.close();
  assert(!output.includes('private-fixture-credential'));
  assert(!output.includes('Private Example Agent fixture focus'));
});


test('explicit store retains committed unknown receipt through real core restart', { timeout: 60000 }, async (t) => {
  const { ReferenceInbox, openReceiptStore } = await import(pathToFileURL(example).href);
  const { RuntimeFixture, sdk, waitFor } = require('./fixture-runtime.cjs');
  const { DeliveryResult } = sdk;
  const fixture = await new RuntimeFixture().start();
  const path = join(fixture.directory, 'preexisting-receipts.sqlite');
  let store = new ReferenceInbox(path);
  let effects = 0;
  let client;
  t.after(async () => { if (client) await client.stop(); store.close(); await fixture.close(); });
  let fixtureDelivery;
  client = fixture.client((batch) => { fixtureDelivery = batch; effects++; store.accept(batch); return DeliveryResult.unknown(); });
  await client.waitUntilRegistered();
  await waitFor(() => fixture.state()?.delivery?.phase === 'unknown', 'unknown not persisted');
  await client.stop(); store.close();
  const previous = fixture.state();
  // A wrong new filename must never create an empty authoritative queue.
  assert.throws(() => openReceiptStore(fixture.directory, join(fixture.directory, 'wrong.sqlite'), true), /existing_receipt_store_required/);
  store = openReceiptStore(fixture.directory, path, true);
  assert.equal(store.status(fixtureDelivery.batchId).status, 'accepted');
  client = fixture.client((batch) => { effects++; return store.accept(batch); }, { deliveryStatus: (batch) => store.status(batch.batchId) });
  await client.waitUntilRegistered();
  await waitFor(() => fixture.state()?.delivery?.phase === 'accepted', 'receipt not recovered', 45000);
  await client.stop();
  assert.equal(effects, 1); assert.equal(fixture.feedCalls, 1);
  for (const key of ['agent_id', 'installation_id', 'external_agent_id']) assert.equal(fixture.state()[key], previous[key]);
  const other = new ReferenceInbox(join(fixture.directory, 'other-existing.sqlite')); other.close();
  assert.throws(() => openReceiptStore(fixture.directory, join(fixture.directory, 'other-existing.sqlite'), true), /receipt_store_binding_mismatch/);
});
