// @ts-nocheck
// Owned throwaway roots and browser sessions only. No Java or Minecraft needed.
import assert from 'node:assert/strict';
import { execFileSync, spawn } from 'node:child_process';
import { once } from 'node:events';
import { mkdtemp, writeFile } from 'node:fs/promises';
import test from 'node:test';

const binary = process.env.ROOTLET_LIVE_BINARY || process.env.ROOTLET_LIVE_BASELINE_BINARY;

test('owned live update idle and latency measurement', { skip: !binary, timeout: 120_000 }, async () => {
  assert.ok(binary.startsWith('/tmp/opencode/'), 'Use an isolated test binary.');
  const root = await mkdtemp('/tmp/opencode/rootlet-live-');
  const child = spawn(binary, ['--root', root, '--listen', '127.0.0.1:0'], { stdio: ['ignore', 'pipe', 'pipe'] });
  const session = `rootlet-live-measure-${process.pid}`;
  let base;
  let opened = false;
  const browser = (...args) => {
    const result = JSON.parse(execFileSync('agent-browser', ['--session', session, '--json', ...args], { encoding: 'utf8', timeout: 35_000 }));
    assert.equal(result.success, true, result.error);
    return result.data;
  };
  const evaluate = code => browser('eval', '-b', Buffer.from(code).toString('base64')).result;
  try {
    base = await new Promise((resolve, reject) => {
      let output = '';
      const timer = setTimeout(() => reject(new Error(output)), 15_000);
      child.once('error', error => { clearTimeout(timer); reject(error); });
      child.once('exit', code => { clearTimeout(timer); reject(new Error(`Exit ${code}: ${output}`)); });
      child.stdout.on('data', chunk => {
        output += chunk;
        const match = output.match(/Open (http:\/\/127\.0\.0\.1:\d+)/);
        if (match) { clearTimeout(timer); resolve(match[1]); }
      });
      child.stderr.on('data', chunk => { output += chunk; });
    });
    const seeded = await fetch(`${base}/api/v1/instance/bootstrap`, { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ source: 'upload', content: 'schema_version=1\nkind="generic-server"\n[setup]\nmode="external"\n[process.exec]\ncommand="cat"\nargs=[]\n[process.stop]\nmethod="kill"\n' }) });
    assert.equal(seeded.status, 200, await seeded.text());
    browser(...(process.env.ROOTLET_BROWSER_ARGS ? ['--args', process.env.ROOTLET_BROWSER_ARGS] : []), 'open', `${base}/console`);
    opened = true;
    browser('wait', '--text', 'OFFLINE');
    if (process.env.ROOTLET_LIVE_BINARY) browser('wait', '--fn', `document.querySelector('[data-live-status]')?.dataset.liveStatus === 'live'`);
    evaluate(`window.__liveMeasure={counts:{},start:Date.now()};const original=window.fetch;window.fetch=(url,init)=>{const path=new URL(String(url),location.href).pathname;window.__liveMeasure.counts[path]=(window.__liveMeasure.counts[path]||0)+1;return original(url,init)};true`);
    // This is an intentional fixed observation window, not a synchronization sleep.
    await new Promise(resolve => setTimeout(resolve, 20_000));
    const idle = evaluate('({elapsedMs:Date.now()-window.__liveMeasure.start,visibility:document.visibilityState,counts:window.__liveMeasure.counts})');
    assert.equal(idle.visibility, 'visible');
    evaluate(`window.__liveMeasure.startedAt=Date.now();new MutationObserver(()=>{if(!window.__liveMeasure.onlineMs && document.querySelector('.status-pill')?.textContent.trim()==='ONLINE')window.__liveMeasure.onlineMs=Date.now()-window.__liveMeasure.startedAt;if(!window.__liveMeasure.logMs && document.body.textContent.includes('live-update-marker'))window.__liveMeasure.logMs=Date.now()-window.__liveMeasure.commandAt;}).observe(document.body,{childList:true,subtree:true,characterData:true});true`);
    assert.equal((await fetch(`${base}/api/v1/instance/start`, { method: 'POST' })).status, 200);
    browser('wait', '--fn', 'Boolean(window.__liveMeasure.onlineMs)');
    evaluate('window.__liveMeasure.commandAt=Date.now();true');
    assert.equal((await fetch(`${base}/api/v1/instance/command`, { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ command: 'live-update-marker' }) })).status, 200);
    browser('wait', '--fn', 'Boolean(window.__liveMeasure.logMs)');
    const latency = evaluate('({startMs:window.__liveMeasure.onlineMs,logMs:window.__liveMeasure.logMs})');
    console.log(JSON.stringify({ binary, root, base, idle, latency }));
    if (process.env.ROOTLET_LIVE_BINARY) {
      assert.equal(idle.counts['/api/v1/instance/runtime'] || 0, 0, 'Healthy live updates must not poll runtime while idle.');
      assert.equal(idle.counts['/api/v1/instance/logs'] || 0, 0, 'Healthy live updates must not poll logs while idle.');
      assert.equal(idle.counts['/api/v1/instance/preparation'] || 0, 0, 'Healthy live updates must not poll preparation while idle.');
      assert.ok(latency.startMs < 1000, `Start update took ${latency.startMs}ms.`);
      assert.ok(latency.logMs < 1000, `Log update took ${latency.logMs}ms.`);
    }
  } finally {
    try {
      if (opened) browser('close');
      if (base && child.exitCode === null) {
        let runtime = await fetch(`${base}/api/v1/instance/runtime`).then(response => response.json());
        if (runtime.pid) {
          assert.equal((await fetch(`${base}/api/v1/instance/stop`, { method: 'POST' })).status, 200);
          for (let attempt = 0; attempt < 50 && runtime.pid; attempt++) {
            await new Promise(resolve => setTimeout(resolve, 50));
            runtime = await fetch(`${base}/api/v1/instance/runtime`).then(response => response.json());
          }
        }
        assert.equal(runtime.status, 'offline');
        assert.ok(!runtime.pid);
      }
    } finally {
      if (child.pid && child.exitCode === null && child.signalCode === null) {
        const exited = once(child, 'exit');
        child.kill('SIGINT');
        await exited;
      }
    }
  }
});

