// @ts-nocheck
// Opt-in real DOM regression; no browser dependency is added to npm test.
// Start Rootlet against an EMPTY throwaway root, then run:
// ROOTLET_ONBOARDING_URL=http://127.0.0.1:19102 ROOTLET_BROWSER_ARGS=--no-sandbox \
//   node --test test/onboarding-browser.test.js
import assert from 'node:assert/strict';
import { execFileSync, spawn } from 'node:child_process';
import { once } from 'node:events';
import { mkdtemp } from 'node:fs/promises';
import test, { after } from 'node:test';

const owned = [];
async function ownedOnboardingServer(binary) {
  assert.ok(binary.startsWith('/tmp/opencode/'), 'Use an isolated test binary.');
  const root = await mkdtemp('/tmp/opencode/rootlet-sse-onboarding-');
  const child = spawn(binary, ['--root', root, '--listen', '127.0.0.1:0'], { stdio: ['ignore', 'pipe', 'pipe'] });
  const server = { root, child, base: null };
  owned.push(server);
  server.base = await new Promise((resolve, reject) => {
    let output = '';
    const timer = setTimeout(() => reject(new Error(output)), 15000);
    child.once('error', error => { clearTimeout(timer); reject(error); });
    child.once('exit', code => { clearTimeout(timer); reject(new Error(`Exit ${code}: ${output}`)); });
    child.stdout.on('data', chunk => { output += chunk; const match = output.match(/Open (http:\/\/127\.0\.0\.1:\d+)/); if (match) { clearTimeout(timer); resolve(match[1]); } });
    child.stderr.on('data', chunk => { output += chunk; });
  });
  return server.base;
}

after(async () => {
  for (const { child, base } of owned) {
    if (child.exitCode !== null || child.signalCode !== null) continue;
    try {
      if (base) {
        let runtime = await fetch(base+'/api/v1/instance/runtime').then(response => response.json());
        if (runtime.pid) await fetch(base+'/api/v1/instance/stop', { method: 'POST' });
        for (let i = 0; i < 100 && runtime.pid; i++) { await new Promise(resolve => setTimeout(resolve, 30)); runtime = await fetch(base+'/api/v1/instance/runtime').then(response => response.json()); }
        assert.equal(runtime.status, 'offline'); assert.ok(!runtime.pid);
      }
    } finally { const exit = once(child, 'exit'); child.kill('SIGINT'); await exit; }
  }
});

const ownedBinary = process.env.ROOTLET_ONBOARDING_BINARY;
const base = process.env.ROOTLET_ONBOARDING_URL || (ownedBinary ? await ownedOnboardingServer(ownedBinary) : undefined);

