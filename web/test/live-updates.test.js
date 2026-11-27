// @ts-nocheck
import assert from 'node:assert/strict';
import test from 'node:test';
import { createLiveUpdates } from '#lib/live-updates.js';

const all = ['runtime', 'logs', 'instance', 'preparation'];
const deferred = () => {
  let resolve, reject;
  const promise = new Promise((yes, no) => { resolve = yes; reject = no; });
  return { promise, resolve, reject };
};

class FakeClock {
  now = 0;
  next = 0;
  timers = new Map();
  setTimeout = (callback, delay) => { const id = ++this.next; this.timers.set(id, { at: this.now + delay, callback }); return id; };
  clearTimeout = id => { this.timers.delete(id); };
  advance(ms) {
    const end = this.now + ms;
    let steps = 0;
    while (true) {
      const next = [...this.timers].filter(([, timer]) => timer.at <= end).sort((a, b) => a[1].at - b[1].at || a[0] - b[0])[0];
      if (!next) break;
      assert.ok(++steps < 10000, 'Timer dispatch entered an unbounded loop.');
      this.now = next[1].at;
      this.timers.delete(next[0]);
      next[1].callback();
    }
    this.now = end;
  }
}

class FakeSource {
  listeners = new Map();
  history = new Map();
  closed = false;
  addEventListener(kind, callback) {
    if (!this.listeners.has(kind)) this.listeners.set(kind, new Set());
    this.listeners.get(kind).add(callback);
    if (!this.history.has(kind)) this.history.set(kind, []);
    this.history.get(kind).push(callback);
  }
  removeEventListener(kind, callback) { this.listeners.get(kind)?.delete(callback); }
  close() { this.closed = true; }
  emit(kind, value) { for (const callback of this.listeners.get(kind) || []) callback({ data: typeof value === 'string' ? value : JSON.stringify(value) }); }
  late(kind, value) { for (const callback of this.history.get(kind) || []) callback({ data: JSON.stringify(value) }); }
}

function fixture(overrides = {}) {
  const clock = new FakeClock();
  const sources = [], calls = [], applied = [], epochs = [], statuses = [], errors = [];
  const active = { runtime: 0, logs: 0, instance: 0, preparation: 0 }, maximum = { ...active };
  const refresh = Object.fromEntries(all.map(domain => [domain, async scope => {
    calls.push({ domain, scope, at: clock.now });
    maximum[domain] = Math.max(maximum[domain], ++active[domain]);
    try {
      await overrides.read?.(domain, scope);
      if (scope.isCurrent()) applied.push(domain);
    } finally { active[domain]--; }
  }]));
  const createEventSource = overrides.noSource ? null : url => {
    assert.equal(url, '/api/v1/events');
    if (overrides.factory) return overrides.factory();
    const source = new FakeSource();
    sources.push(source);
    return source;
  };
  const live = createLiveUpdates({
    url: '/api/v1/events', refresh, clock, createEventSource,
    onEpochChange: (before, after) => epochs.push([before, after]),
    onStatus: status => statuses.push(status),
    onReadError: (domain, error) => errors.push({ domain, error }),
    isObsoleteError: error => error?.obsolete === true,
    visible: overrides.visible
  });
  const flush = async () => { for (let i = 0; i < 12; i++) { clock.advance(0); await Promise.resolve(); } };
  const tick = async ms => { clock.advance(ms); await flush(); };
  const ready = async (epoch = 'epoch-A') => { sources.at(-1).emit('resync', { serverEpoch: epoch, domains: all }); await flush(); };
  return { live, clock, sources, calls, applied, epochs, statuses, errors, active, maximum, flush, tick, ready, count: domain => calls.filter(call => call.domain === domain).length };
}

const metadata = (epoch, status = 200) => new Response(null, { status, headers: { 'X-Rootlet-Epoch': epoch } });