async function liveScenario(name, run) {
  assert.ok(binary.startsWith('/tmp/opencode/'));
  const root = await mkdtemp('/tmp/opencode/rootlet-live-scenario-');
  let child, base;
  const clients = [];
  const launch = async listen => {
    child = spawn(binary, ['--root', root, '--listen', listen], { stdio: ['ignore', 'pipe', 'pipe'] });
    base = await new Promise((resolve, reject) => {
      let output = '';
      const timer = setTimeout(() => reject(new Error(output)), 15000);
      child.once('error', error => { clearTimeout(timer); reject(error); });
      child.once('exit', code => { clearTimeout(timer); reject(new Error(`Exit ${code}: ${output}`)); });
      child.stdout.on('data', chunk => { output += chunk; const match = output.match(/Open (http:\/\/127\.0\.0\.1:\d+)/); if (match) { clearTimeout(timer); resolve(match[1]); } });
      child.stderr.on('data', chunk => { output += chunk; });
    });
  };
  const request = async (path, method = 'GET', body) => {
    const response = await fetch(base + path, { method, ...(body === undefined ? {} : { headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) }) });
    assert.equal(response.status, 200, await response.clone().text());
    return response;
  };
  const configuration = async () => (await request('/api/v1/instance/configuration')).json();
  const stopGame = async () => {
    let runtime = await (await request('/api/v1/instance/runtime')).json();
    if (runtime.pid) await request('/api/v1/instance/stop', 'POST');
    for (let i = 0; i < 100 && runtime.pid; i++) { await new Promise(resolve => setTimeout(resolve, 30)); runtime = await (await request('/api/v1/instance/runtime')).json(); }
    assert.equal(runtime.status, 'offline'); assert.ok(!runtime.pid);
  };
  const stopServer = async () => {
    await stopGame();
    const exit = once(child, 'exit'); child.kill('SIGINT'); await exit;
  };
  const open = suffix => {
    const session = `rootlet-live-${name}-${suffix}-${process.pid}`;
    const browser = (...args) => {
      const result = JSON.parse(execFileSync('agent-browser', ['--session', session, '--json', ...args], { encoding: 'utf8', timeout: 35000 }));
      assert.equal(result.success, true, result.error); return result.data;
    };
    const evaluate = code => browser('eval', '-b', Buffer.from(code).toString('base64')).result;
    const wait = code => browser('wait', '--fn', code);
    browser(...(process.env.ROOTLET_BROWSER_ARGS ? ['--args', process.env.ROOTLET_BROWSER_ARGS] : []), 'open', base + '/console');
    clients.push(browser);
    wait(`document.querySelector('[data-live-status]')?.dataset.liveStatus === 'live'`);
     evaluate(`(()=>{window.__nativeLive={sources:[],requests:[],visible:true,fail:false};const Native=window.EventSource;window.EventSource=function(url,options){const state=window.__nativeLive,source=new Native(state.fail?'/api/v1/missing-events':url,options),entry={source,closed:false,resyncs:0,epoch:null};const close=source.close.bind(source);source.close=()=>{entry.closed=true;close()};source.addEventListener('resync',event=>{entry.resyncs++;entry.epoch=JSON.parse(event.data).serverEpoch});state.sources.push(entry);return source};window.EventSource.prototype=Native.prototype;const original=window.fetch;window.fetch=(url,init)=>{window.__nativeLive.requests.push({url:String(url),method:init?.method||'GET'});return original(url,init)};Object.defineProperty(document,'visibilityState',{configurable:true,get:()=>window.__nativeLive.visible?'visible':'hidden'});return true})()`);
    const visibility = value => evaluate(`window.__nativeLive.visible=${value};document.dispatchEvent(new Event('visibilitychange'));true`);
    // Explicit visibility-event fixture, using actual native sources/close and
    // HTTP; this is not a claim about OS window-manager visibility delivery.
    visibility(false); wait(`document.querySelector('[data-live-status]').dataset.liveStatus === 'paused'`);
    visibility(true); wait(`document.querySelector('[data-live-status]').dataset.liveStatus === 'live' && window.__nativeLive.sources.length===1`);
    evaluate('new Promise(resolve=>requestAnimationFrame(()=>requestAnimationFrame(resolve))).then(()=>true)');
    return { browser, evaluate, wait, visibility };
  };
  try {
    await launch('127.0.0.1:0');
    await writeFile(root + '/fixture.sh', '#!/bin/sh\nwhile IFS= read -r line; do\n case "$line" in\n burst) i=0; while [ "$i" -lt 11000 ]; do echo "burst-$i"; i=$((i+1)); done; echo burst-end ;;\n *) echo "$line" ;;\n esac\ndone\n', { mode: 0o700 });
    await request('/api/v1/instance/bootstrap', 'POST', { source: 'upload', content: 'schema_version=1\nname="Live fixture"\nkind="generic-server"\n[setup]\nmode="external"\n[process.exec]\ncommand="sh"\nargs=["fixture.sh"]\n[process.stop]\nmethod="kill"\n' });
    await run({ root, get base() { return base; }, request, configuration, stopGame, open,
      restart: async () => { const listen = new URL(base).host; await stopServer(); await launch(listen); },
      cycle: async marker => {
        await request('/api/v1/instance/start', 'POST');
        await request('/api/v1/instance/command', 'POST', { command: marker });
        let echoed = false;
        for (let i = 0; i < 100; i++) {
          if ((await (await request('/api/v1/instance/logs?snapshot=true')).json()).lines.includes(marker)) { echoed = true; break; }
          await new Promise(resolve => setTimeout(resolve, 20));
        }
        assert.ok(echoed, 'Owned process did not echo the command before Stop.');
        await stopGame();
        for (let i = 0; i < 100; i++) {
          const snapshot = await (await request('/api/v1/instance/logs?snapshot=true')).json();
          if (/^\[Rootlet\] Server (stopped|exited:)/.test(snapshot.lines.at(-1))) return snapshot;
          await new Promise(resolve => setTimeout(resolve, 20));
        }
        throw new Error('Owned fixture did not publish its final stopped line.');
      }
    });
  } finally {
    for (const browser of clients) browser('close');
    if (child?.exitCode === null && child?.signalCode === null) await stopServer();
  }
}