test('unused Instance choices preserve input without discard, remain editable after creation, and lock after execution', { skip: !base, timeout: 180_000 }, async () => {
  const url = new URL(base);
  assert.ok(['127.0.0.1', 'localhost', '[::1]'].includes(url.hostname), 'Use a local throwaway Rootlet instance.');
  const before = await fetch(new URL('/api/v1/instance/configuration', base)).then((response) => response.json());
  assert.equal(before.state, 'absent', 'Refusing to test against an existing or damaged instance.');
  assert.equal(before.exists, false);
  const session = `rootlet-setup-regression-${process.pid}`;
  function browser(...args) {
    const output = execFileSync('agent-browser', ['--session', session, '--json', ...args], { encoding: 'utf8', timeout: 35_000 });
    const result = JSON.parse(output);
    assert.equal(result.success, true, result.error);
    return result.data;
  }
  const evaluate = (source) => browser('eval', '-b', Buffer.from(source).toString('base64')).result;
  const wait = (source) => browser('wait', '--fn', source);
  const fill = (label, value) => browser('find', 'label', label, 'fill', value);
  const click = (label) => {
    const snapshot = browser('snapshot', '-i');
    const entry = Object.entries(snapshot.refs).find(([, item]) => item.role === 'button' && (item.name === label || item.name.startsWith(`${label} `)));
    assert.ok(entry, `Button not found: ${label}\n${snapshot.snapshot}`);
    browser('click', `@${entry[0]}`);
  };
  const link = (label) => {
    const snapshot = browser('snapshot', '-i');
    const entry = Object.entries(snapshot.refs).find(([, item]) => item.role === 'link' && item.name === label);
    assert.ok(entry, `Link not found: ${label}`);
    browser('click', `@${entry[0]}`);
  };
  const choose = (label, value) => {
    const snapshot = browser('snapshot', '-i');
    const entry = Object.entries(snapshot.refs).find(([, item]) => item.role === 'combobox' && item.name === label);
    assert.ok(entry, `Select not found: ${label}`);
    browser('select', `@${entry[0]}`, value);
  };
  const values = () => evaluate(`Object.fromEntries([...document.querySelectorAll('dialog label')].filter(label => label.querySelector('input')).map(label => [label.firstChild.textContent.trim(), label.querySelector('input').value]))`);
  const geometry = () => evaluate(`(()=>{
    const body=document.querySelector('dialog .body'), origin=body.getBoundingClientRect();
    return Object.fromEntries([...document.querySelectorAll('dialog [data-field], .validation-summary')].map(input=>{
      const rect=input.getBoundingClientRect();
      return [input.dataset.field || 'summary', {width:rect.width,height:rect.height,x:rect.left-origin.left,y:rect.top-origin.top+(input.dataset.field ? body.scrollTop : 0)}];
    }));
  })()`);
  const stable = (before, after) => {
    assert.deepEqual(Object.keys(after), Object.keys(before));
    for (const key of Object.keys(before)) for (const axis of ['width', 'height', 'x', 'y']) {
      assert.ok(Math.abs(before[key][axis] - after[key][axis]) <= 1, `${key}.${axis} shifted: ${before[key][axis]} -> ${after[key][axis]}`);
    }
  };

  try {
    browser(...(process.env.ROOTLET_BROWSER_ARGS ? ['--args', process.env.ROOTLET_BROWSER_ARGS] : []), 'open', base);
    browser('wait', '--text', 'Initialize this Instance?');
    click('Initialize Instance');
    browser('wait', '--text', 'Game');
    assert.equal(evaluate('document.querySelector("select[aria-label=Game]").value'), '');
    assert.deepEqual(evaluate('[...document.querySelectorAll(".method-grid strong")].map(e=>e.textContent)'), ['Script', 'Executable']);
    assert.equal(evaluate('[...document.querySelectorAll(".method-grid button")].every(button=>button.disabled)'), true);
    assert.equal(evaluate('document.querySelectorAll("dialog input").length'), 0);
    evaluate('window.__discardPrompts = 0; window.confirm = () => { window.__discardPrompts++; return false; }; true');
    browser('select', 'select[aria-label="Game"]', 'generic-server');
    click('Executable');
    assert.equal(evaluate('document.querySelector("select[aria-label=Game]").value'), 'generic-server');
    assert.deepEqual(evaluate('[...document.querySelectorAll(".method-grid strong")].map(e=>e.textContent)'), ['Script', 'Executable']);
    click('Script');
    assert.equal(evaluate('document.querySelector("select[aria-label=Game]").value'), 'generic-server');
    wait(`Boolean(document.querySelector('#onboarding-error-process-script')?.textContent.trim())`);
    evaluate('document.querySelector("dialog .body").scrollTop = 0; true');
    assert.equal(evaluate(`(()=>{const summary=document.querySelector('.validation-summary').getBoundingClientRect();const body=document.querySelector('dialog .body').getBoundingClientRect();const dialog=document.querySelector('dialog').getBoundingClientRect();return summary.top >= dialog.top && summary.bottom <= body.top && summary.bottom < dialog.bottom;})()`), true, 'Validation must stay above the scrolling form, not overlay its controls.');
    click('Review issue');
    assert.equal(evaluate('document.activeElement.dataset.field'), 'process.script.unix');
    assert.equal(evaluate(`document.querySelector('#onboarding-error-process-script').getBoundingClientRect().bottom <= document.querySelector('[data-field="process.script.args"]').getBoundingClientRect().top`), true, 'Script validation belongs before arguments/stop settings.');
    for (const [width, height] of [[1280, 900], [390, 844]]) {
      browser('set', 'viewport', String(width), String(height));
      const invalid = geometry();
      fill('Unix script', 'run.sh');
      wait(`!document.querySelector('#onboarding-error-process-script').textContent.trim() && document.querySelector('.summary-copy strong').textContent === 'Ready to save'`);
      stable(invalid, geometry());
      assert.equal(evaluate('document.activeElement.dataset.field'), 'process.script.unix');
      const valid = geometry();
      fill('Server arguments', '"unfinished');
      wait(`Boolean(document.querySelector('#onboarding-error-process-script-args').textContent.trim())`);
      stable(valid, geometry());
      fill('Server arguments', '');
      wait(`document.querySelector('.summary-copy strong').textContent === 'Ready to save'`);
      stable(valid, geometry());
      fill('Unix script', '');
      wait(`Boolean(document.querySelector('#onboarding-error-process-script')?.textContent.trim())`);
      stable(invalid, geometry());
    }
    browser('select', 'select[aria-label="Game"]', 'minecraft-java');
    browser('wait', '--text', 'Platform');
    assert.deepEqual(evaluate('[...document.querySelectorAll(".method-grid strong")].map(e=>e.textContent)'), ['Managed', 'JAR', 'Script']);
    for (const [width, height] of [[1280, 900], [390, 844]]) {
      browser('set', 'viewport', String(width), String(height));
      evaluate('document.querySelector("dialog .body").scrollTop = 0; true');
      const layout = evaluate(`(()=>{const buttons=[...document.querySelectorAll('.method-grid button')].map(button=>button.getBoundingClientRect());const body=document.querySelector('dialog .body').getBoundingClientRect();const name=document.querySelector('[data-field="name"]').getBoundingClientRect();return {tops:buttons.map(rect=>rect.top),heights:buttons.map(rect=>rect.height),firstFieldVisible:name.top>=body.top && name.bottom<=body.bottom,overflow:document.querySelector('dialog .body').scrollWidth>document.querySelector('dialog .body').clientWidth};})()`);
      assert.ok(layout.tops.every(top => Math.abs(top-layout.tops[0]) < 1), 'All Minecraft methods must share one row.');
      assert.ok(layout.heights.every(height => height <= 40), 'Deployment choices must be compact buttons.');
      assert.equal(layout.firstFieldVisible, true, 'Do not scroll just to reach the first launch input.');
      assert.equal(layout.overflow, false, 'Narrow forms must not overflow horizontally.');
    }
    browser('set', 'viewport', '1280', '900');
    assert.equal(evaluate('document.querySelectorAll("select[aria-label=Runtime]").length'), 0);
    click('Script');
    assert.equal(evaluate('document.querySelector("select[aria-label=Game]").value'), 'minecraft-java');
    click('Managed server');
    browser('wait', '--text', 'Platform');
    assert.equal(evaluate('document.querySelectorAll("select[aria-label=Runtime]").length'), 0);
    assert.equal(evaluate(`document.querySelector('dialog').textContent.includes('Use provider-suggested arguments')`), false);
    assert.equal(evaluate('window.__discardPrompts'), 0, 'Empty choices must never prompt discard.');
    assert.equal(evaluate(`performance.getEntriesByType('resource').filter(entry => entry.name.includes('/api/v1/java/inventory')).length`), 0, 'Managed creation must not scan Java inventory.');
    fill('Name', 'Keep this server');
    fill('Initial RAM', '2G');
    fill('Maximum RAM', '6G');
    fill('JVM arguments', '-Dlabel="My server"');
    // All deployment methods stay under Minecraft and retain applicable input.
    click('Script');
    assert.equal(values().Name, 'Keep this server');
    assert.equal(evaluate('document.querySelector("select[aria-label=Game]").value'), 'minecraft-java');
    click('Existing server JAR');
    browser('wait', '--text', 'Server JAR');
    assert.equal(evaluate(`document.querySelector('[data-field="process.java.jar"]').value`), 'server.jar', 'Server JAR is prefilled, not just a placeholder.');
    assert.equal(values().Name, 'Keep this server');
    assert.equal(values()['Initial RAM'], '2G');
    assert.equal(values()['JVM arguments'], '-Dlabel="My server"');
    // Selecting a platform for the first time must also preserve typed input.
    browser('select', 'select[aria-label="Platform"]', 'vanilla');
    wait(`document.querySelector('.summary-copy strong')?.textContent === 'Ready to save'`);
    // A carried Managed recommendation is optional metadata for an external
    // JAR. Clear it only after the external description is current.
    if (evaluate(`Boolean(document.querySelector('input[data-field="config.version"]'))`)) browser('fill', 'input[data-field="config.version"]', '');
    assert.equal(values().Name, 'Keep this server');
    assert.equal(values()['Maximum RAM'], '6G');
    browser('select', 'select[aria-label="Platform"]', 'fabric');
    browser('select', 'select[aria-label="Platform"]', 'vanilla');
    assert.equal(values().Name, 'Keep this server');
    assert.equal(values()['Initial RAM'], '2G');
    assert.equal(evaluate('window.__discardPrompts'), 0, 'Changing platform before setup must not discard input.');
    fill('Server JAR', 'server.jar');
    assert.equal(evaluate(`document.querySelectorAll('[data-field="process.java.minimumVersion"]').length`), 0, 'JAR chooses a runtime instead of asking for a major number.');
    fill('Server arguments', 'nogui --name "My world"');
    fill('JVM arguments', '-Dlabel="partial');
    assert.equal(evaluate('document.querySelector("select[aria-label=Runtime]").value'), 'auto');
    // First open/scan uses the actual local server. Closing a child modal must
    // return to the same still-mounted draft, including unfinished argv text.
    click('Manage Java runtimes');
    wait(`document.querySelector('.runtime-dialog[open]') !== null`);
    wait(`!document.querySelector('.runtime-dialog').textContent.includes('Scanning local Java runtimes')`);
    browser('press', 'Escape');
    wait(`document.querySelector('.runtime-dialog') === null`);
    assert.equal(evaluate('document.querySelectorAll("dialog[open]").length'), 1);
    assert.equal(evaluate('document.activeElement.getAttribute("aria-label")'), 'Manage Java runtimes');
    assert.equal(values()['JVM arguments'], '-Dlabel="partial');

    // Explicit transport fixture: exercise install/scan error and pending paths
    // without downloading Java or claiming an actual installation took place.
    evaluate(`
      window.__runtimeFixture = { original: window.fetch, scanFailure: true, catalogFailure: true, installed: false, hold: true, failInstall: true, installCalls: 0 };
      window.fetch = async (url, init) => {
        const state = window.__runtimeFixture, path = new URL(String(url), location.href).pathname;
        const json = (body, status=200) => new Response(JSON.stringify(body), {status, headers:{'Content-Type':'application/json'}});
        if (path === '/api/v1/java/inventory') return state.scanFailure ? json({detail:'Fixture scan failure'},503) : json({runtimes:state.installed ? [{id:'managed:temurin-21',displayName:'Fixture Temurin 21',major:21,source:'managed',valid:true}] : []});
        if (path === '/api/v1/java/catalog') return state.catalogFailure ? json({detail:'Fixture catalog failure'},503) : json({availableReleases:[21,17],availableLtsReleases:[21,17],mostRecentLts:21});
        if (path === '/api/v1/java/install') {
          state.installCalls++;
          if (state.hold) await new Promise(resolve=>state.release=resolve);
          if (state.failInstall) return json({detail:'Fixture install failure'},503);
          state.installed=true;
          return json({id:'managed:temurin-21',displayName:'Fixture Temurin 21',major:21,source:'managed',valid:true});
        }
        if (path === '/api/v1/onboarding/describe' && JSON.parse(init.body).setup?.mode === 'managed') state.managedRuntime=JSON.parse(init.body).runtimeId;
        return state.original(url, init);
      };
      true;
    `);
    click('Manage Java runtimes');
    browser('wait', '--text', 'Fixture scan failure');
    browser('wait', '--text', 'Fixture catalog failure');
    evaluate('window.__runtimeFixture.scanFailure=false; window.__runtimeFixture.catalogFailure=false; true');
    click('Retry scan');
    click('Retry catalog');
    wait(`[...document.querySelectorAll('.runtime-dialog button')].some(button=>button.textContent.trim()==='Install / Reinstall' && !button.disabled)`);
    click('Install / Reinstall');
    wait('window.__runtimeFixture.installCalls === 1 && Boolean(window.__runtimeFixture.release)');
    assert.equal(evaluate(`document.querySelector('button[aria-label="Close runtime library"]').disabled`), true);
    browser('press', 'Escape');
    assert.equal(evaluate('document.querySelectorAll("dialog[open]").length'), 2, 'Pending installation must not close the library or its parent.');
    evaluate('window.__runtimeFixture.release(); true');
    browser('wait', '--text', 'Fixture install failure');
    evaluate('window.__runtimeFixture.hold=false; window.__runtimeFixture.failInstall=false; true');
    click('Install / Reinstall');
    wait(`Boolean(document.querySelector('#onboarding-runtime option[value="managed:temurin-21"]'))`);
    wait(`!document.querySelector('button[aria-label="Close runtime library"]').disabled`);
    assert.equal(evaluate('document.querySelector("#onboarding-runtime").value'), 'auto', 'Installing must refresh choices without silently selecting a runtime.');
    click('Close runtime library');
    wait(`document.querySelector('.runtime-dialog') === null`);
    assert.equal(evaluate('document.activeElement.getAttribute("aria-label")'), 'Manage Java runtimes');
    assert.equal(values().Name, 'Keep this server');
    assert.equal(values()['JVM arguments'], '-Dlabel="partial');
    assert.equal(values()['Server arguments'], 'nogui --name "My world"');
    browser('select', '#onboarding-runtime', 'managed:temurin-21');
    click('Managed server');
    wait(`window.__runtimeFixture.managedRuntime === 'auto'`);
    assert.equal(evaluate(`document.querySelectorAll('select[aria-label=Runtime], [data-field="process.java.minimumVersion"], button[aria-label="Manage Java runtimes"]').length`), 0);
    click('Existing server JAR');
    wait(`document.querySelector('#onboarding-runtime')?.value === 'managed:temurin-21'`);
    browser('set', 'viewport', '390', '844');
    assert.equal(evaluate(`(()=>{const select=document.querySelector('#onboarding-runtime').getBoundingClientRect(),button=document.querySelector('.manage-runtimes').getBoundingClientRect();return Math.abs(select.top-button.top)<1 && button.left>=select.right && button.right<innerWidth;})()`), true, 'Manage button stays to the right of the JAR selector on narrow screens.');
    click('Manage Java runtimes');
    assert.equal(evaluate(`(()=>{const r=document.querySelector('.runtime-dialog').getBoundingClientRect();return r.left>=0 && r.right<=innerWidth && r.top>=0 && r.bottom<=innerHeight;})()`), true);
    browser('press', 'Escape');
    wait(`document.querySelector('.runtime-dialog') === null`);
    browser('set', 'viewport', '1280', '900');
    evaluate('window.fetch=window.__runtimeFixture.original; true');
    assert.equal(values()['JVM arguments'], '-Dlabel="partial');
    assert.equal(evaluate(`[...document.querySelectorAll('button')].find(b => b.textContent.trim() === 'Create Instance').disabled`), true);
    fill('JVM arguments', '-Dlabel="My server"');
    fill('Name', 'Final typed server');
    wait(`[...document.querySelectorAll('button')].some(b => b.textContent.trim() === 'Create Instance' && !b.disabled)`);
    // The intervening Managed round-trip may introduce an untouched version
    // recommendation if there was no metadata field to clear earlier. Clear
    // the final, freshly described external draft before unrelated saved edits.
    if (evaluate(`Boolean(document.querySelector('input[data-field="config.version"]'))`)) {
      browser('fill', 'input[data-field="config.version"]', '');
      wait(`[...document.querySelectorAll('button')].some(b => b.textContent.trim() === 'Create Instance' && !b.disabled)`);
    }
    for (const [width, height] of [[1280, 900], [390, 844]]) {
      browser('set', 'viewport', String(width), String(height));
      const valid = geometry();
      fill('Initial RAM', 'invalid-memory');
      wait(`document.querySelector('[data-field="process.java.initialHeap"]').getAttribute('aria-invalid') === 'true'`);
      stable(valid, geometry());
      assert.equal(evaluate('document.activeElement.dataset.field'), 'process.java.initialHeap');
      fill('Initial RAM', '2G');
      wait(`document.querySelector('.summary-copy strong').textContent === 'Ready to save'`);
      stable(valid, geometry());
    }
    browser('set', 'viewport', '1280', '900');

    evaluate(`
      window.__setup = { held: [], responses: [], hold: true, closes: 0, platform: document.querySelector('select[aria-label="Platform"]'), name: [...document.querySelectorAll('dialog label')].find(l => l.firstChild.textContent.trim() === 'Name').querySelector('input'), maximum: [...document.querySelectorAll('dialog label')].find(l => l.firstChild.textContent.trim() === 'Maximum RAM').querySelector('input') };
      const dialog = document.querySelector('dialog');
      const close = dialog.close.bind(dialog);
      dialog.close = () => { window.__setup.closes++; close(); };
      const original = window.fetch;
      window.fetch = async (url, init) => {
        const describe = String(url).includes('onboarding/describe');
        if (describe && window.__setup.hold) await new Promise(resolve => window.__setup.held.push(resolve));
        const response = await original(url, init);
        if (describe) window.__setup.responses.push(await response.clone().json());
        return response;
      };
      true;
    `);
    // The old response must differ semantically: 2G initial > 1G maximum is
    // invalid, while the subsequent 6G maximum makes the draft valid again.
    fill('Maximum RAM', '1G');
    wait('window.__setup.held.length === 1');
    assert.equal(evaluate('window.__setup.platform.isConnected'), true, 'Lookup pending must not remove dropdowns.');
    assert.equal(evaluate('document.activeElement === window.__setup.maximum'), true, 'Validation must not steal typing focus.');
    fill('Maximum RAM', '6G');
    wait('window.__setup.held.length === 2');
    assert.equal(evaluate(`[...document.querySelectorAll('button')].find(b => b.textContent.trim() === 'Create Instance').disabled`), true, 'Old valid descriptions cannot authorize a changed draft.');
    // Deliver the latest validation before the older one.
    evaluate('window.__setup.held[1](); true');
    wait(`[...document.querySelectorAll('button')].some(b => b.textContent.trim() === 'Create Instance' && !b.disabled)`);
    evaluate('window.__setup.hold = false; window.__setup.held[0](); true');
    wait('window.__setup.responses.length === 2');
    evaluate('new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve))).then(() => true)');
    assert.deepEqual(evaluate('window.__setup.responses.map(response => response.canSubmit)'), [true, false]);
    assert.equal(evaluate(`[...document.querySelectorAll('button')].find(b => b.textContent.trim() === 'Create Instance').disabled`), false, 'Completed stale invalid validation must not disable the valid current draft.');
    assert.equal(values().Name, 'Final typed server');
    assert.equal(evaluate('window.__setup.platform.isConnected && window.__setup.name.isConnected && window.__setup.closes === 0'), true);
    assert.equal(values()['JVM arguments'], '-Dlabel="My server"');
    assert.equal(values()['Server arguments'], 'nogui --name "My world"');

    click('Create Instance');
    browser('wait', '--text', 'Accept the EULA');
    const configuration = await fetch(new URL('/api/v1/instance/configuration', base)).then((response) => response.json());
    assert.equal(configuration.exists, true);
    assert.equal(configuration.identityLocked, false);
    assert.equal(configuration.definition.name, 'Final typed server');
    assert.equal(configuration.definition.config.platform, 'vanilla');
    assert.ok(!configuration.definition.config.version, 'Explicitly cleared external-version metadata must not persist as hidden data.');
    assert.equal(configuration.definition.process.java.jar, 'server.jar');
    assert.equal(configuration.definition.process.java.initialHeap, '2G');
    assert.equal(configuration.definition.process.java.maximumHeap, '6G');
    assert.deepEqual(configuration.definition.process.java.jvmArgs, ['-Dlabel=My server']);
    assert.deepEqual(configuration.definition.process.java.args, ['nogui', '--name', 'My world']);
    assert.equal(configuration.local.java.runtime, 'managed:temurin-21', 'The selected JAR runtime persists without implicit installation or launch.');
    assert.equal(configuration.definition.process.java.minimumVersion, null, 'Selecting a runtime must not fabricate a compatibility requirement.');
    const runtime = await fetch(new URL('/api/v1/instance/runtime', base)).then((response) => response.json());
    assert.equal(runtime.status, 'offline');
    assert.ok(!runtime.pid);

    click('Close quick setup');
    browser('open', new URL('/instance?action=configuration&section=launch', base).href);
    browser('wait', '--text', 'Edit execution');
    assert.equal(evaluate(`[...document.querySelectorAll('dialog label')].some(label=>label.firstChild.textContent.trim()==='Java version')`), false, 'The editor must not ask for a minimum Java version.');
    assert.equal(evaluate(`Boolean(document.querySelector('dialog select'))`), true, 'Runtime selection remains available.');
    fill('Maximum heap', '7G');
    click('Save changes');
    wait(`document.querySelectorAll('dialog[open]').length === 0`);
    const beforeRuntimeSeed = await fetch(new URL('/api/v1/instance/configuration', base)).then(response=>response.json());
    assert.equal(beforeRuntimeSeed.definition.process.java.maximumHeap, '7G');
    assert.equal(beforeRuntimeSeed.definition.process.java.minimumVersion, null);

    // A portable Instance can reference a runtime absent on this machine.
    // Seed that operator setting through the real CAS endpoint, not a UI mock:
    // editing setup must display/preserve it until explicitly changed.
    const retainedRuntime = 'system:onboarding-saved-runtime';
    const runtimeSeed = await fetch(new URL('/api/v1/instance/configuration', base), {
      method: 'PUT', headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ expectedExists: true, revision: beforeRuntimeSeed.revision, definition: { ...beforeRuntimeSeed.definition, process: { ...beforeRuntimeSeed.definition.process, java: { ...beforeRuntimeSeed.definition.process.java, minimumVersion: 17 } } }, local: { ...beforeRuntimeSeed.local, java: { runtime: retainedRuntime } } })
    });
    assert.equal(runtimeSeed.status, 200);
    browser('open', new URL('/instance?action=configuration&section=launch', base).href);
    browser('wait', '--text', 'Edit execution');
    assert.equal(evaluate(`[...document.querySelectorAll('dialog label')].some(label=>label.firstChild.textContent.trim()==='Java version')`), false);
    fill('Maximum heap', '6G');
    click('Save changes');
    wait(`document.querySelectorAll('dialog[open]').length === 0`);
    const retainedHint = await fetch(new URL('/api/v1/instance/configuration', base)).then(response=>response.json());
    assert.equal(retainedHint.definition.process.java.minimumVersion, 17, 'Removing the control must not clear existing compatibility metadata.');
    assert.equal(retainedHint.local.java.runtime, retainedRuntime);

    // Creation is not setup: reopen the saved definition, change workload,
    // and persist by revision without bootstrapping the root again.
    link('Instance');
    browser('wait', '--text', 'Launch contract');
    click('Edit Instance setup');
    wait(`(()=>{const label=[...document.querySelectorAll('dialog label')].find(l=>l.firstChild.textContent.trim()==='Name');return label?.querySelector('input')?.value === 'Final typed server';})()`);
    assert.equal(evaluate('document.querySelector("select[aria-label=Runtime]").value'), retainedRuntime, 'An absent saved runtime must not silently become Auto.');
    assert.equal(evaluate('document.querySelector("select[aria-label=Runtime]").disabled'), false);
    // Conflict recovery keeps the attempted draft until an explicit reload;
    // that complete saved snapshot must then clear obsolete raw presentation.
    fill('Server arguments', '--scratch "Unsaved session"');
    const beforeConflict = await fetch(new URL('/api/v1/instance/configuration', base)).then(response=>response.json());
    const concurrent = await fetch(new URL('/api/v1/instance/configuration', base), { method:'PUT', headers:{'Content-Type':'application/json'}, body:JSON.stringify({ expectedExists:true, revision:beforeConflict.revision, definition:{...beforeConflict.definition,name:'Concurrent saved name'}, local:beforeConflict.local }) });
    assert.equal(concurrent.status, 200);
    wait(`[...document.querySelectorAll('button')].some(b=>b.textContent.trim()==='Save Instance' && !b.disabled)`);
    click('Save Instance');
    browser('wait', '--text', 'Reload saved Instance');
    assert.equal(values()['Server arguments'], '--scratch "Unsaved session"');
    click('Reload saved Instance');
    wait(`document.querySelector('[data-field="name"]')?.value === 'Concurrent saved name'`);
    assert.equal(values()['Server arguments'], 'nogui --name "My world"');
    assert.equal(evaluate('document.querySelector("select[aria-label=Runtime]").value'), retainedRuntime);
    fill('Name', 'Final typed server');
    browser('select', 'select[aria-label="Platform"]', 'fabric');
    assert.equal(values().Name, 'Final typed server');
    assert.equal(values()['Initial RAM'], '2G');
    wait(`[...document.querySelectorAll('button')].some(b => b.textContent.trim() === 'Save Instance' && !b.disabled)`);
    click('Save Instance');
    wait(`document.querySelectorAll('dialog[open]').length === 0`);
    const platformEdit = await fetch(new URL('/api/v1/instance/configuration', base)).then(response => response.json());
    assert.equal(platformEdit.definition.config.platform, 'fabric');
    assert.equal(platformEdit.local.java.runtime, retainedRuntime, 'Saving unrelated setup edits must preserve the runtime selection.');
    assert.equal(platformEdit.definition.process.java.minimumVersion, 17, 'Existing compatibility hints must survive the new selector UI.');
    assert.equal(platformEdit.identityLocked, false);
    wait(`[...document.querySelectorAll('button')].some(b => b.textContent.trim() === 'Edit Instance setup')`);
    click('Edit Instance setup');
    wait(`(()=>{const label=[...document.querySelectorAll('dialog label')].find(l=>l.firstChild.textContent.trim()==='Name');return label?.querySelector('input')?.value === 'Final typed server';})()`);
    assert.equal(evaluate('document.querySelector("select[aria-label=Runtime]").value'), retainedRuntime, 'Reopening setup must preserve the saved runtime.');
    browser('select', 'select[aria-label="Runtime"]', 'auto');
    wait(`[...document.querySelectorAll('button')].some(b => b.textContent.trim() === 'Save Instance' && !b.disabled)`);
    click('Save Instance');
    wait(`document.querySelectorAll('dialog[open]').length === 0`);
    const runtimeEdit = await fetch(new URL('/api/v1/instance/configuration', base)).then(response => response.json());
    assert.equal(runtimeEdit.local.java.runtime, 'auto', 'Runtime changes remain saveable after creation.');
    assert.equal(runtimeEdit.definition.process.java.minimumVersion, 17, 'Changing runtime does not rewrite the retained minimum-version hint.');
    click('Edit Instance setup');
    wait(`document.querySelector('select[aria-label="Runtime"]')?.value === 'auto'`);
    click('Script');
    fill('Unix script', 'run.sh');
    assert.equal(evaluate('document.querySelectorAll("select[aria-label=Runtime]").length'), 0);
    wait(`[...document.querySelectorAll('button')].some(b => b.textContent.trim() === 'Save Instance' && !b.disabled)`);
    click('Save Instance');
    wait(`document.querySelectorAll('dialog[open]').length === 0`);
    const scriptSaved = await fetch(new URL('/api/v1/instance/configuration', base)).then(response => response.json());
    assert.equal(scriptSaved.definition.kind, 'minecraft-java');
    assert.equal(scriptSaved.definition.process.family, 'script');
    assert.equal(scriptSaved.definition.process.script.unix, 'run.sh');
    assert.equal(scriptSaved.local.java, null);
    wait(`[...document.querySelectorAll('button')].some(b => b.textContent.trim() === 'Edit Instance setup')`);
    click('Edit Instance setup');
    wait(`document.querySelector('select[aria-label="Game"]')?.value === 'minecraft-java'`);
    browser('select', 'select[aria-label="Game"]', 'generic-server');
    assert.equal(values().Name, 'Final typed server');
    click('Executable');
    assert.equal(evaluate('document.querySelector("select[aria-label=Game]").value'), 'generic-server');
    fill('Executable command or relative path', 'cat');
    fill('Server arguments', '');
    choose('Stop method', 'kill');
    wait(`[...document.querySelectorAll('button')].some(b => b.textContent.trim() === 'Save Instance' && !b.disabled)`);
    click('Save Instance');
    wait(`document.querySelectorAll('dialog[open]').length === 0`);
    const changedGame = await fetch(new URL('/api/v1/instance/configuration', base)).then(response => response.json());
    assert.equal(changedGame.definition.kind, 'generic-server');
    click('Start');
    wait(`[...document.querySelectorAll('button')].some(b => b.textContent.trim() === 'Stop' && !b.disabled)`);
    click('Stop');
    wait(`[...document.querySelectorAll('button')].some(b => b.textContent.trim() === 'Start' && !b.disabled)`);
    const used = await fetch(new URL('/api/v1/instance/configuration', base)).then(response => response.json());
    assert.equal(used.identityLocked, true);
    const rejected = await fetch(new URL('/api/v1/instance/draft', base), { method: 'PUT', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ revision: used.revision, draft: { kind: 'generic-server' } }) });
    assert.equal(rejected.status, 409);
    const changedTarget = structuredClone(used.definition);
    changedTarget.process.exec.command = 'another-server';
    const targetWrite = await fetch(new URL('/api/v1/instance/configuration', base), { method: 'PUT', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ expectedExists: true, revision: used.revision, definition: changedTarget, local: used.local }) });
    assert.equal(targetWrite.status, 409, 'The ordinary config endpoint cannot bypass the used launch identity.');
    browser('open', new URL('/instance?action=configuration&section=launch', base).href);
    browser('wait', '--text', 'Edit execution');
    assert.equal(evaluate(`[...document.querySelectorAll('dialog section')].find(section => section.querySelector('h3')?.textContent === 'Executable target').querySelector('input').readOnly`), true);
    click('Cancel');
    browser('open', new URL('/settings', base).href);
    browser('wait', '--text', 'Managed Java directory');
    fill('Managed Java directory', 'java-library-test');
    click('Runtime library');
    wait(`document.querySelector('.runtime-dialog[open]') !== null`);
    wait(`!document.querySelector('.runtime-dialog').textContent.includes('Scanning local Java runtimes')`);
    browser('press', 'Escape');
    wait(`document.querySelector('.runtime-dialog') === null`);
    assert.equal(evaluate(`document.querySelector('input[placeholder=".rootlet/java"]').value`), 'java-library-test', 'The shared library must preserve Settings directory edits too.');
    assert.equal(evaluate('document.activeElement.textContent.trim()'), 'Runtime library');
    click('Save');
    wait(`document.querySelector('.settings-message.success') !== null`);
    const settings = await fetch(new URL('/api/v1/settings', base)).then(response=>response.json());
    assert.equal(settings.java.managedDirectory, 'java-library-test');
    // A Settings request completed after navigation must not clear the shared
    // dirty guard belonging to the newly opened Instance editor.
    evaluate(`window.__lateSettings={original:window.fetch,held:0,returned:false,prompts:0};window.fetch=async(url,init)=>{const state=window.__lateSettings;if(new URL(String(url),location.href).pathname==='/api/v1/settings' && !init?.method){state.held++;await new Promise(resolve=>state.release=resolve);const response=await state.original(url,init);state.returned=true;return response;}return state.original(url,init);};true`);
    link('Instance');
    browser('wait', '--text', 'Launch contract');
    link('Settings');
    wait('window.__lateSettings.held === 1');
    link('Instance');
    browser('wait', '--text', 'Launch contract');
    browser('click', '.execution-card button.edit');
    browser('wait', '--text', 'Edit execution');
    browser('fill', 'dialog textarea', '--keep-unsaved');
    wait(`!document.querySelector('dialog button[type="submit"]').disabled`);
    evaluate('window.confirm=()=>{window.__lateSettings.prompts++;return false;};window.__lateSettings.release();true');
    wait('window.__lateSettings.returned');
    evaluate('new Promise(resolve=>requestAnimationFrame(()=>requestAnimationFrame(resolve))).then(()=>true)');
    // The native editor modal makes background links inert to pointer input;
    // request normal SvelteKit link navigation programmatically to test its guard.
    evaluate(`document.querySelector('a[href="/settings"]').click();true`);
    wait('window.__lateSettings.prompts === 1');
    assert.equal(evaluate('window.__lateSettings.prompts'), 1);
    assert.equal(evaluate('location.pathname'), '/instance');
    assert.equal(evaluate('document.querySelector("dialog textarea").value'), '--keep-unsaved');
    evaluate('window.fetch=window.__lateSettings.original;window.confirm=()=>true;true');
    click('Cancel');
  } catch (error) {
    error.message += `\nBrowser at failure:\n${browser('snapshot', '-i').snapshot}`;
    throw error;
  } finally {
    browser('close');
  }
});