test('resync is the handshake; heartbeats keep the source alive without GETs', async () => {
  const f = fixture();
  f.live.start(); f.live.start();
  assert.equal(f.sources.length, 1);
  f.sources[0].emit('open');
  await f.flush();
  assert.equal(f.calls.length, 0);
  await f.ready();
  assert.equal(f.live.status, 'live');
  assert.deepEqual(f.epochs, [[null, 'epoch-A']]);
  assert.deepEqual(f.calls.map(call => call.domain), all);
  for (let i = 0; i < 5; i++) {
    await f.tick(14000);
    f.sources[0].emit('heartbeat', { serverEpoch: 'epoch-A' });
  }
  await f.flush();
  assert.equal(f.calls.length, all.length);
  assert.equal(f.sources.length, 1);
  f.live.dispose();
});

test('domains run independently and repeated invalidations survive in-flight reads', async () => {
  const blocked = deferred();
  let hold = true;
  const f = fixture({ read: domain => domain === 'instance' && hold ? blocked.promise : undefined });
  f.live.start(); await f.ready();
  assert.deepEqual(f.applied, ['runtime', 'logs', 'preparation']);
  for (let i = 0; i < 5; i++) f.sources[0].emit('invalidated', { serverEpoch: 'epoch-A', domains: all });
  await f.flush();
  assert.equal(f.count('instance'), 1);
  assert.equal(f.count('runtime'), 2);
  assert.equal(f.count('logs'), 2);
  hold = false; blocked.resolve(); await f.flush();
  assert.equal(f.count('instance'), 2);
  assert.deepEqual(f.maximum, { runtime: 1, logs: 1, instance: 1, preparation: 1 });
  f.live.dispose();
});

test('a failed domain retries without another event and without repeating successful domains', async () => {
  let fail = true;
  const f = fixture({ read: domain => { if (domain === 'logs' && fail) { fail = false; throw new Error('fixture GET failure'); } } });
  f.live.start(); await f.ready();
  assert.equal(f.errors.length, 1);
  await f.tick(999); assert.equal(f.count('logs'), 1);
  await f.tick(1); assert.equal(f.count('logs'), 2);
  assert.equal(f.count('runtime'), 1);
  assert.equal(f.count('instance'), 1);
  f.live.dispose();
});

test('preparation invalidations only read preparation and retain queued work independently of Runtime', async () => {
  const blocked = deferred();
  let hold = false;
  const f = fixture({ read: domain => domain === 'preparation' && hold ? blocked.promise : undefined });
  f.live.start(); await f.ready();
  hold = true;
  for (let i = 0; i < 100; i++) f.sources[0].emit('invalidated', { serverEpoch: 'epoch-A', domains: ['preparation'] });
  await f.flush();
  assert.equal(f.count('preparation'), 2);
  for (const domain of ['runtime', 'instance', 'logs']) assert.equal(f.count(domain), 1);
  f.sources[0].emit('invalidated', { serverEpoch: 'epoch-A', domains: ['preparation', 'runtime'] });
  await f.flush();
  assert.equal(f.count('runtime'), 2, 'A slow progress read must not block Runtime transitions.');
  hold = false; blocked.resolve(); await f.flush();
  assert.equal(f.count('preparation'), 3);
  assert.equal(f.maximum.preparation, 1);
  f.live.dispose();
});

test('preparation retries do not refetch Runtime and old progress reads are fenced across restart', async () => {
  let fail = false;
  const f = fixture({ read: domain => { if (domain === 'preparation' && fail) { fail = false; throw new Error('progress fixture failure'); } } });
  f.live.start(); await f.ready();
  const old = f.live.captureRead();
  fail = true;
  f.sources[0].emit('invalidated', { serverEpoch: 'epoch-A', domains: ['preparation'] });
  await f.flush();
  await f.tick(1000);
  assert.equal(f.count('preparation'), 3);
  assert.equal(f.count('runtime'), 1);
  f.live.captureRead().metadataObserver(metadata('epoch-B'));
  assert.equal(old.isCurrent(), false);
  assert.equal(old.metadataObserver(metadata('epoch-A')), false);
  await f.flush();
  assert.equal(f.count('preparation'), 4, 'New epochs resnapshot independent progress too.');
  f.live.dispose();
});

test('obsolete callback results are retried without failure backoff or error UI', async () => {
  let obsolete = true;
  const f = fixture({ read: domain => { if (domain === 'instance' && obsolete) { obsolete = false; throw Object.assign(new Error('obsolete'), { obsolete: true }); } } });
  f.live.start(); await f.ready();
  assert.equal(f.count('instance'), 2);
  assert.equal(f.errors.length, 0);
  assert.equal(f.clock.now, 0);
  f.live.dispose();
});