test('real bulk logs switch to one retained snapshot, preserve old display on failure, and retry without another event', { skip: !process.env.ROOTLET_LIVE_BINARY, timeout: 120000 }, async () => {
  await liveScenario('bulk', async ({ request, open }) => {
    const c = open('reader');
    await request('/api/v1/instance/start', 'POST');
    await request('/api/v1/instance/command', 'POST', { command: 'preserve-before-burst' });
    c.wait(`document.body.textContent.includes('preserve-before-burst')`);
    c.evaluate(`window.__bulk={fail:true,hold:true,failed:0,held:[],reads:[]};const original=window.fetch;window.fetch=async(url,init)=>{const response=await original(url,init);if(new URL(String(url),location.href).pathname==='/api/v1/instance/logs'){const snapshot=String(url).includes('snapshot=true');window.__bulk.reads.push(snapshot?'snapshot':'incremental');if(snapshot&&window.__bulk.fail){window.__bulk.fail=false;window.__bulk.failed++;return new Response(JSON.stringify({detail:'Fixture snapshot failure'}),{status:503,headers:response.headers})}if(snapshot&&window.__bulk.hold)await new Promise(resolve=>window.__bulk.held.push(resolve));}return response};true`);
    await request('/api/v1/instance/command', 'POST', { command: 'burst' });
    c.wait('window.__bulk.failed===1');
    assert.equal(c.evaluate(`document.body.textContent.includes('preserve-before-burst')`), true);
    c.wait('window.__bulk.held.length>=1');
    assert.equal(c.evaluate(`window.__bulk.reads.filter(mode=>mode==='incremental').length`), 1);
    c.evaluate('window.__bulk.hold=false;for(const release of window.__bulk.held.splice(0))release();true');
    c.wait(`document.body.textContent.includes('burst-end') && document.body.textContent.includes('Console history resynchronized')`);
    assert.equal(c.evaluate(`document.body.textContent.includes('preserve-before-burst')`), false);
    const snapshot = await (await request('/api/v1/instance/logs?snapshot=true')).json();
    assert.equal(snapshot.lines.length, 10000);
    await request('/api/v1/instance/command', 'POST', { command: 'after-snapshot-marker' });
    c.wait(`document.body.textContent.includes('after-snapshot-marker')`);
    assert.equal(c.evaluate(`window.__bulk.reads.at(-1)`), 'incremental');
  });
});

