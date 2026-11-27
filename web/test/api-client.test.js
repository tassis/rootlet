// @ts-nocheck
import assert from 'node:assert/strict';
import { readFile } from 'node:fs/promises';
import test from 'node:test';
import ts from 'typescript';
import { createLiveUpdates } from '#lib/live-updates.js';

// Keep plain node --test compatible with Node22 versions without native TS
// stripping. Transpile the authored API modules in memory with the project's
// existing compiler; no generated source or test dependency is added.
async function moduleURL(alias, replacements = {}) {
  const source = await readFile(new URL(import.meta.resolve(alias)), 'utf8');
  let output = ts.transpileModule(source, { compilerOptions: { target: ts.ScriptTarget.ES2022, module: ts.ModuleKind.ES2022 } }).outputText;
  for (const [from, to] of Object.entries(replacements)) {
    assert.ok(output.includes(`'${from}'`), `Missing compiled test import ${from}`);
    output = output.replace(`'${from}'`, JSON.stringify(to));
  }
  return `data:text/javascript;base64,${Buffer.from(output).toString('base64')}`;
}
const clientURL = await moduleURL('#lib/api/client.ts');
const client = await import(clientURL);
const api = await import(await moduleURL('#lib/api/rootlet.ts', { '#lib/api/client.ts': clientURL }));

const deferred = () => {
  let resolve;
  const promise = new Promise(yes => { resolve = yes; });
  return { promise, resolve };
};
const json = (value, status = 200, epoch = 'epoch-A') => new Response(JSON.stringify(value), { status, headers: { 'X-Rootlet-Epoch': epoch, 'Content-Type': 'application/json' } });
const readOwner = () => createLiveUpdates({ url: api.liveEventsURL, createEventSource: null, refresh: { runtime: async () => {}, logs: async () => {}, instance: async () => {}, preparation: async () => {} } });

test('three-argument API callers keep parsed bodies and original error messages', async t => {
  const responses = [json({ saved: true }), json({ detail: 'detail wins', message: 'other' }, 409), json({ message: 'message fallback' }, 400), new Response('<html>proxy failure</html>', { status: 502 })];
  const fetch = t.mock.method(globalThis, 'fetch', async () => responses.shift());
  assert.deepEqual(await client.apiRequest('/fixture', undefined, 'fallback'), { saved: true });
  await assert.rejects(client.apiRequest('/fixture', undefined, 'fallback'), { message: 'detail wins' });
  await assert.rejects(client.apiRequest('/fixture', undefined, 'fallback'), { message: 'message fallback' });
  await assert.rejects(client.apiRequest('/fixture', undefined, 'fallback'), { message: 'fallback (502)' });
  assert.equal(fetch.mock.calls.length, 4);
  assert.ok(fetch.mock.calls.every(call => call.arguments[1] === undefined));
});

test('a new epoch on an error response rejects before parsing and cancels obsolete body', async t => {
  const owner = readOwner();
  owner.captureRead().metadataObserver(json({}, 200, 'epoch-A'));
  const scope = owner.captureRead();
  let parsed = 0, cancelled = 0;
  const response = new Response(new ReadableStream({ cancel() { cancelled++; } }), { status: 503, headers: { 'X-Rootlet-Epoch': 'epoch-B' } });
  t.mock.method(response, 'json', async () => { parsed++; return { detail: 'must not be consumed' }; });
  t.mock.method(globalThis, 'fetch', async () => response);
  await assert.rejects(client.apiRequest('/fixture', undefined, 'fallback', { metadataObserver: scope.metadataObserver }), error => client.isObsoleteReadError(error));
  assert.equal(parsed, 0);
  assert.equal(cancelled, 1);
  assert.equal(owner.serverEpoch, 'epoch-B');
  assert.equal(scope.isCurrent(), false);
  owner.dispose();
});

test('accepted response metadata does not replace normal HTTP failure handling', async t => {
  const owner = readOwner();
  owner.captureRead().metadataObserver(json({}, 200, 'epoch-A'));
  const scope = owner.captureRead();
  t.mock.method(globalThis, 'fetch', async () => json({ detail: 'service unavailable' }, 503));
  await assert.rejects(client.apiRequest('/fixture', undefined, 'fallback', { metadataObserver: scope.metadataObserver }), { message: 'service unavailable' });
  assert.equal(owner.serverEpoch, 'epoch-A');
  assert.equal(scope.isCurrent(), true);
  owner.dispose();
});

test('missing or invalid successful epoch metadata rejects before JSON application while headerless errors retain status', async t => {
  const owner = readOwner();
  owner.captureRead().metadataObserver(json({}, 200, 'epoch-A'));
  for (const epoch of [null, '', '\u0000', 'x'.repeat(129)]) {
    const response = json({ mustNotApply: true });
    let parsed = 0;
    t.mock.method(response.headers, 'get', () => epoch);
    t.mock.method(response, 'json', async () => { parsed++; return {}; });
    t.mock.method(globalThis, 'fetch', async () => response);
    await assert.rejects(client.apiRequest('/fixture', undefined, 'fallback', { metadataObserver: owner.captureRead().metadataObserver }), { message: 'Live response is missing a valid server epoch.' });
    assert.equal(parsed, 0);
  }
  t.mock.method(globalThis, 'fetch', async () => new Response(JSON.stringify({ detail: 'headerless unavailable' }), { status: 503 }));
  await assert.rejects(client.apiRequest('/fixture', undefined, 'fallback', { metadataObserver: owner.captureRead().metadataObserver }), { message: 'headerless unavailable' });
  owner.dispose();
});