test('native error reconnect retains one source; HTTP fallback stops after a valid resync', async () => {
  const f = fixture();
  f.live.start(); await f.ready();
  const scope = f.live.captureRead();
  f.sources[0].emit('error'); await f.flush();
  assert.equal(f.live.status, 'fallback');
  assert.equal(f.calls.length, 2 * all.length);
  for (let i = 0; i < 3; i++) f.sources[0].emit('error');
  await f.flush(); assert.equal(f.calls.length, 2 * all.length);
  await f.tick(10000); assert.equal(f.calls.length, 3 * all.length);
  await f.ready(); assert.equal(f.calls.length, 4 * all.length);
  await f.tick(10000); assert.equal(f.calls.length, 4 * all.length);
  assert.equal(f.sources.length, 1);
  assert.equal(scope.isCurrent(), true, 'Same-process reconnect must not reset valid reads/history.');
  f.live.dispose();
});

test('initial handshake timeout enters fallback without creating another EventSource', async () => {
  const f = fixture();
  f.live.start();
  await f.tick(4999); assert.equal(f.calls.length, 0);
  await f.tick(1); assert.equal(f.calls.length, all.length);
  assert.equal(f.sources.length, 1);
  await f.ready(); assert.equal(f.live.status, 'live');
  f.live.dispose();
});

test('stale streams are closed and recreated with bounded delay; retired callbacks do nothing', async () => {
  const f = fixture();
  f.live.start(); await f.ready();
  const old = f.sources[0];
  await f.tick(45000);
  assert.equal(old.closed, true);
  assert.equal(f.sources.length, 1);
  await f.tick(1000); assert.equal(f.sources.length, 2);
  await f.ready();
  const before = f.calls.length;
  old.late('resync', { serverEpoch: 'retired', domains: all });
  old.late('invalidated', { serverEpoch: 'retired', domains: all });
  old.late('error', {});
  await f.flush();
  assert.equal(f.live.serverEpoch, 'epoch-A');
  assert.equal(f.calls.length, before);
  f.live.dispose();
});

test('HTTP restart discovery invalidates old reads and replaces the possibly old stream', async () => {
  const f = fixture();
  f.live.start(); await f.ready();
  const old = f.live.captureRead(), observing = f.live.captureRead();
  assert.equal(observing.metadataObserver(metadata('epoch-B', 503)), false);
  assert.equal(old.isCurrent(), false);
  assert.equal(old.signal.aborted, true);
  assert.equal(f.sources[0].closed, true);
  assert.equal(f.live.serverEpoch, 'epoch-B');
  assert.equal(old.metadataObserver({ get headers() { throw new Error('Stale response metadata was accessed.'); } }), false);
  f.sources[0].late('resync', { serverEpoch: 'epoch-A', domains: all });
  await f.flush();
  assert.equal(f.live.serverEpoch, 'epoch-B');
  await f.tick(1000); await f.ready('epoch-B');
  assert.deepEqual(f.epochs, [[null, 'epoch-A'], ['epoch-A', 'epoch-B']]);
  f.live.dispose();
});

test('initial fallback HTTP establishes epoch but retries all pre-epoch reads', async () => {
  const f = fixture();
  f.live.start(); await f.tick(5000);
  const scope = f.live.captureRead();
  assert.equal(scope.metadataObserver(metadata('epoch-B')), false);
  assert.equal(scope.isCurrent(), false);
  assert.equal(f.live.captureRead().metadataObserver(metadata('epoch-B')), true);
  assert.equal(f.sources[0].closed, true, 'A pre-handshake source might still belong to an old server.');
  f.sources[0].late('resync', { serverEpoch: 'old-process', domains: all });
  assert.equal(f.live.serverEpoch, 'epoch-B');
  f.live.dispose();
});

test('HTTP-only fallback detects restart even when log cursors would coincide', async () => {
  const f = fixture({ noSource: true });
  f.live.start(); await f.flush();
  assert.equal(f.live.status, 'fallback');
  assert.equal(f.calls.length, all.length);
  const first = f.live.captureRead();
  assert.equal(first.metadataObserver(metadata('epoch-A')), false);
  const old = f.live.captureRead();
  const next = f.live.captureRead();
  assert.equal(next.metadataObserver(metadata('epoch-B')), false);
  assert.equal(old.metadataObserver(metadata('epoch-A')), false);
  await f.flush();
  assert.equal(f.live.serverEpoch, 'epoch-B');
  assert.equal(f.sources.length, 0);
  f.live.dispose();
});