test('manual refresh preserves queued retries, error ownership, and dirty Settings through resync', { skip: !process.env.ROOTLET_LIVE_BINARY, timeout: 120000 }, async () => {
  await liveScenario('errors', async ({ open, request, configuration }) => {
    const c = open('reader');
    c.evaluate(`window.__errors={hold:true,held:[],calls:0,fail:false,action:false};const errorFetch=window.fetch;window.fetch=async(url,init)=>{const path=new URL(String(url),location.href).pathname;if(path==='/api/v1/instance/start'&&window.__errors.action)return new Response(JSON.stringify({detail:'Action fixture failed'}),{status:503,headers:{'Content-Type':'application/json'}});const response=await errorFetch(url,init);if(path==='/api/v1/instance/runtime'){window.__errors.calls++;if(window.__errors.hold){window.__errors.hold=false;await new Promise(resolve=>window.__errors.held.push(resolve));return new Response(JSON.stringify({detail:'Runtime fixture failed'}),{status:503,headers:response.headers})}if(window.__errors.fail)return new Response(JSON.stringify({detail:'Runtime fixture failed'}),{status:503,headers:response.headers})}return response};document.querySelector('button[aria-label="Refresh"]').click();true`);
    c.wait('window.__errors.held.length===1');
    c.evaluate(`document.querySelector('button[aria-label="Refresh"]').click();window.__errors.held[0]();true`);
    c.wait('window.__errors.calls===2');
    c.evaluate(`window.__errors.fail=true;document.querySelector('button[aria-label="Refresh"]').click();true`);
    c.wait(`document.querySelector('.error-banner')?.textContent.includes('Runtime fixture failed')`);
    const current = await configuration();
    await request('/api/v1/instance/configuration', 'PUT', { expectedExists: true, revision: current.revision, definition: { ...current.definition, name: 'Unrelated successful refresh' }, local: current.local });
    c.wait(`document.title.includes('Unrelated successful refresh')`);
    assert.equal(c.evaluate(`document.querySelector('.error-banner')?.textContent.includes('Runtime fixture failed')`), true);
    c.evaluate(`window.__errors.fail=false;document.querySelector('button[aria-label="Refresh"]').click();true`);
    c.wait(`!document.querySelector('.error-banner')`);
    c.evaluate(`window.__errors.action=true;document.querySelector('.power-button').click();true`);
    c.wait(`document.querySelector('.error-banner')?.textContent.includes('Action fixture failed')`);
    c.evaluate(`document.querySelector('button[aria-label="Refresh"]').click();true`);
    assert.equal(c.evaluate(`document.querySelector('.error-banner')?.textContent.includes('Action fixture failed')`), true);
    c.browser('click', 'a[href="/settings"]');
    c.wait(`Boolean(document.querySelector('.settings-view input[placeholder=".rootlet/java"]'))`);
    c.browser('fill', '.settings-view input[placeholder=".rootlet/java"]', 'unsaved-java-directory');
    const latest = await configuration();
    await request('/api/v1/instance/configuration', 'PUT', { expectedExists: true, revision: latest.revision, definition: { ...latest.definition, name: 'Settings draft resync' }, local: latest.local });
    c.wait(`document.title.includes('Settings draft resync')`);
    c.visibility(false); c.visibility(true);
    c.wait(`document.querySelector('[data-live-status]').dataset.liveStatus==='live'`);
    assert.equal(c.evaluate(`document.querySelector('.settings-view input[placeholder=".rootlet/java"]').value`), 'unsaved-java-directory');
    assert.equal(c.evaluate(`document.querySelector('.settings-head').textContent.includes('Unsaved changes')`), true);
    assert.equal(c.evaluate(`window.__nativeLive.requests.filter(read=>read.method==='PUT'&&read.url.includes('/settings')).length`), 0);
    c.evaluate(`window.__settingsPrompts=0;window.confirm=()=>{window.__settingsPrompts++;return false};document.querySelector('a[href="/console"]').click();true`);
    c.wait('window.__settingsPrompts===1');
    assert.equal(c.evaluate('location.pathname'), '/settings');
  });
});

test('a confirmed old-process write cannot close or rebase a dirty editor after restart', { skip: !process.env.ROOTLET_LIVE_BINARY, timeout: 120000 }, async () => {
  await liveScenario('write-epoch', async ({ open, restart, request, configuration }) => {
    const c = open('writer');
    c.browser('click', 'a[href="/instance"]');
    c.wait('Boolean(document.querySelector(".execution-card button.edit"))');
    c.browser('click', '.execution-card button.edit');
    c.wait(`Boolean(document.querySelector('dialog textarea[placeholder^="nogui"]'))`);
    c.browser('fill', 'dialog textarea[placeholder^="nogui"]', 'fixture.sh --saved-before-restart');
    c.evaluate(`window.__oldWrite={held:[],puts:0};const writeFetch=window.fetch;window.fetch=async(url,init)=>{const response=await writeFetch(url,init);if(new URL(String(url),location.href).pathname==='/api/v1/instance/configuration'&&init?.method==='PUT'){window.__oldWrite.puts++;await new Promise(resolve=>window.__oldWrite.held.push(resolve))}return response};true`);
    c.browser('click', 'dialog button[type="submit"]');
    c.wait('window.__oldWrite.held.length===1');
    await restart();
    const saved = await configuration();
    await request('/api/v1/instance/configuration', 'PUT', { expectedExists: true, revision: saved.revision, definition: { ...saved.definition, name: 'New source authority', process: { ...saved.definition.process, exec: { ...saved.definition.process.exec, args: ['fixture.sh', '--new-epoch'] } } }, local: saved.local });
    c.wait(`document.title.includes('New source authority')`);
    c.evaluate('window.__oldWrite.held[0]();true');
    c.wait(`document.querySelector('dialog')?.textContent.includes('Rootlet reconnected') && !document.querySelector('dialog button[type="submit"]').textContent.includes('Saving')`);
    assert.equal(c.evaluate(`document.querySelector('dialog textarea[placeholder^="nogui"]').value`), 'fixture.sh --saved-before-restart');
    assert.equal(c.evaluate('window.__oldWrite.puts'), 1);
    assert.deepEqual((await configuration()).definition.process.exec.args, ['fixture.sh', '--new-epoch']);
    c.evaluate(`window.__prompts=0;window.confirm=()=>{window.__prompts++;return false};document.querySelector('a[href="/console"]').click();true`);
    c.wait('window.__prompts===1');
    assert.equal(c.evaluate('location.pathname'), '/instance');
  });
});