const managedBase = process.env.ROOTLET_MANAGED_URL || (ownedBinary ? await ownedOnboardingServer(ownedBinary) : undefined);
test('new Managed recommendations become ready without filling required fields and respect deliberate edits', { skip: !managedBase, timeout: 120_000 }, async () => {
  const url = new URL(managedBase);
  assert.ok(['127.0.0.1', 'localhost', '[::1]'].includes(url.hostname));
  const initial = await fetch(new URL('/api/v1/instance/configuration', managedBase)).then(response => response.json());
  assert.equal(initial.state, 'absent', 'Use a separate local uninitialized throwaway root.');
  const session = `rootlet-managed-defaults-${process.pid}`;
  const browser = (...args) => {
    const result = JSON.parse(execFileSync('agent-browser', ['--session', session, '--json', ...args], { encoding: 'utf8', timeout: 35_000 }));
    assert.equal(result.success, true, result.error);
    return result.data;
  };
  const evaluate = source => browser('eval', '-b', Buffer.from(source).toString('base64')).result;
  const wait = source => browser('wait', '--fn', source);
  const click = name => {
    const snapshot = browser('snapshot', '-i');
    const entry = Object.entries(snapshot.refs).find(([, item]) => item.role === 'button' && (item.name === name || item.name.startsWith(`${name} `)));
    assert.ok(entry, `Missing ${name}\n${snapshot.snapshot}`);
    browser('click', `@${entry[0]}`);
  };
  const ready = `[...document.querySelectorAll('button')].some(button => button.textContent.trim() === 'Create Instance' && !button.disabled)`;
  try {
    browser(...(process.env.ROOTLET_BROWSER_ARGS ? ['--args', process.env.ROOTLET_BROWSER_ARGS] : []), 'open', managedBase);
    browser('wait', '--text', 'Initialize this Instance?');
    click('Initialize Instance');
    browser('select', 'select[aria-label="Game"]', 'minecraft-java');
    click('Managed server');
    wait(ready);
    const defaults = evaluate(`Object.fromEntries([...document.querySelectorAll('dialog [data-field]')].map(input => [input.dataset.field, input.value]))`);
    assert.equal(defaults.name, 'Minecraft Server');
    assert.equal(defaults['config.platform'], 'vanilla');
    assert.ok(defaults['config.version']);
    assert.equal(defaults['process.java.initialHeap'], '1G');
    assert.equal(defaults['process.java.maximumHeap'], '4G');
    assert.equal(defaults['process.java.args'], 'nogui');
    assert.equal(defaults.runtimeId, undefined, 'Create does not ask for a Java runtime.');
    assert.equal(evaluate(`document.querySelectorAll('[data-field="process.java.minimumVersion"], button[aria-label="Manage Java runtimes"]').length`), 0);
    assert.equal(evaluate(`performance.getEntriesByType('resource').filter(entry=>entry.name.includes('/api/v1/java/inventory')).length`), 0, 'Managed owns Java without a creation-time inventory scan.');
    assert.equal(evaluate(`document.querySelector('dialog').textContent.includes('Use provider-suggested arguments')`), false);
    // An untouched recommendation follows a deliberate platform dependency
    // change; an explicitly cleared loader is remembered for that platform.
    browser('select', '[data-field="config.platform"]', 'fabric');
    wait(ready);
    assert.ok(evaluate(`document.querySelector('[data-field="config.platformVersion"]').value`));
    browser('select', '[data-field="config.platformVersion"]', '');
    wait(`Boolean(document.querySelector('#onboarding-error-config-platformVersion')?.textContent.trim())`);
    browser('select', '[data-field="config.platform"]', 'neoforge');
    wait(ready);
    assert.ok(evaluate(`document.querySelector('[data-field="config.platformVersion"]').value`));
    browser('select', '[data-field="config.platform"]', 'fabric');
    wait(`Boolean(document.querySelector('#onboarding-error-config-platformVersion')?.textContent.trim())`);
    assert.equal(evaluate(`document.querySelector('[data-field="config.platformVersion"]').value`), '');
    browser('select', '[data-field="config.platform"]', 'vanilla');
    wait(ready);
    const beforeSave = await fetch(new URL('/api/v1/instance/configuration', managedBase)).then(response => response.json());
    assert.equal(beforeSave.exists, false, 'Recommendations must not implicitly create or run setup.');
    browser('fill', '[data-field="name"]', '');
    browser('fill', '[data-field="process.java.args"]', '');
    wait(ready);
    assert.equal(evaluate('document.querySelector("[data-field=name]").value'), '');
    assert.equal(evaluate(`document.querySelector('[data-field="process.java.args"]').value`), '');
    browser('fill', '[data-field="name"]', 'My managed override');
    wait(ready);
    assert.equal(evaluate(`document.querySelector('[data-field="config.version"]').value`), defaults['config.version']);
    click('Create Instance');
    browser('wait', '--text', 'Accept the EULA');
    const saved = await fetch(new URL('/api/v1/instance/configuration', managedBase)).then(response => response.json());
    assert.equal(saved.definition.name, 'My managed override');
    assert.equal(saved.definition.config.version, defaults['config.version']);
    assert.equal(saved.definition.process.java.initialHeap, '1G');
    assert.equal(saved.definition.process.java.maximumHeap, '4G');
    assert.deepEqual(saved.definition.process.java.args, []);
    assert.equal(saved.local.java.runtime, 'auto');
    assert.equal(saved.identityLocked, false);
    click('Close quick setup');
    browser('open', new URL('/instance?action=configuration&section=launch', managedBase).href);
    browser('wait', '--text', 'Edit execution');
    assert.equal(evaluate(`[...document.querySelectorAll('dialog label')].some(label=>label.firstChild.textContent.trim()==='Java version')`), false, 'Managed editing must not ask for a minimum Java version either.');
    assert.equal(evaluate(`document.querySelector('dialog select').value`), 'auto');
    click('Cancel');
    const runtime = await fetch(new URL('/api/v1/instance/runtime', managedBase)).then(response => response.json());
    assert.equal(runtime.status, 'offline');
    assert.ok(!runtime.pid);
  } catch (error) {
    error.message += `\n${browser('snapshot', '-i').snapshot}`;
    throw error;
  } finally { browser('close'); }
});
