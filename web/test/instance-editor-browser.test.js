// @ts-nocheck
// Owned roots/processes only. No Java installation or execution is needed.
// ROOTLET_EDITOR_BINARY=/tmp/opencode/rootlet-frontend-cleanup \
// ROOTLET_BROWSER_ARGS=--no-sandbox node --test test/instance-editor-browser.test.js
import assert from 'node:assert/strict';
import { execFileSync, spawn } from 'node:child_process';
import { once } from 'node:events';
import { mkdir, mkdtemp } from 'node:fs/promises';
import test from 'node:test';

const binary = process.env.ROOTLET_EDITOR_BINARY;

async function withEditor(name, family, run) {
  assert.ok(binary.startsWith('/tmp/opencode/'), 'Use an isolated test binary.');
  await mkdir('/tmp/opencode', { recursive: true });
  const root = await mkdtemp('/tmp/opencode/rootlet-editor-');
  const child = spawn(binary, ['--root', root, '--listen', '127.0.0.1:0'], { stdio: ['ignore', 'pipe', 'pipe'] });
  const session = `rootlet-editor-${name}-${process.pid}`;
  let browserOpened = false;
  let base;
  const browser = (...args) => {
    const result = JSON.parse(execFileSync('agent-browser', ['--session', session, '--json', ...args], { encoding: 'utf8', timeout: 35_000 }));
    assert.equal(result.success, true, result.error);
    return result.data;
  };
  const evaluate = code => browser('eval', '-b', Buffer.from(code).toString('base64')).result;
  const wait = code => browser('wait', '--fn', code);
  const settled = () => evaluate('new Promise(resolve=>requestAnimationFrame(()=>requestAnimationFrame(resolve))).then(()=>true)');
  const click = name => {
    const snapshot = browser('snapshot', '-i');
    const entry = Object.entries(snapshot.refs).find(([, item]) => item.role === 'button' && item.name === name);
    assert.ok(entry, `Missing ${name}\n${snapshot.snapshot}`);
    browser('click', `@${entry[0]}`);
  };
  // Native modal backgrounds are inert to pointer input. This still requests
  // ordinary SvelteKit link navigation and runs its real discard guard.
  const navigate = href => evaluate(`document.querySelector('a[href="${href}"]').click();true`);
  const configuration = () => fetch(`${base}/api/v1/instance/configuration`).then(response => response.json());
  const fillArgs = value => browser('fill', 'dialog textarea[placeholder^="nogui"]', value);
  try {
    base = await new Promise((resolve, reject) => {
      let output = '';
      const timer = setTimeout(() => reject(new Error(`Startup timeout: ${output}`)), 15_000);
      child.once('error', error => { clearTimeout(timer); reject(error); });
      child.once('exit', code => { clearTimeout(timer); reject(new Error(`Startup exit ${code}: ${output}`)); });
      child.stdout.on('data', chunk => {
        output += chunk;
        const match = output.match(/Open (http:\/\/127\.0\.0\.1:\d+)/);
        if (match) { clearTimeout(timer); resolve(match[1]); }
      });
      child.stderr.on('data', chunk => { output += chunk; });
    });
    assert.equal((await configuration()).state, 'absent');
    const common = 'schema_version=1\nname="Editor fixture"\n';
    const declaration = family === 'java'
      ? `${common}kind="minecraft-java"\n[setup]\nmode="external"\n[minecraft-java]\nplatform="vanilla"\n[process.java]\nmode="jar"\njar="server.jar"\nminimum_version=17\ninitial_heap="1G"\nmaximum_heap="4G"\njvm_args=[]\nargs=["nogui"]\n`
      : `${common}kind="generic-server"\n[setup]\nmode="external"\n[process.${family}]\n${family === 'exec' ? 'command="cat"' : 'unix="run.sh"\nwindows="run.cmd"'}\nargs=[]\n[process.stop]\nmethod="kill"\n`;
    const seed = await fetch(`${base}/api/v1/instance/bootstrap`, { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ source: 'upload', content: declaration, ...(family === 'java' ? { javaRuntime: 'system:editor-saved' } : {}) }) });
    assert.equal(seed.status, 200, await seed.text());
    assert.equal((await configuration()).state, 'valid');
    browser(...(process.env.ROOTLET_BROWSER_ARGS ? ['--args', process.env.ROOTLET_BROWSER_ARGS] : []), 'open', `${base}/settings`);
    browserOpened = true;
    browser('wait', '--text', 'Managed Java directory');
    await run({ root, base, browser, evaluate, wait, settled, click, navigate, configuration, fillArgs });
  } catch (error) {
    const snapshot = browserOpened ? browser('snapshot', '-i').snapshot : '';
    throw new Error(`${error.message}\nOwned root: ${root}\n${snapshot}`, { cause: error });
  } finally {
    try {
      if (browserOpened) browser('close');
      if (base && child.exitCode === null) {
        let runtime = await fetch(`${base}/api/v1/instance/runtime`).then(response => response.json());
        if (runtime.pid) {
          await fetch(`${base}/api/v1/instance/stop`, { method: 'POST' });
          runtime = await fetch(`${base}/api/v1/instance/runtime`).then(response => response.json());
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
}

function installReads(evaluate, { configuration = false, inventory = false } = {}) {
  evaluate(`
    window.__reads={holdConfiguration:${configuration},holdInventory:${inventory},configHeld:[],inventoryHeld:[],configReturned:0,inventoryReturned:0,failInventory:false};
    const original=window.fetch;
    window.fetch=async(url,init)=>{
      const state=window.__reads,path=new URL(String(url),location.href).pathname;
      const response=await original(url,init);
      if(path==='/api/v1/instance/configuration' && !init?.method){
        if(state.holdConfiguration)await new Promise(resolve=>state.configHeld.push(resolve));
        state.configReturned++;return response;
      }
      if(path==='/api/v1/java/inventory'){
        const fail=state.failInventory;
        const fixture=structuredClone(state.inventoryFixture || {runtimes:[{id:'managed:fixture-21',displayName:'Fixture Java 21',major:21,source:'managed',valid:true}]});
        if(state.holdInventory)await new Promise(resolve=>state.inventoryHeld.push(resolve));
        state.inventoryReturned++;
        if(fail)return new Response(JSON.stringify({detail:'Fixture inventory unavailable'}),{status:503,headers:{'Content-Type':'application/json'}});
        return new Response(JSON.stringify(fixture),{headers:{'Content-Type':'application/json'}});
      }
      return response;
    };true;
  `);
}

test('late configuration reads cannot clear another page dirty guard', { skip: !binary, timeout: 120_000 }, async () => {
  await withEditor('late-config', 'exec', async ({ browser, evaluate, wait, settled, navigate }) => {
    installReads(evaluate, { configuration: true });
    navigate('/instance');
    wait('window.__reads.configHeld.length===1');
    navigate('/settings');
    browser('wait', '--text', 'Managed Java directory');
    browser('fill', 'input[placeholder=".rootlet/java"]', 'keep-this-directory');
    evaluate('window.__prompts=0;window.confirm=()=>{window.__prompts++;return false;};window.__reads.configHeld[0]();true');
    wait('window.__reads.configReturned===1');
    settled();
    navigate('/console');
    settled();
    assert.equal(evaluate('window.__prompts'), 1, 'Late reads must not release the new Settings dirty guard.');
    assert.equal(evaluate('location.pathname'), '/settings');
    assert.equal(evaluate(`document.querySelector('input[placeholder=".rootlet/java"]').value`), 'keep-this-directory');
  });
});

test('configuration becomes usable while inventory is pending and scan completion preserves edits', { skip: !binary, timeout: 120_000 }, async () => {
  await withEditor('inventory', 'java', async ({ browser, evaluate, wait, settled, navigate }) => {
    installReads(evaluate, { inventory: true });
    navigate('/instance');
    wait('window.__reads.inventoryHeld.length===1 && window.__reads.configReturned===1');
    settled();
    assert.equal(evaluate('Boolean(document.querySelector(".execution-card button.edit"))'), true, 'Valid configuration must not wait for inventory.');
    browser('click', '.execution-card button.edit');
    browser('wait', '--text', 'Edit execution');
    assert.equal(evaluate('document.querySelector("dialog select").value'), 'system:editor-saved');
    assert.equal(evaluate('document.querySelector("dialog select").textContent.includes("scanning")'), true);
    browser('fill', 'input[placeholder="4G"]', '8G');
    browser('fill', 'dialog textarea[placeholder^="nogui"]', '--label "While scanning"');
    evaluate('window.__argv=document.activeElement;window.__reads.holdInventory=false;window.__reads.inventoryHeld[0]();true');
    wait('window.__reads.inventoryReturned===1');
    settled();
    assert.equal(evaluate('document.activeElement===window.__argv && window.__argv.isConnected'), true);
    assert.equal(evaluate(`document.querySelector('input[placeholder="4G"]').value`), '8G');
    assert.equal(evaluate('document.querySelector("dialog textarea[placeholder^=nogui]").value'), '--label "While scanning"');
    assert.equal(evaluate('document.querySelector("dialog select").value'), 'system:editor-saved');
    assert.equal(evaluate('document.querySelector("dialog button[type=submit]").disabled'), false);
    evaluate('window.__reads.failInventory=true;true');
    browser('click', 'dialog .editor-card-heading button');
    browser('wait', '--text', 'Fixture inventory unavailable');
    assert.equal(evaluate('document.querySelector("dialog textarea[placeholder^=nogui]").value'), '--label "While scanning"');
    assert.equal(evaluate('document.querySelector("dialog button[type=submit]").disabled'), false);
  });
});

test('a delayed successful write cannot close or clear a newly opened editor', { skip: !binary, timeout: 120_000 }, async () => {
  await withEditor('late-write', 'exec', async ({ base, browser, evaluate, wait, settled, navigate, configuration, fillArgs }) => {
    navigate('/instance');
    wait('Boolean(document.querySelector(".execution-card button.edit"))');
    browser('click', '.execution-card button.edit');
    browser('wait', '--text', 'Edit execution');
    evaluate(`window.__writes={held:[],puts:0,returned:0,refreshes:0,watch:false,instanceRevision:null};const original=window.fetch;window.fetch=async(url,init)=>{const state=window.__writes,path=new URL(String(url),location.href).pathname;const response=await original(url,init);if(path==='/api/v1/instance/configuration' && init?.method==='PUT'){state.puts++;await new Promise(resolve=>state.held.push(resolve));state.returned++;return response;}if(path==='/api/v1/instance'){state.instanceRevision=(await response.clone().json()).configuration.revision;if(state.watch){state.refreshes++;return new Response(JSON.stringify({detail:'Fixture readiness refresh failure'}),{status:503,headers:{'Content-Type':'application/json'}});}}return response;};window.confirm=()=>true;true`);
    fillArgs('--saved-a');
    browser('click', 'dialog button[type=submit]');
    wait('window.__writes.held.length===1');
    const savedA = await configuration();
    assert.deepEqual(savedA.definition.process.exec.args, ['--saved-a']);
    navigate('/settings');
    browser('wait', '--text', 'Managed Java directory');
    const updated = await fetch(`${base}/api/v1/instance/configuration`, { method: 'PUT', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ expectedExists: true, revision: savedA.revision, definition: { ...savedA.definition, name: 'Newer B' }, local: savedA.local }) });
    assert.equal(updated.status, 200);
    const newest = await configuration();
    browser('click', 'button[aria-label="Refresh"]');
    wait(`window.__writes.instanceRevision===${JSON.stringify(newest.revision)}`);
    settled();
    navigate('/instance');
    wait('Boolean(document.querySelector(".execution-card button.edit"))');
    browser('click', '.execution-card button.edit');
    browser('wait', '--text', 'Edit execution');
    fillArgs('--unsaved-b');
    evaluate('window.__writes.watch=true;window.__writes.held[0]();true');
    wait('window.__writes.refreshes>=1');
    settled();
    assert.equal(evaluate('Boolean(document.querySelector("dialog[open]"))'), true, 'An old save must not close editor B.');
    assert.equal(evaluate('document.querySelector("dialog textarea[placeholder^=nogui]").value'), '--unsaved-b');
    assert.equal(evaluate('document.querySelector("dialog").textContent.includes("Configuration changed outside")'), false);
    assert.equal(evaluate('window.__writes.puts'), 1, 'No retry after persistence confirmation.');
    evaluate('window.__prompts=0;window.confirm=()=>{window.__prompts++;return false;};true');
    navigate('/console');
    settled();
    assert.equal(evaluate('window.__prompts'), 1, 'Editor B must remain dirty.');
  });
});

for (const oldFailure of [false, true]) {
  test(`old inventory ${oldFailure ? 'failure' : 'success'} cannot affect a remounted editor`, { skip: !binary, timeout: 120_000 }, async () => {
    await withEditor(`old-scan-${oldFailure}`, 'java', async ({ browser, evaluate, wait, settled, navigate, fillArgs }) => {
      installReads(evaluate, { inventory: true });
      evaluate(`window.__reads.failInventory=${oldFailure};window.__reads.inventoryFixture={runtimes:[{id:'managed:old-17',displayName:'Old fixture 17',major:17,source:'managed',valid:true}]};true`);
      navigate('/instance');
      wait('window.__reads.inventoryHeld.length===1');
      navigate('/settings');
      browser('wait', '--text', 'Managed Java directory');
      evaluate(`window.__reads.holdInventory=false;window.__reads.failInventory=false;window.__reads.inventoryFixture={runtimes:[{id:'managed:new-21',displayName:'New fixture 21',major:21,source:'managed',valid:true}]};true`);
      navigate('/instance');
      wait('window.__reads.inventoryReturned===1 && Boolean(document.querySelector(".execution-card button.edit"))');
      browser('click', '.execution-card button.edit');
      browser('wait', '--text', 'Edit execution');
      fillArgs('--keep-b');
      evaluate('window.__reads.inventoryHeld[0]();true');
      wait('window.__reads.inventoryReturned===2');
      settled();
      assert.equal(evaluate('document.querySelector("dialog select").textContent.includes("New fixture 21")'), true);
      assert.equal(evaluate('document.querySelector("dialog select").textContent.includes("Old fixture 17")'), false);
      assert.equal(evaluate('document.querySelector("dialog").textContent.includes("Fixture inventory unavailable")'), false);
      assert.equal(evaluate('document.querySelector("dialog textarea[placeholder^=nogui]").value'), '--keep-b');
      evaluate('window.__prompts=0;window.confirm=()=>{window.__prompts++;return false;};true');
      navigate('/console');
      settled();
      assert.equal(evaluate('window.__prompts'), 1);
    });
  });
}

test('confirmed saves rebase newer edits and close normally despite failed readiness refresh', { skip: !binary, timeout: 120_000 }, async () => {
  await withEditor('pending-edits', 'exec', async ({ browser, evaluate, wait, settled, navigate, configuration, fillArgs }) => {
    navigate('/instance');
    wait('Boolean(document.querySelector(".execution-card button.edit"))');
    browser('click', '.execution-card button.edit');
    browser('wait', '--text', 'Edit execution');
    evaluate(`window.__save={held:[],hold:true,puts:0,refreshes:0};const original=window.fetch;window.fetch=async(url,init)=>{const state=window.__save,path=new URL(String(url),location.href).pathname;const response=await original(url,init);if(path==='/api/v1/instance/configuration' && init?.method==='PUT'){state.puts++;if(state.hold)await new Promise(resolve=>state.held.push(resolve));}if(path==='/api/v1/instance'){state.refreshes++;return new Response(JSON.stringify({detail:'Fixture readiness refresh failure'}),{status:503,headers:{'Content-Type':'application/json'}});}return response;};true`);
    fillArgs('--submitted');
    browser('click', 'dialog button[type=submit]');
    wait('window.__save.held.length===1');
    assert.deepEqual((await configuration()).definition.process.exec.args, ['--submitted']);
    fillArgs('--newer-edit');
    evaluate('window.__save.hold=false;window.__save.held[0]();true');
    wait('window.__save.refreshes>=1');
    settled();
    assert.equal(evaluate('document.querySelector("dialog textarea[placeholder^=nogui]").value'), '--newer-edit');
    wait('!document.querySelector("dialog button[type=submit]").disabled');
    assert.equal(evaluate('document.querySelector("dialog").textContent.includes("Configuration changed outside")'), false);
    assert.equal(evaluate('window.__save.puts'), 1);
    browser('click', 'dialog button[type=submit]');
    wait('document.querySelectorAll("dialog[open]").length===0');
    assert.equal(evaluate('location.pathname'), '/instance');
    assert.equal(evaluate('document.querySelector(".instance-view").textContent.includes("Configuration changed outside")'), false);
    assert.deepEqual((await configuration()).definition.process.exec.args, ['--newer-edit']);
    assert.equal(evaluate('window.__save.puts'), 2, 'One PUT per explicit Save, no retries.');
  });
});

for (const family of ['java', 'script', 'exec']) {
  test(`${family} targets follow explicit policy while daily fields remain editable`, { skip: !binary, timeout: 120_000 }, async () => {
    await withEditor(`policy-${family}`, family, async ({ base, browser, evaluate, wait, navigate, configuration, fillArgs }) => {
      // Java/script policy changes are UI transport fixtures, not proof of real
      // Java execution. Exec exercises the real persisted first-use boundary.
      evaluate(`window.__policy={locked:false,running:false,instanceRevision:null};const original=window.fetch;window.fetch=async(url,init)=>{const response=await original(url,init),path=new URL(String(url),location.href).pathname;if(path==='/api/v1/instance/configuration' && !init?.method && ${family !== 'exec'}){const body=await response.json();body.identityLocked=window.__policy.locked;return new Response(JSON.stringify(body),{headers:response.headers});}if(path==='/api/v1/instance')window.__policy.instanceRevision=(await response.clone().json()).configuration.revision;if(path==='/api/v1/instance/runtime' && window.__policy.running){const body=await response.json();body.status='online';return new Response(JSON.stringify(body),{headers:response.headers});}return response;};true`);
      const targets = family === 'java' ? ['process.java.jar'] : family === 'script' ? ['process.script.unix', 'process.script.windows'] : ['process.exec.command'];
      const targetStates = () => evaluate(`JSON.stringify(${JSON.stringify(targets)}.map(key=>document.querySelector('[data-field="'+key+'"]').readOnly))`);
      const openEditor = () => {
        navigate('/instance');
        wait('Boolean(document.querySelector(".execution-card button.edit"))');
        browser('click', '.execution-card button.edit');
        browser('wait', '--text', 'Edit execution');
      };
      openEditor();
      assert.deepEqual(JSON.parse(targetStates()), targets.map(() => false));
      browser('click', 'dialog footer button[type=button]');
      navigate('/settings');
      browser('wait', '--text', 'Managed Java directory');
      if (family === 'exec') {
        const started = await fetch(`${base}/api/v1/instance/start`, { method: 'POST' });
        assert.equal(started.status, 200);
        const stopped = await fetch(`${base}/api/v1/instance/stop`, { method: 'POST' });
        assert.equal(stopped.status, 200);
        const used = await configuration();
        assert.equal(used.identityLocked, true);
        browser('click', 'button[aria-label="Refresh"]');
        wait(`window.__policy.instanceRevision===${JSON.stringify(used.revision)}`);
      } else evaluate('window.__policy.locked=true;true');
      openEditor();
      assert.deepEqual(JSON.parse(targetStates()), targets.map(() => true));
      assert.equal(evaluate('document.querySelector("dialog textarea").readOnly || document.querySelector("dialog textarea").matches(":disabled")'), false);
      if (family === 'java') {
        assert.equal(evaluate(`document.querySelector('[data-field="process.java.maximumHeap"]').readOnly`), false);
        assert.equal(evaluate('document.querySelector("dialog select").disabled'), false);
      }
      if (family === 'exec') {
        fillArgs('--daily-after-use');
        browser('click', 'dialog button[type=submit]');
        wait('document.querySelectorAll("dialog[open]").length===0');
        const saved = await configuration();
        assert.equal(saved.identityLocked, true);
        assert.deepEqual(saved.definition.process.exec.args, ['--daily-after-use']);
        browser('click', '.identity-card button.edit');
        browser('wait', '--text', 'Edit Instance name');
        assert.equal(evaluate('document.querySelector("dialog input").readOnly'), false);
        browser('fill', 'dialog input', 'Renamed used exec');
        browser('click', 'dialog button[type=submit]');
        wait('document.querySelectorAll("dialog[open]").length===0');
        assert.equal((await configuration()).definition.name, 'Renamed used exec');
        openEditor();
      }
      evaluate('window.__policy.running=true;document.dispatchEvent(new Event("visibilitychange"));true');
      wait('document.querySelector("dialog fieldset").disabled');
    });
  });
}

for (const observedBeforeAck of [true, false]) {
test(`same-mounted save preserves authority observed ${observedBeforeAck ? 'before acknowledgment' : 'during refresh'}`, { skip: !binary, timeout: 120_000 }, async () => {
  await withEditor(`same-owner-authority-${observedBeforeAck}`, 'java', async ({ base, browser, evaluate, wait, settled, navigate, configuration, fillArgs }) => {
    navigate('/instance');
    wait('Boolean(document.querySelector(".execution-card button.edit"))');
    browser('click', '.execution-card button.edit');
    browser('wait', '--text', 'Edit execution');
    wait('!document.querySelector("dialog .editor-card-heading button").disabled');
    evaluate(`window.__same={puts:0,putHeld:[],metaHeld:[],holdMeta:false,metaReturned:0,revision:null,node:document.querySelector('dialog')};const original=window.fetch;window.fetch=async(url,init)=>{const state=window.__same,path=new URL(String(url),location.href).pathname;const response=await original(url,init);if(path==='/api/v1/instance/configuration' && init?.method==='PUT'){state.puts++;await new Promise(resolve=>state.putHeld.push(resolve));}if(path==='/api/v1/instance'){state.revision=(await response.clone().json()).configuration.revision;if(state.holdMeta)await new Promise(resolve=>state.metaHeld.push(resolve));state.metaReturned++;}return response;};true`);
    fillArgs('--submitted-same');
    browser('click', 'dialog button[type=submit]');
    wait('window.__same.putHeld.length===1');
    const saved = await configuration();
    if (!observedBeforeAck) evaluate('window.__same.holdMeta=true;true');
    const external = structuredClone(saved.definition);
    external.name = 'External revision';
    external.process.java.args = ['--external'];
    const changed = await fetch(`${base}/api/v1/instance/configuration`, { method: 'PUT', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ expectedExists: true, revision: saved.revision, definition: external, local: saved.local }) });
    assert.equal(changed.status, 200);
    const newest = await configuration();
    if (observedBeforeAck) {
      browser('click', 'dialog .editor-card-heading button');
      wait(`window.__same.revision===${JSON.stringify(newest.revision)} && window.__same.metaReturned>=1`);
    }
    settled();
    assert.equal(evaluate('document.querySelector("dialog")===window.__same.node'), true, 'Refresh must keep the dirty editor mounted.');
    if (observedBeforeAck) assert.equal(evaluate('document.querySelector("dialog").textContent.includes("Configuration changed outside")'), true);
    evaluate('window.__same.holdMeta=true;window.__same.putHeld[0]();true');
    wait('window.__same.metaHeld.length>=1');
    settled();
    if (observedBeforeAck) assert.equal(evaluate('document.querySelector("dialog").textContent.includes("Configuration changed outside")'), true, 'Old acknowledgment must not hide an already known conflict while refetching.');
    evaluate('window.__same.holdMeta=false;for(const release of window.__same.metaHeld.splice(0))release();true');
    wait(`window.__same.revision===${JSON.stringify(newest.revision)} && window.__same.metaReturned>=${observedBeforeAck ? 2 : 1}`);
    settled();
    assert.equal(evaluate('document.querySelector("dialog[open]")===window.__same.node'), true);
    assert.equal(evaluate('document.querySelector("dialog").textContent.includes("Configuration changed outside")'), true);
    assert.equal(evaluate('document.querySelector("dialog textarea[placeholder^=nogui]").value'), '--submitted-same');
    assert.equal(evaluate('window.__same.puts'), 1);
    const final = await configuration();
    assert.equal(final.revision, newest.revision);
    assert.deepEqual(final.definition.process.java.args, ['--external']);
  });
});
}