test('wizard successful acknowledgment cannot replace a newer SSE-observed configuration', { skip: !process.env.ROOTLET_LIVE_BINARY, timeout: 120000 }, async () => {
  await liveScenario('wizard-authority', async ({ open, request, configuration }) => {
    const c = open('writer');
    c.browser('click', 'a[href="/instance"]');
    c.wait(`Boolean([...document.querySelectorAll('button')].find(button=>button.textContent.trim()==='Edit Instance setup'))`);
    c.browser('find', 'role', 'button', 'click', '--name', 'Edit Instance setup');
    c.wait(`document.querySelector('dialog [data-field="name"]')?.value==='Live fixture'`);
    c.browser('fill', 'dialog [data-field="name"]', 'Attempted old draft');
    c.wait(`Boolean([...document.querySelectorAll('button')].find(button=>button.textContent.trim()==='Save Instance'&&!button.disabled))`);
    c.evaluate(`window.__wizardAck={held:[],puts:0};const wizardFetch=window.fetch;window.fetch=async(url,init)=>{const response=await wizardFetch(url,init);if(new URL(String(url),location.href).pathname==='/api/v1/instance/draft'&&init?.method==='PUT'){window.__wizardAck.puts++;await new Promise(resolve=>window.__wizardAck.held.push(resolve))}return response};true`);
    c.browser('find', 'role', 'button', 'click', '--name', 'Save Instance', '--exact');
    c.wait('window.__wizardAck.held.length===1');
    const saved = await configuration();
    await request('/api/v1/instance/configuration', 'PUT', { expectedExists: true, revision: saved.revision, definition: { ...saved.definition, name: 'Concurrent new authority' }, local: saved.local });
    c.wait(`document.title.includes('Concurrent new authority')`);
    c.evaluate('window.__wizardAck.held[0]();true');
    c.wait(`Boolean([...document.querySelectorAll('button')].find(button=>button.textContent.trim()==='Reload saved Instance'))`);
    assert.equal(c.evaluate(`document.querySelector('dialog [data-field="name"]').value`), 'Attempted old draft');
    assert.equal(c.evaluate(`document.title.includes('Concurrent new authority')`), true);
    assert.equal(c.evaluate('window.__wizardAck.puts'), 1);
    c.evaluate('document.querySelector("dialog .body").scrollTop=0;true');
    c.browser('find', 'role', 'button', 'click', '--name', 'Reload saved Instance', '--exact');
    c.wait(`document.querySelector('dialog [data-field="name"]')?.value==='Concurrent new authority'`);
  });
});

test('two native clients survive real restart and HTTP-only fallback detects equal-cursor new history', { skip: !process.env.ROOTLET_LIVE_BINARY, timeout: 180000 }, async () => {
  await liveScenario('restart', async ({ request, configuration, open, restart, cycle }) => {
    const fallback = open('fallback'), native = open('native');
    const old = await cycle('OLD-PROCESS-MARKER');
    fallback.wait(`document.body.textContent.includes('OLD-PROCESS-MARKER')`);
    native.wait(`document.body.textContent.includes('OLD-PROCESS-MARKER')`);
    const oldEpoch = fallback.evaluate('window.__nativeLive.sources.at(-1).epoch');
    fallback.evaluate('window.__nativeLive.fail=true;true');
    fallback.visibility(false); fallback.visibility(true);
    fallback.wait(`document.querySelector('[data-live-status]').dataset.liveStatus==='fallback'`);
    fallback.evaluate(`window.__retired={held:[],hold:true};const original=window.fetch;window.fetch=async(url,init)=>{const response=await original(url,init);if(new URL(String(url),location.href).pathname==='/api/v1/instance/runtime'&&window.__retired.hold)await new Promise(resolve=>window.__retired.held.push(resolve));return response};document.querySelector('button[aria-label="Refresh"]').click();true`);
    fallback.wait('window.__retired.held.length>=1');
    // Let this client learn the new process through native SSE first. The
    // other client deliberately proves the opposite, HTTP-only discovery.
    native.evaluate(`window.__restartGate={held:[],hold:true,epoch:window.__nativeLive.sources[0].epoch};const nativeFetch=window.fetch;window.fetch=async(url,init)=>{const response=await nativeFetch(url,init);if(window.__restartGate.hold&&response.headers.get('X-Rootlet-Epoch')!==window.__restartGate.epoch&&['/api/v1/instance','/api/v1/instance/runtime','/api/v1/instance/logs','/api/v1/instance/preparation'].includes(new URL(String(url),location.href).pathname))await new Promise(resolve=>window.__restartGate.held.push(resolve));return response};true`);
    await restart();
    const fresh = await cycle('NEW-PROCESS-MARKER');
    assert.equal(fresh.cursor, old.cursor, 'Fixture must collide numerically across process epochs.');
    const current = await configuration();
    await request('/api/v1/instance/configuration', 'PUT', { expectedExists: true, revision: current.revision, definition: { ...current.definition, name: 'New process authority' }, local: current.local });
    native.wait(`document.querySelector('[data-live-status]').dataset.liveStatus==='live' && window.__nativeLive.sources[0].epoch!==window.__restartGate.epoch`);
    assert.equal(native.evaluate('window.__nativeLive.sources.length'), 1, 'Native network reconnect should reuse its EventSource object.');
    assert.notEqual(native.evaluate('window.__nativeLive.sources[0].epoch'), oldEpoch);
    native.evaluate('window.__restartGate.hold=false;for(const release of window.__restartGate.held.splice(0))release();true');
    native.wait(`document.body.textContent.includes('NEW-PROCESS-MARKER')`);
    fallback.wait(`document.body.textContent.includes('NEW-PROCESS-MARKER')`);
    assert.equal(fallback.evaluate(`document.body.textContent.includes('OLD-PROCESS-MARKER')`), false);
    fallback.evaluate('window.__retired.hold=false;for(const release of window.__retired.held.splice(0))release();true');
    fallback.wait(`!document.body.textContent.includes('OLD-PROCESS-MARKER') && document.querySelector('.status-pill').textContent.trim()==='OFFLINE'`);
    fallback.evaluate('window.__nativeLive.fail=false;true');
    fallback.visibility(false); fallback.visibility(true);
    fallback.wait(`document.querySelector('[data-live-status]').dataset.liveStatus==='live'`);
    assert.equal(fallback.evaluate('window.__nativeLive.sources.filter(source=>!source.closed).length'), 1);
    assert.equal(native.evaluate(`document.body.textContent.includes('OLD-PROCESS-MARKER')`), false);
    console.log(JSON.stringify({ oldEpoch, newEpoch: native.evaluate('window.__nativeLive.sources[0].epoch'), cursorCollision: fresh.cursor }));
  });
});

