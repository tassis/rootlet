// @ts-nocheck
// Opt-in isolated real import/review/create flows. The test owns every root and
// process it starts; no existing URL, user root, Java install or server launch.
// ROOTLET_IMPORT_BINARY=/tmp/opencode/rootlet-import-review \
// ROOTLET_BROWSER_ARGS=--no-sandbox node --test test/import-browser.test.js
import assert from 'node:assert/strict';
import { execFileSync, spawn } from 'node:child_process';
import { mkdtemp, readFile, writeFile, access } from 'node:fs/promises';
import { once } from 'node:events';
import test from 'node:test';

const binary = process.env.ROOTLET_IMPORT_BINARY;
const rootDeclaration = `schema_version=1
name="Imported root pack"
kind="minecraft-java"
[setup]
mode="hook"
unix="setup.sh"
windows="setup.cmd"
args=["--label", "Original pack"]
timeout_seconds=120
[minecraft-java]
platform="forge"
[process.java]
mode="argfile"
minimum_version=17
initial_heap="2G"
maximum_heap="6G"
unix_args_file="libraries/unix_args.txt"
windows_args_file="libraries/win_args.txt"
jvm_args=["-Dlabel=Imported pack"]
args=["nogui", "--label", "Imported world"]
`;
const uploadDeclaration = `schema_version=1
kind="minecraft-java"
[setup]
mode="managed"
[minecraft-java]
platform="vanilla"
version="1.20.1"
[process.java]
minimum_version=17
jvm_args=[]
args=[]
`;