test('live API wrappers forward request-local metadata/signal and snapshot uses explicit mode', async t => {
  const observed = [];
  const controller = new AbortController();
  const options = { signal: controller.signal, metadataObserver: response => { observed.push(response.headers.get('X-Rootlet-Epoch')); return true; } };
  const fetch = t.mock.method(globalThis, 'fetch', async path => json(String(path).startsWith('/api/v1/instance?')
    ? { readiness: [{ id: 'configuration', action: 'bootstrap' }] }
    : { lines: [], cursor: 0, reset: true, hasMore: false }));
  assert.equal((await api.getInstance(true, options)).readiness[0].action, 'initialize');
  await api.getRuntime(options);
  await api.getPreparation(options);
  await api.getServerLogs(321, options);
  await api.getServerLogSnapshot(options);
  assert.deepEqual(fetch.mock.calls.map(call => call.arguments[0]), ['/api/v1/instance?inspectManifest=true', '/api/v1/instance/runtime', '/api/v1/instance/preparation', '/api/v1/instance/logs?after=321', '/api/v1/instance/logs?snapshot=true']);
  assert.ok(fetch.mock.calls.every(call => call.arguments[1].signal === controller.signal));
  assert.deepEqual(observed, ['epoch-A', 'epoch-A', 'epoch-A', 'epoch-A', 'epoch-A']);
  assert.equal(api.liveEventsURL, '/api/v1/events');
});

test('late JSON decoding still requires and honors the consumer currentness check', async t => {
  const owner = readOwner();
  owner.captureRead().metadataObserver(json({}, 200, 'epoch-A'));
  const scope = owner.captureRead();
  const body = deferred();
  const response = json({});
  t.mock.method(response, 'json', () => body.promise);
  t.mock.method(globalThis, 'fetch', async () => response);
  let applied = false;
  const pending = client.apiRequest('/fixture', undefined, 'fallback', { metadataObserver: scope.metadataObserver }).then(() => { if (scope.isCurrent()) applied = true; });
  await Promise.resolve(); await Promise.resolve();
  owner.captureRead().metadataObserver(json({}, 200, 'epoch-B'));
  body.resolve({ obsolete: true });
  await pending;
  assert.equal(applied, false);
  owner.dispose();
});

test('writes neither observe live epochs nor inherit cancellation or retries', async t => {
  const owner = readOwner();
  owner.captureRead().metadataObserver(json({}, 200, 'epoch-A'));
  const result = deferred();
  const fetch = t.mock.method(globalThis, 'fetch', () => result.promise);
  const pending = api.runServerAction('start');
  owner.setVisible(false); owner.dispose();
  result.resolve(json({ message: 'confirmed' }, 200, 'epoch-B'));
  assert.deepEqual(await pending, { message: 'confirmed' });
  assert.equal(fetch.mock.calls.length, 1);
  assert.equal(fetch.mock.calls[0].arguments[1].method, 'POST');
  assert.equal(fetch.mock.calls[0].arguments[1].signal, undefined);
  assert.equal(owner.serverEpoch, 'epoch-A');
});

test('failed command and save wrappers issue exactly one mutation each', async t => {
  const fetch = t.mock.method(globalThis, 'fetch', async () => json({ detail: 'fixture write failure' }, 500, 'epoch-B'));
  await assert.rejects(api.sendServerCommand('list'), { message: 'fixture write failure' });
  await assert.rejects(api.saveRootletSettings({ revision: 'a'.repeat(64), java: { managedDirectory: 'java' } }), { message: 'fixture write failure' });
  await assert.rejects(api.saveInstanceConfiguration({}), { message: 'fixture write failure' });
  assert.deepEqual(fetch.mock.calls.map(call => call.arguments[1].method), ['POST', 'PUT', 'PUT']);
  assert.ok(fetch.mock.calls.every(call => call.arguments[1].signal === undefined));
});

test('configuration writes retain response provenance without changing live epochs or adding cancellation', async t => {
  const owner = readOwner();
  owner.captureRead().metadataObserver(json({}, 200, 'epoch-B'));
  const fetch = t.mock.method(globalThis, 'fetch', async () => json({ configuration: {}, readiness: [] }, 200, 'epoch-A'));
  const ordinary = await api.saveInstanceConfiguration({});
  const created = await api.bootstrapInstance({ source: 'guided', draft: {} });
  const draft = await api.saveInstanceDraft('a'.repeat(64), {});
  assert.deepEqual([ordinary.writeSourceEpoch, created.writeSourceEpoch, draft.writeSourceEpoch], ['epoch-A', 'epoch-A', 'epoch-A']);
  assert.equal(owner.serverEpoch, 'epoch-B');
  assert.equal(fetch.mock.calls.length, 3);
  assert.ok(fetch.mock.calls.every(call => call.arguments[1].signal === undefined));
  owner.dispose();
});