test('independent preparation reads update progress without Runtime GETs and reject obsolete progress after restart', { skip: !process.env.ROOTLET_LIVE_BINARY, timeout: 120000 }, async () => {
  await liveScenario('progress', async ({ open, restart }) => {
    const c = open('reader');
    // Explicit response/event fixture: backend timer cadence is proven by Go
    // measured-state tests, not by pretending this browser downloads Minecraft.
    c.evaluate(`(()=>{
      window.__progress={active:true,holdRuntime:false,holdProgress:false,heldRuntime:[],heldProgress:[],runtimeReleased:0,body:{attempt:1,state:'running',currentStep:'download',currentAction:'Independent progress fixture',percent:10,steps:[]}};
      const original=window.fetch;
      window.fetch=async(url,init)=>{
        const response=await original(url,init), path=new URL(String(url),location.href).pathname, state=window.__progress;
        if(!state.active)return response;
        if(path==='/api/v1/instance/preparation'){
          const body=structuredClone(state.body);
          if(state.holdProgress)await new Promise(resolve=>state.heldProgress.push(resolve));
          return new Response(JSON.stringify({preparation:body}),{status:200,headers:response.headers});
        }
        if(path==='/api/v1/instance/runtime'){
          const body=await response.json();body.status='preparing';body.preparation={...state.body,percent:2,currentAction:'Obsolete embedded Runtime progress'};
          if(state.holdRuntime){await new Promise(resolve=>state.heldRuntime.push(resolve));state.runtimeReleased++}
          return new Response(JSON.stringify(body),{status:200,headers:response.headers});
        }
        return response;
      };
      document.querySelector('button[aria-label="Refresh"]').click();return true;
    })()`);
    c.wait(`document.querySelector('.power-button').textContent.includes('Preparing 10%') && document.body.textContent.includes('Independent progress fixture')`);
    const emit = domains => c.evaluate(`(()=>{const entry=window.__nativeLive.sources.at(-1);entry.source.dispatchEvent(new MessageEvent('invalidated',{data:JSON.stringify({serverEpoch:entry.epoch,domains:${JSON.stringify(domains)}})}));return true})()`);
    c.evaluate('window.__nativeLive.requests=[];true');
    for (const percent of [25, 50, 75]) {
      c.evaluate(`window.__progress.body.percent=${percent};true`);
      emit(['preparation']);
      c.wait(`document.querySelector('.power-button').textContent.includes('Preparing ${percent}%')`);
    }
    const counts = c.evaluate(`Object.fromEntries(['runtime','preparation','logs'].map(domain=>[domain,window.__nativeLive.requests.filter(read=>new URL(read.url,location.href).pathname==='/api/v1/instance/'+domain).length]))`);
    assert.deepEqual(counts, { runtime: 0, preparation: 3, logs: 0 });

    c.evaluate('window.__progress.holdRuntime=true;true');
    emit(['runtime']);
    c.wait('window.__progress.heldRuntime.length===1');
    c.evaluate('window.__progress.body.percent=88;true');
    emit(['preparation']);
    c.wait(`document.querySelector('.power-button').textContent.includes('Preparing 88%')`);
    c.evaluate('window.__progress.holdRuntime=false;window.__progress.heldRuntime.shift()();true');
    c.wait('window.__progress.runtimeReleased===1');
    c.evaluate('new Promise(resolve=>requestAnimationFrame(()=>requestAnimationFrame(resolve))).then(()=>true)');
    assert.equal(c.evaluate(`document.querySelector('.power-button').textContent.includes('Preparing 88%')`), true, 'Embedded Runtime progress must not overwrite the independent resource.');

    const epoch = c.evaluate('window.__nativeLive.sources.at(-1).epoch');
    c.evaluate('window.__progress.holdProgress=true;window.__progress.body.percent=95;true');
    emit(['preparation']);
    c.wait('window.__progress.heldProgress.length===1');
    c.evaluate('window.__progress.active=false;true');
    await restart();
    c.wait(`window.__nativeLive.sources.some(entry=>entry.epoch&&entry.epoch!==${JSON.stringify(epoch)}) && document.querySelector('.status-pill').textContent.trim()==='OFFLINE'`);
    assert.equal(c.evaluate(`document.body.textContent.includes('Independent progress fixture')`), false, 'New epoch must clear progress even while the old read is held.');
    c.evaluate('window.__progress.heldProgress.shift()();true');
    c.wait(`window.__nativeLive.requests.filter(read=>read.url.includes('/instance/preparation')).length>=6`);
    c.evaluate('new Promise(resolve=>requestAnimationFrame(()=>requestAnimationFrame(resolve))).then(()=>true)');
    assert.equal(c.evaluate(`document.body.textContent.includes('Independent progress fixture')`), false);
  });
});