test('first HTTP epoch discovery fences delayed sibling responses in HTTP-only fallback', async () => {
  const f = fixture({ noSource: true });
  f.live.start(); await f.flush();
  const oldRuntime = f.live.captureRead(), newLogs = f.live.captureRead(), oldInstance = f.live.captureRead();
  const applied = [];
  if (newLogs.metadataObserver(metadata('epoch-B'))) applied.push('discovering body');
  if (oldRuntime.metadataObserver(metadata('epoch-A'))) applied.push('old runtime');
  if (oldInstance.metadataObserver(metadata('epoch-A'))) applied.push('old instance');
  assert.deepEqual(applied, []);
  assert.equal(f.live.serverEpoch, 'epoch-B');
  assert.deepEqual(f.epochs, [[null, 'epoch-B']]);
  assert.equal(f.live.captureRead().metadataObserver(metadata('epoch-B')), true);
  f.live.dispose();
});

test('first stream resync fences fallback reads from before initial epoch discovery', async () => {
  const f = fixture();
  f.live.start(); await f.tick(5000);
  const old = f.live.captureRead();
  await f.ready('epoch-B');
  assert.equal(old.metadataObserver(metadata('epoch-A')), false);
  assert.equal(old.signal.aborted, true);
  assert.equal(f.live.serverEpoch, 'epoch-B');
  f.live.dispose();
});

test('hide pauses automatic work and fences completions; new hidden manual scopes remain valid', async () => {
  const blocked = deferred();
  let hold = true;
  const f = fixture({ read: () => hold ? blocked.promise : undefined });
  f.live.start(); await f.ready();
  f.live.setVisible(false);
  assert.equal(f.live.status, 'paused');
  assert.equal(f.sources[0].closed, true);
  assert.ok(f.calls.every(call => call.scope.signal.aborted));
  hold = false; blocked.resolve(); await f.flush();
  assert.equal(f.applied.length, 0);
  assert.equal(f.errors.length, 0);
  const hidden = f.live.captureRead();
  assert.equal(hidden.isCurrent(), true);
  assert.equal(hidden.metadataObserver(metadata('epoch-A')), true);
  await f.tick(100000); assert.equal(f.sources.length, 1); assert.equal(f.calls.length, all.length);
  f.live.setVisible(true); f.live.setVisible(true); await f.ready();
  assert.equal(f.sources.length, 2);
  assert.equal(f.applied.length, all.length);
  f.live.dispose();
});

test('dispose is idempotent and leaves no timer or late callback/UI side effect', async () => {
  const blocked = deferred();
  const f = fixture({ read: () => blocked.promise });
  f.live.start(); await f.ready();
  const statuses = [...f.statuses], epochs = [...f.epochs];
  f.live.dispose(); f.live.dispose();
  blocked.reject(new Error('late disposed read'));
  f.sources[0].late('resync', { serverEpoch: 'late', domains: all });
  f.live.start(); f.live.setVisible(true); f.live.requestSync();
  await f.flush(); await f.tick(100000);
  assert.equal(f.live.status, 'closed');
  assert.equal(f.clock.timers.size, 0);
  assert.equal(f.calls.length, all.length);
  assert.equal(f.applied.length, 0);
  assert.equal(f.errors.length, 0);
  assert.deepEqual(f.statuses, statuses);
  assert.deepEqual(f.epochs, epochs);
  assert.equal(f.live.captureRead().isCurrent(), false);
});

test('focus/pageshow-style requests merge into one read per domain', async () => {
  const f = fixture();
  f.live.start(); await f.ready();
  f.live.requestSync(); f.live.requestSync(); f.live.requestSync(['instance']);
  await f.flush();
  assert.equal(f.calls.length, 2 * all.length);
  f.live.dispose();
});