for (const source of ['root', 'upload']) {
  test(`${source} import fills an editable Create Instance without early adoption or changed source bytes`, { skip: !binary, timeout: 120_000 }, async () => {
    assert.ok(binary.startsWith('/tmp/opencode/'), 'Use a test binary under /tmp/opencode.');
    const root = await mkdtemp('/tmp/opencode/rootlet-import-');
    const session = `rootlet-import-${source}-${process.pid}`;
    const browser = (...args) => {
      const result = JSON.parse(execFileSync('agent-browser', ['--session', session, '--json', ...args], { encoding: 'utf8', timeout: 35_000 }));
      assert.equal(result.success, true, result.error);
      return result.data;
    };
    const evaluate = code => browser('eval', '-b', Buffer.from(code).toString('base64')).result;
    const wait = code => browser('wait', '--fn', code);
    const click = name => {
      const snapshot = browser('snapshot', '-i');
      const entry = Object.entries(snapshot.refs).find(([, item]) => item.role === 'button' && item.name === name);
      assert.ok(entry, `Missing ${name}\n${snapshot.snapshot}`);
      browser('click', `@${entry[0]}`);
    };
    const value = key => evaluate(`document.querySelector('[data-field="${key}"]')?.value`);
    const fill = (key, text) => browser('fill', `[data-field="${key}"]`, text);
    const file = `${root}/${source === 'root' ? 'instance.toml' : 'uploaded.toml'}`;
    const content = source === 'root' ? rootDeclaration : uploadDeclaration;
    await writeFile(file, content);
    for (const name of ['setup.sh', 'setup.cmd']) await writeFile(`${root}/${name}`, 'must never execute\n');
    const child = spawn(binary, ['--root', root, '--listen', '127.0.0.1:0'], { stdio: ['ignore', 'pipe', 'pipe'] });
    let base;
    let browserOpened = false;
    try {
      base = await new Promise((resolve, reject) => {
        let output = '';
        const timer = setTimeout(() => reject(new Error(`Rootlet startup timed out: ${output}`)), 15_000);
        child.once('error', error => { clearTimeout(timer); reject(error); });
        child.once('exit', code => { clearTimeout(timer); reject(new Error(`Rootlet exited ${code}: ${output}`)); });
        child.stdout.on('data', chunk => {
          output += chunk;
          const match = output.match(/Open (http:\/\/127\.0\.0\.1:\d+)/);
          if (match) { clearTimeout(timer); resolve(match[1]); }
        });
        child.stderr.on('data', chunk => { output += chunk; });
      });
      const configuration = () => fetch(`${base}/api/v1/instance/configuration`).then(response => response.json());
      assert.equal((await configuration()).state, 'absent');
      browser(...(process.env.ROOTLET_BROWSER_ARGS ? ['--args', process.env.ROOTLET_BROWSER_ARGS] : []), 'open', source === 'upload' ? `${base}/instance?action=import` : base);
      browserOpened = true;
      if (source === 'root') {
        browser('wait', '--text', 'Existing Instance detected');
        click('Set up another way');
        browser('select', 'select[aria-label="Game"]', 'minecraft-java');
        click('Existing server JAR');
        wait(`Boolean(document.querySelector('[data-field="process.java.jvmArgs"]'))`);
        fill('name', 'Discarded local presentation');
        fill('process.java.maximumHeap', '9G');
        fill('process.java.jvmArgs', '-Dold="unfinished');
        click('Back to detected file');
        click('Import instance.toml');
      } else {
        browser('wait', '--text', 'Import instance.toml');
        assert.equal(evaluate('document.querySelectorAll("dialog[open]").length'), 1, 'Import must not be covered by a competing initialization prompt.');
        browser('fill', 'textarea', 'invalid TOML [');
        click('Continue to Create Instance');
        wait(`Boolean(document.querySelector('dialog [role="alert"]'))`);
        assert.equal((await configuration()).state, 'absent');
        browser('upload', 'input[type=file]', file);
        wait(`document.querySelector('textarea').value.includes('1.20.1')`);
        click('Continue to Create Instance');
      }
      browser('wait', '--text', 'Create this Instance');
      wait(`document.querySelector('.summary-copy strong')?.textContent === 'Ready to save'`);
      assert.equal((await configuration()).state, 'absent', 'Import is a draft, not authority.');
      if (source === 'root') {
        assert.equal(value('name'), 'Imported root pack');
        assert.equal(value('process.java.unixArgsFile'), 'libraries/unix_args.txt');
        assert.equal(value('process.java.windowsArgsFile'), 'libraries/win_args.txt');
        assert.equal(value('setup.hook.unix'), 'setup.sh');
        assert.equal(value('setup.hook.timeoutSeconds'), '120');
        assert.equal(value('process.java.initialHeap'), '2G');
        assert.equal(value('process.java.maximumHeap'), '6G');
        assert.equal(value('process.java.jvmArgs').includes('unfinished'), false, 'Imported snapshot clears old raw argv and its parser error.');
        click('Later');
        assert.equal((await configuration()).state, 'absent', 'Cancelling imported review must not create authority.');
        click('Review Instance definition');
        browser('wait', '--text', 'Existing Instance detected');
        click('Import instance.toml');
        wait(`document.querySelector('.summary-copy strong')?.textContent === 'Ready to save'`);
        fill('name', 'Reviewed root pack');
        fill('process.java.maximumHeap', '8G');
        fill('setup.hook.args', '--label "Reviewed pack"');
        fill('setup.hook.timeoutSeconds', '90');
      } else {
        assert.equal(value('name'), '', 'Imported unnamed definitions must not receive a suggested name.');
        assert.equal(value('config.version'), '1.20.1');
        assert.equal(value('process.java.initialHeap'), '');
        assert.equal(value('process.java.maximumHeap'), '');
        assert.equal(value('process.java.args'), '', 'Imported empty args must not become nogui.');
        fill('name', 'Reviewed upload');
        fill('process.java.maximumHeap', '2G');
        fill('process.java.args', 'nogui --name "My imported world"');
        assert.equal(value('process.java.initialHeap'), '');
      }
      wait(`document.querySelector('.summary-copy strong')?.textContent === 'Ready to save'`);
      // Lose the successful Create response, not the request: recovery must read
      // the exact saved imported draft and must never repeat bootstrap.
      evaluate(`window.__importCreateCalls=0;const original=window.fetch;window.fetch=async(url,init)=>{if(String(url).includes('/api/v1/instance/bootstrap')){window.__importCreateCalls++;const response=await original(url,init);if(response.ok)throw new TypeError('Simulated lost import Create response');return response;}return original(url,init);};true`);
      click('Create Instance');
      browser('wait', '--text', 'Accept the EULA');
      assert.equal(evaluate('window.__importCreateCalls'), 1, 'Recovery must not resubmit an imported Create.');
      const saved = await configuration();
      assert.equal(saved.identityLocked, false);
      assert.equal(saved.definition.process.java.minimumVersion, 17);
      assert.equal(saved.local.java.runtime, 'auto');
      if (source === 'root') {
        assert.equal(saved.definition.name, 'Reviewed root pack');
        assert.equal(saved.definition.setup.mode, 'hook');
        assert.deepEqual(saved.definition.setup.hook.args, ['--label', 'Reviewed pack']);
        assert.equal(saved.definition.setup.hook.timeoutSeconds, 90);
        assert.equal(saved.definition.process.java.mode, 'argfile');
        assert.equal(saved.definition.process.java.unixArgsFile, 'libraries/unix_args.txt');
        assert.equal(saved.definition.process.java.maximumHeap, '8G');
        assert.deepEqual(saved.definition.process.java.jvmArgs, ['-Dlabel=Imported pack']);
      } else {
        assert.equal(saved.definition.name, 'Reviewed upload');
        assert.equal(saved.definition.config.version, '1.20.1');
        assert.equal(saved.definition.process.java.initialHeap, null);
        assert.deepEqual(saved.definition.process.java.args, ['nogui', '--name', 'My imported world']);
        await assert.rejects(access(`${root}/instance.toml`));
      }
      assert.equal(await readFile(file, 'utf8'), content, 'The reviewed source must not be rewritten.');
      const runtime = await fetch(`${base}/api/v1/instance/runtime`).then(response => response.json());
      assert.equal(runtime.status, 'offline');
      assert.ok(!runtime.pid);
      const repeated = await fetch(`${base}/api/v1/onboarding/import`, { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ source: 'upload', content }) });
      assert.equal(repeated.status, 409);
    } finally {
      if (browserOpened) browser('close');
      if (child.exitCode === null) {
        const exited = once(child, 'exit');
        child.kill('SIGINT');
        await exited;
      }
    }
  });
}