test('preparation action boundaries discard prior attempts and terminal read failures never keep running progress', { skip: !process.env.ROOTLET_LIVE_BINARY, timeout: 120000 }, async () => {
  await liveScenario('progress-actions', async ({ open }) => {
    const c = open('writer');
    c.evaluate(`(()=>{
      window.__prepAction={phase:'idle',failRead:false,mode:'success',posts:0,starts:0,reads:0,held:[],heldStart:[],heldRead:[],holdReadOnce:false,body:{attempt:1,state:'running',currentStep:'fixture',currentAction:'Previous attempt fixture',percent:25,steps:[]}};
      const original=window.fetch;
      window.fetch=async(url,init)=>{
        const path=new URL(String(url),location.href).pathname, state=window.__prepAction;
        if(path==='/api/v1/instance/start'&&init?.method==='POST'){
          state.starts++;state.phase='pending';await new Promise(resolve=>state.heldStart.push(resolve));
          const response=await original(url,init);state.phase='settled';state.body={...state.body,state:'succeeded',percent:100,currentAction:'Preparation complete'};return response;
        }
        if(path==='/api/v1/instance/prepare'&&init?.method==='POST'){
          state.posts++;state.phase='pending';const response=await original(url,init);
          await new Promise(resolve=>state.held.push(resolve));state.phase='settled';
          return state.mode==='failure'?new Response(JSON.stringify({detail:'Preparation action fixture failed'}),{status:503,headers:response.headers}):response;
        }
        const response=await original(url,init);
        if(path==='/api/v1/instance/preparation'){
          state.reads++;const body=state.failRead?{detail:'Final progress fixture unavailable'}:{preparation:structuredClone(state.body)},status=state.failRead?503:200;
          if(state.holdReadOnce){state.holdReadOnce=false;await new Promise(resolve=>state.heldRead.push(resolve))}
          return new Response(JSON.stringify(body),{status,headers:response.headers});
        }
        if(path==='/api/v1/instance/runtime'){const body=await response.json();if(state.phase==='pending')body.status='preparing';return new Response(JSON.stringify(body),{status:200,headers:response.headers})}
        if(path==='/api/v1/instance'){const body=await response.json();body.readiness.push({id:'progress-fixture',label:'Progress fixture',state:'missing',detail:'Explicit browser fixture',action:'prepare',optional:true});if(state.phase==='settled'&&state.mode==='failure')body.deployment={...body.deployment,state:'failed',preparationError:'Preparation action fixture failed'};return new Response(JSON.stringify(body),{status:200,headers:response.headers})}
        return response;
      };
      document.querySelector('button[aria-label="Refresh"]').click();return true;
    })()`);
    c.wait(`document.body.textContent.includes('Previous attempt fixture')`);
    c.browser('click', 'a[href="/instance"]');
    for (const [index, mode] of ['success', 'failure'].entries()) {
      c.evaluate(`window.__prepAction.mode=${JSON.stringify(mode)};window.__prepAction.failRead=false;window.__prepAction.phase='idle';true`);
      c.browser('click', '.contract-step-action[title="Prepare Progress fixture"]');
      c.wait(`Boolean(document.querySelector('dialog[aria-labelledby="preparation-preview-title"]'))`);
      c.browser('click', 'dialog button.primary');
      c.wait('window.__prepAction.held.length===1');
      c.evaluate('new Promise(resolve=>requestAnimationFrame(()=>requestAnimationFrame(resolve))).then(()=>true)');
      assert.equal(c.evaluate(`document.querySelector('dialog [role="progressbar"]')?.getAttribute('aria-valuenow')`), null, 'New attempt cannot display the previous attempt percentage.');
      const percent = 60 + index * 10;
      c.evaluate(`window.__prepAction.body={...window.__prepAction.body,attempt:${index + 2},percent:${percent},currentAction:'Current attempt fixture'};(()=>{const entry=window.__nativeLive.sources.at(-1);entry.source.dispatchEvent(new MessageEvent('invalidated',{data:JSON.stringify({serverEpoch:entry.epoch,domains:['preparation']})}));return true})()`);
      c.wait(`document.querySelector('dialog [role="progressbar"]')?.getAttribute('aria-valuenow')==='${percent}'`);
      c.evaluate('window.__prepAction.failRead=true;window.__prepAction.held.shift()();true');
      c.wait(`!document.querySelector('dialog button.primary').disabled && window.__prepAction.phase==='settled' && document.querySelector('.status-pill').textContent.trim()==='OFFLINE'`);
      assert.equal(c.evaluate(`document.querySelector('dialog [role="progressbar"]')?.getAttribute('aria-valuenow')===${JSON.stringify(String(percent))}`), false, 'Terminal read failure cannot retain a running percentage.');
      if (mode === 'success') {
        assert.equal(c.evaluate(`document.querySelector('#preparation-preview-title').textContent`), 'Preparation complete');
        assert.equal(c.evaluate(`document.querySelector('dialog').textContent.includes('Current attempt fixture')`), false);
        c.browser('find', 'role', 'button', 'click', '--name', 'Done', '--exact');
      } else {
        assert.equal(c.evaluate(`document.querySelector('#preparation-preview-title').textContent`), 'Retry preparation');
      }
    }
    assert.equal(c.evaluate('window.__prepAction.posts'), 2, 'Read recovery must not repeat preparation writes.');
    c.browser('click', 'button[aria-label="Close preparation preview"]');
    c.evaluate(`window.__prepAction.failRead=false;window.__prepAction.holdReadOnce=true;window.__prepAction.readsBeforeStart=window.__prepAction.reads;(()=>{const entry=window.__nativeLive.sources.at(-1);entry.source.dispatchEvent(new MessageEvent('invalidated',{data:JSON.stringify({serverEpoch:entry.epoch,domains:['preparation']})}));return true})()`);
    c.wait('window.__prepAction.heldRead.length===1');
    c.browser('click', '.power-button');
    c.wait('window.__prepAction.heldStart.length===1');
    c.evaluate(`window.__prepAction.heldRead.shift()();(()=>{const entry=window.__nativeLive.sources.at(-1);entry.source.dispatchEvent(new MessageEvent('invalidated',{data:JSON.stringify({serverEpoch:entry.epoch,domains:['runtime']})}));return true})()`);
    c.wait(`window.__prepAction.reads>=window.__prepAction.readsBeforeStart+2 && document.querySelector('.power-button').textContent.includes('Preparing 0%')`);
    assert.equal(c.evaluate(`document.body.textContent.includes('Current attempt fixture')`), false, 'Start must also fence a previous-attempt retry before its POST reaches the server.');
    c.evaluate(`window.__prepAction.body={...window.__prepAction.body,attempt:4,percent:80,currentAction:'Start preparation fixture'};(()=>{const entry=window.__nativeLive.sources.at(-1);entry.source.dispatchEvent(new MessageEvent('invalidated',{data:JSON.stringify({serverEpoch:entry.epoch,domains:['preparation']})}));return true})()`);
    c.wait(`document.querySelector('.power-button').textContent.includes('Preparing 80%')`);
    c.evaluate('window.__prepAction.heldStart.shift()();true');
    c.wait(`document.querySelector('.status-pill').textContent.trim()==='ONLINE' && !document.querySelector('.power-button').disabled`);
    assert.equal(c.evaluate('window.__prepAction.starts'), 1);
  });
});