test('malformed, oversized and unknown-domain data recover without changing epoch or fetching arbitrary resources', async () => {
  for (const value of ['not JSON', 'x'.repeat(4097), { serverEpoch: 'epoch-A', domains: ['__proto__'] }, { serverEpoch: 'epoch-A', domains: ['remote-url'] }, { serverEpoch: '', domains: all }, []]) {
    const f = fixture();
    f.live.start(); await f.ready();
    f.sources[0].emit('invalidated', value);
    await f.flush();
    assert.equal(f.live.status, 'fallback');
    assert.equal(f.live.serverEpoch, 'epoch-A');
    assert.equal(f.sources[0].closed, true);
    assert.deepEqual(f.calls.slice(all.length).map(call => call.domain), all);
    f.live.dispose();
  }
});

test('pre-handshake messages and contradictory in-stream epochs require a new resync', async () => {
  const f = fixture();
  f.live.start();
  f.sources[0].emit('heartbeat', { serverEpoch: 'not-handshaken' }); await f.flush();
  assert.equal(f.live.serverEpoch, null);
  await f.tick(1000); await f.ready();
  f.sources[1].emit('resync', { serverEpoch: 'contradictory', domains: all }); await f.flush();
  assert.equal(f.live.serverEpoch, 'epoch-A');
  assert.equal(f.sources[1].closed, true);
  f.live.dispose();
});

test('source construction failures back off to30s instead of spinning', async () => {
  let attempts = 0;
  const f = fixture({ factory: () => { attempts++; throw new Error('fixture constructor failure'); } });
  f.live.start(); await f.flush();
  assert.equal(attempts, 1);
  for (const delay of [1000, 2000, 4000, 8000, 16000, 30000, 30000]) {
    const before = attempts;
    await f.tick(delay - 1); assert.equal(attempts, before);
    await f.tick(1); assert.equal(attempts, before + 1);
  }
  f.live.dispose(); assert.equal(f.clock.timers.size, 0);
});

test('cleared retry tasks cannot bypass a replacement backoff', async () => {
  let attempts = 0;
  const f = fixture({ read: domain => { if (domain === 'logs' && ++attempts <= 2) throw new Error('fixture failed read'); } });
  f.live.start(); await f.ready();
  const retired = [...f.clock.timers.values()].find(timer => timer.at === 1000).callback;
  f.live.requestSync(['logs'], true); await f.flush();
  assert.equal(f.count('logs'), 2);
  retired(); await f.flush();
  assert.equal(f.count('logs'), 2, 'An already queued old timer must not clear/release the replacement timer.');
  await f.tick(999); assert.equal(f.count('logs'), 2);
  await f.tick(1); assert.equal(f.count('logs'), 3);
  f.live.dispose();
});

test('retired stale-source and fallback timers cannot act on replacement ownership', async () => {
  const f = fixture();
  f.live.start(); await f.ready();
  const retiredStale = [...f.clock.timers.values()].find(timer => timer.at === 45000).callback;
  f.sources[0].emit('error'); await f.flush();
  const retiredFallback = [...f.clock.timers.values()].find(timer => timer.at === 10000).callback;
  await f.ready();
  f.sources[0].emit('error'); await f.flush();
  const before = f.calls.length;
  retiredFallback(); await f.flush();
  assert.equal(f.calls.length, before, 'Old fallback task must not create a duplicate cadence.');
  f.sources[0].emit('invalidated', 'bad JSON'); await f.flush();
  await f.tick(1000); await f.ready();
  const current = f.sources.at(-1);
  retiredStale(); await f.flush();
  assert.equal(current.closed, false);
  assert.equal(f.live.status, 'live');
  f.live.dispose();
});

test('successful reads require valid epoch metadata and retry normally rather than apply unowned bodies', async () => {
  for (const epoch of [null, '', '\u0000', 'x'.repeat(129)]) {
    let attempts = 0;
    const f = fixture({ noSource: true, read: (domain, scope) => {
      if (domain === 'runtime' && ++attempts === 1) scope.metadataObserver({ ok: true, headers: { get: () => epoch } });
    } });
    f.live.start(); await f.flush();
    assert.equal(f.applied.includes('runtime'), false);
    assert.equal(f.errors.length, 1);
    await f.tick(1000);
    assert.equal(f.count('runtime'), 2);
    f.live.dispose();
  }
});