test('native visibility pause stops automatic reads and unknown player data is not rendered as zero', { skip: !process.env.ROOTLET_LIVE_BINARY, timeout: 120000 }, async () => {
  await liveScenario('visibility', async ({ open }) => {
    const c = open('reader');
    c.visibility(false);
    c.wait(`window.__nativeLive.sources[0].closed && document.querySelector('[data-live-status]').dataset.liveStatus==='paused'`);
    c.evaluate('window.__nativeLive.requests=[];true');
    await new Promise(resolve => setTimeout(resolve, 11000));
    assert.equal(c.evaluate('window.__nativeLive.requests.length'), 0);
    c.visibility(true);
    c.wait(`document.querySelector('[data-live-status]').dataset.liveStatus==='live' && window.__nativeLive.sources.length===2`);
    c.evaluate(`window.__rosterKnown=false;const original=window.fetch;window.fetch=async(url,init)=>{const response=await original(url,init);if(new URL(String(url),location.href).pathname==='/api/v1/instance/runtime'){const body=await response.json();body.status='online';body.rcon={...body.rcon,enabled:true,connected:true,playersKnown:window.__rosterKnown,playerCount:0,maxPlayers:20};body.players=[];return new Response(JSON.stringify(body),{status:response.status,headers:response.headers})}return response};document.querySelector('button[aria-label="Refresh"]').click();true`);
    c.wait(`document.body.textContent.includes('Player data unavailable')`);
    assert.equal(c.evaluate(`document.body.textContent.includes('No players online')`), false);
    c.evaluate(`window.__rosterKnown=true;document.querySelector('button[aria-label="Refresh"]').click();true`);
    c.wait(`document.body.textContent.includes('No players online')`);
  });
});
