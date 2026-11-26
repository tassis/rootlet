<script lang="ts">
  import { afterNavigate, goto } from '$app/navigation';
  import { page } from '$app/state';
  import { onDestroy } from 'svelte';
  import { AlertTriangle, Box, Cpu, Download, FileInput, Pencil, RefreshCw, Save, Settings2, X } from '@lucide/svelte';
  import InstanceManifestDialog from '#components/InstanceManifestDialog.svelte';
  import { formatArguments, parseArguments } from '#lib/arguments.js';
  import {
    getInstanceConfiguration,
    getJavaInventory,
    saveInstanceConfiguration,
    type BootstrapConfirmation,
    type InstanceConfigurationDocument,
    type JavaRuntimeDescriptor
  } from '#lib/api/rootlet.ts';
  import type { Instance, InstanceDefinition, InstanceLocalState, ServerStatus } from '#lib/rootlet.ts';
  import { minecraftIdentity } from '#lib/providers/minecraft.ts';

  type EditorSection = 'identity' | 'launch';

  let { serverStatus, instance, onDirtyChange, onSaved }: {
    serverStatus: ServerStatus;
    instance: Instance;
    onDirtyChange: (dirty: boolean) => void;
    onSaved: (confirmation?: BootstrapConfirmation) => Promise<void> | void;
  } = $props();

  let document = $state.raw<InstanceConfigurationDocument>();
  let definition = $state<InstanceDefinition>();
  let local = $state<InstanceLocalState>();
  let loading = $state(true);
  let saving = $state(false);
  let error = $state('');
  let baseline = $state('');
  let argsText = $state('');
  let jvmArgsText = $state('');
  let runtimes = $state.raw<JavaRuntimeDescriptor[]>([]);
  let runtimeScanning = $state(false);

  const action = $derived(page.url.searchParams.get('action'));
  const requestedSection = $derived.by<EditorSection | undefined>(() => {
    if (action !== 'configuration') return undefined;
    const section = page.url.searchParams.get('section');
    return section === 'identity' ? 'identity' : 'launch';
  });
  const dialogMode = $derived(action === 'export' && document?.state === 'valid' ? 'export' : action === 'import' && !document?.exists ? 'import' : undefined);
  const dirty = $derived(Boolean(definition && local && baseline && snapshot() !== baseline));
  const managed = $derived(definition?.setup.mode === 'managed');
  const gameConfig = $derived(minecraftIdentity(definition));
  const runtimePolicy = $derived(local?.java?.runtime ?? 'auto');
  const editorTitle = $derived(requestedSection === 'identity' ? 'Edit Instance name' : 'Edit execution');
  const externallyChanged = $derived(Boolean(document?.revision && instance.configuration.revision && document.revision !== instance.configuration.revision));
  const javaVersionError = $derived.by(() => {
    if (!definition || managed || definition.process.family !== 'java' || definition.process.java.mode !== 'jar') return '';
    return definition.process.java.minimumVersion && definition.process.java.minimumVersion > 0 ? '' : 'Enter the Java major required by this server JAR.';
  });

  onDestroy(() => onDirtyChange(false));
  afterNavigate(({ from, to }) => {
    if (from?.url.searchParams.get('action') === 'configuration' && to?.url.searchParams.get('action') !== 'configuration' && document) {
      applyDocument(document);
    }
  });
  void load();

  function parsedArguments(value: string) {
    try {
      return { args: parseArguments(value), error: '' };
    } catch (cause) {
      return { args: undefined, error: cause instanceof Error ? cause.message : 'Arguments could not be parsed.' };
    }
  }

  function processArgs(value: InstanceDefinition) {
    if (value.process.family === 'java') return value.process.java.args;
    if (value.process.family === 'script') return value.process.script.args;
    return value.process.exec.args;
  }

  function setProcessArgs(value: InstanceDefinition, args: string[]) {
    if (value.process.family === 'java') value.process.java.args = args;
    else if (value.process.family === 'script') value.process.script.args = args;
    else value.process.exec.args = args;
  }

  function snapshot() {
    if (!definition || !local) return '';
    const value = structuredClone($state.snapshot(definition));
    const args = parsedArguments(argsText);
    const jvmArgs = parsedArguments(jvmArgsText);
    if (args.args) setProcessArgs(value, args.args);
    if (value.process.family === 'java' && jvmArgs.args) value.process.java.jvmArgs = jvmArgs.args;
    return JSON.stringify({ definition: value, local: $state.snapshot(local), invalidArgs: args.error || null, invalidJvmArgs: value.process.family === 'java' ? jvmArgs.error || null : null });
  }

  function applyDocument(configuration: InstanceConfigurationDocument) {
    document = configuration;
    if (configuration.definition && configuration.local) {
      definition = structuredClone(configuration.definition);
      local = structuredClone(configuration.local);
      argsText = formatArguments(processArgs(definition));
      jvmArgsText = definition.process.family === 'java' ? formatArguments(definition.process.java.jvmArgs) : '';
      baseline = snapshot();
    } else {
      definition = undefined;
      local = undefined;
      baseline = '';
    }
    onDirtyChange(false);
  }

  function reportDirty() {
    queueMicrotask(() => onDirtyChange(snapshot() !== baseline));
  }

  async function load() {
    loading = true;
    error = '';
    try {
      const [configuration, inventory] = await Promise.all([getInstanceConfiguration(), getJavaInventory().catch(() => ({ runtimes: [] }))]);
      runtimes = inventory.runtimes;
      applyDocument(configuration);
    } catch (cause) {
      error = cause instanceof Error ? cause.message : 'Unable to load instance configuration';
    } finally {
      loading = false;
    }
  }

  async function refreshJavaRuntimes() {
    if (runtimeScanning) return;
    runtimeScanning = true;
    error = '';
    try {
      runtimes = (await getJavaInventory()).runtimes;
      await onSaved();
    } catch (cause) {
      error = cause instanceof Error ? cause.message : 'Unable to refresh installed Java runtimes';
    } finally {
      runtimeScanning = false;
    }
  }

  function updateJava(field: 'minimumVersion' | 'initialHeap' | 'maximumHeap' | 'jar' | 'unixArgsFile' | 'windowsArgsFile', value: string | number | null) {
    const java = definition?.process.family === 'java' ? definition.process.java : undefined;
    if (!java) return;
    if (field === 'minimumVersion') java.minimumVersion = typeof value === 'number' ? value : null;
    else java[field] = typeof value === 'string' && value ? value : null;
  }

  function changeStop(method: 'stdin' | 'terminate' | 'kill') {
    if (!definition) return;
    definition.process.stop = method === 'stdin' ? { method, command: 'stop', timeoutSeconds: 30 } : method === 'terminate' ? { method, command: null, timeoutSeconds: 30 } : { method, command: null, timeoutSeconds: null };
  }

  function quoteArgument(value: string) {
    return /\s|["']/.test(value) ? JSON.stringify(value) : value;
  }

  function commandPreview() {
    if (!definition) return 'Unavailable';
    const args = parsedArguments(argsText).args ?? processArgs(definition);
    if (definition.process.family === 'java') {
      const java = definition.process.java;
      const jvmArgs = parsedArguments(jvmArgsText).args ?? java.jvmArgs;
      const memoryArgs = [java.initialHeap ? `-Xms${java.initialHeap}` : '', java.maximumHeap ? `-Xmx${java.maximumHeap}` : ''].filter(Boolean);
      const target = managed ? '<managed server.jar>' : java.mode === 'jar' ? (java.jar ?? '<server.jar>') : '<managed argument file>';
      const launch = java.mode === 'jar' || managed ? ['-jar', target] : ['@<argument-file>'];
      return ['java', ...jvmArgs, ...memoryArgs, ...launch, ...args].map(quoteArgument).join(' ');
    }
    if (definition.process.family === 'script') return ['<platform script>', ...args].map(quoteArgument).join(' ');
    return [definition.process.exec.command, ...args].map(quoteArgument).join(' ');
  }

  async function save() {
    if (!definition || !local || !document?.revision || serverStatus !== 'offline' || saving) return;
    const args = parsedArguments(argsText);
    const jvmArgs = parsedArguments(jvmArgsText);
    if (!args.args || (definition.process.family === 'java' && !jvmArgs.args)) {
      error = `Fix the command-line arguments before saving. ${args.error || jvmArgs.error}`;
      return;
    }
    if (javaVersionError) {
      error = javaVersionError;
      return;
    }
    setProcessArgs(definition, args.args);
    if (definition.process.family === 'java') definition.process.java.jvmArgs = jvmArgs.args!;
    saving = true;
    error = '';
    try {
      applyDocument(await saveInstanceConfiguration({ expectedExists: true, revision: document.revision, definition, local }));
      await onSaved();
      closeEditor(false);
    } catch (cause) {
      error = cause instanceof Error ? cause.message : 'Unable to save configuration';
    } finally {
      saving = false;
    }
  }

  function attachDialog(node: HTMLDialogElement) {
    node.showModal();
    if (managed) {
      const javaVersionInput = Array.from(node.querySelectorAll('label'))
        .find((label) => label.firstChild?.textContent?.trim() === 'Java version')
        ?.querySelector('input');
      if (javaVersionInput) {
        javaVersionInput.readOnly = true;
        javaVersionInput.setAttribute('aria-readonly', 'true');
        javaVersionInput.title = 'Managed setup owns the required Java version.';
      }
    }
    return () => node.close();
  }

  function openAction(next: 'import' | 'export') { void goto(`/instance?action=${next}`); }
  function openEditor(section: EditorSection) {
    if (document) applyDocument(document);
    void goto(`/instance?action=configuration&section=${section}`);
  }
  function closeEditor(confirmDiscard = true) {
    if (confirmDiscard && dirty && !window.confirm('Discard unsaved Instance changes?')) return;
    if (document) applyDocument(document);
    void goto('/instance', { replaceState: true });
  }
  function closeManifestDialog() { void goto('/instance', { replaceState: true }); }
  function reloadExternalConfiguration() {
    if (dirty && !window.confirm('Discard this draft and load the externally changed configuration?')) return;
    void load();
  }
  async function manifestSaved(confirmation?: BootstrapConfirmation) {
    if (confirmation) applyDocument(confirmation.configuration);
    else await load();
    await onSaved(confirmation);
  }
</script>

<div class="instance-view">
  <header class="instance-head">
    <div class="instance-head-copy">
      <div class="instance-kicker"><Settings2 size={14} /> INSTANCE SETTINGS</div>
      <h2>Launch contract</h2>
      <p>{loading ? 'Loading configuration' : document?.state === 'error' || error ? 'Configuration needs attention' : dirty ? 'Unsaved changes' : 'Changes are saved'}</p>
    </div>
    <div class="instance-actions">{#if document?.state === 'valid'}<button type="button" onclick={() => openAction('export')}><Download size={14} /> Export</button>{/if}</div>
  </header>

  <section class="instance-scroll">
    {#if error}<div class="message error" role="alert"><AlertTriangle size={16} /> {error}<button type="button" onclick={load}>Reload</button></div>{/if}
    {#if externallyChanged}<div class="message" role="status"><AlertTriangle size={16} /> Configuration changed outside this editor. Your draft is preserved.<button type="button" onclick={reloadExternalConfiguration}>Reload latest</button></div>{/if}

    {#if loading}
      <div class="state"><RefreshCw size={19} /> Loading local configuration</div>
    {:else if document?.state === 'error'}
      <div class="recovery"><AlertTriangle size={24} /><div><h2>Local configuration cannot be parsed</h2><p>Repair or remove this file manually. Rootlet will not fall back to instance.toml.</p><code>{document.configurationPath}</code></div>{#each document.diagnostics as diagnostic, index (`${diagnostic.code}:${diagnostic.path}:${index}`)}<div class="diagnostic"><strong>{diagnostic.path || diagnostic.code}</strong><span>{diagnostic.message}</span></div>{/each}</div>
    {:else if !definition || !local}
      <div class="setup"><FileInput size={24} /><div><h2>Initialize this Instance</h2><p>Create local authority before configuring launch behavior.</p></div><button type="button" class="primary" disabled={serverStatus !== 'offline'} onclick={() => openAction('import')}>Initialize</button></div>
    {:else}
      <div class="overview-grid">
        <article class="overview-card identity-card">
          <div class="card-heading"><div class="card-icon"><Box size={19} /></div><div><span>IDENTITY</span><h2>{definition.name ?? 'Unnamed Instance'}</h2></div><button type="button" class="edit" disabled={serverStatus !== 'offline'} onclick={() => openEditor('identity')}><Pencil size={13} /> Edit</button></div>
          <div class="summary-grid"><div><span>Kind</span><strong>{definition.kind}</strong></div><div><span>Setup</span><strong>{definition.setup.mode}</strong></div>{#if gameConfig}<div><span>Game</span><strong>Minecraft{managed && typeof gameConfig.version === 'string' ? ` ${gameConfig.version}` : ''}</strong></div><div><span>Platform</span><strong>{typeof gameConfig.platform === 'string' ? gameConfig.platform : 'Unknown'}</strong></div>{/if}</div>
        </article>

        <article class="overview-card execution-card">
          <div class="card-heading"><div class="card-icon"><Cpu size={19} /></div><div><span>LAUNCH & SHUTDOWN</span><h2>Execution</h2></div><div class="card-actions"><button type="button" class="edit" disabled={serverStatus !== 'offline'} onclick={() => openEditor('launch')}><Pencil size={13} /> Edit</button></div></div>
          <section class="contract-block">
            <div class="contract-block-heading"><span>Launch</span><strong>{definition.process.family === 'java' ? runtimePolicy : definition.process.family}</strong></div>
            <div class="summary-grid"><div><span>Runtime</span><strong>{definition.process.family === 'java' ? runtimePolicy : definition.process.family}</strong></div>{#if definition.process.family === 'java'}<div><span>Java version</span><strong>{definition.process.java.minimumVersion ? `Java ${definition.process.java.minimumVersion}` : instance.launch.javaVersion ? `Java ${instance.launch.javaVersion}` : 'Resolved by provider'}</strong></div>{/if}</div>
            {#each instance.launch.warnings as warning (warning)}<div class="launch-warning"><AlertTriangle size={14} /><span>{warning}</span></div>{/each}
            <code class="command">{commandPreview()}</code>
          </section>
          <section class="contract-block shutdown-block">
            <div class="contract-block-heading"><span>Shutdown</span><strong>{definition.process.stop.method}</strong></div>
            <div class="summary-grid"><div><span>Method</span><strong>{definition.process.stop.method}</strong></div><div><span>Timeout</span><strong>{definition.process.stop.timeoutSeconds ? `${definition.process.stop.timeoutSeconds}s` : 'Immediate'}</strong></div>{#if definition.process.stop.command}<div class="wide"><span>Command</span><strong>{definition.process.stop.command}</strong></div>{/if}</div>
          </section>
        </article>
      </div>
    {/if}
  </section>
</div>

{#if requestedSection && definition && local}
  <dialog class={['editor-dialog', { 'identity-dialog': requestedSection === 'identity' }]} {@attach attachDialog} aria-labelledby="instance-editor-title" oncancel={(event) => { event.preventDefault(); closeEditor(); }}>
    <div class="dialog-shell">
      <header class="dialog-header"><div class="card-icon"><Settings2 size={19} /></div><div><span>INSTANCE CONFIGURATION</span><h2 id="instance-editor-title">{editorTitle}</h2></div><button type="button" class="close" aria-label="Close editor" disabled={saving} onclick={() => closeEditor()}><X size={17} /></button></header>
      <form oninput={reportDirty} onchange={reportDirty} onsubmit={(event) => { event.preventDefault(); void save(); }}>
        <div class="dialog-body">
          {#if serverStatus !== 'offline'}<div class="message"><AlertTriangle size={16} /> Configuration is read-only while the server is {serverStatus}.</div>{/if}
          {#if error}<div class="message error" role="alert"><AlertTriangle size={16} /> {error}</div>{/if}
          {#if externallyChanged}<div class="message" role="status"><AlertTriangle size={16} /> Configuration changed outside this editor. Your draft is preserved.<button type="button" onclick={reloadExternalConfiguration}>Reload latest</button></div>{/if}
          <fieldset disabled={serverStatus !== 'offline'}>
            {#if requestedSection === 'identity'}
              <label>Display name<input value={definition.name ?? ''} oninput={(event) => definition!.name = event.currentTarget.value || null} /></label>
            {:else}
              <section class="command-review"><span>COMMAND SHAPE</span><code>{commandPreview()}</code><p>{managed ? 'Rootlet owns the generated server target. Review the command shape and tune only the runtime and arguments.' : 'The final command is resolved from this local configuration.'}</p></section>
              {#each instance.launch.warnings as warning (warning)}<div class="launch-warning"><AlertTriangle size={14} /><span>{warning}</span></div>{/each}
              <section class="editor-card"><h3>Server arguments</h3><label>Arguments<textarea rows="3" bind:value={argsText} placeholder='nogui --name "My server"'></textarea><small>Separate arguments with spaces. Wrap values containing spaces in quotes.</small></label></section>
              {#if definition.process.family === 'java'}
                <section class="editor-card"><div class="editor-card-heading"><h3>Java environment</h3><button type="button" disabled={runtimeScanning} onclick={refreshJavaRuntimes}><span class:spin={runtimeScanning}><RefreshCw size={13} /></span> {runtimeScanning ? 'Scanning' : 'Refresh'}</button></div><div class="form-grid"><label>Local runtime<select bind:value={local!.java!.runtime}><option value="auto">Match declared Java version</option>{#if local!.java!.runtime !== 'auto' && !runtimes.some((runtime) => runtime.id === local!.java!.runtime)}<option value={local!.java!.runtime}>Selected runtime · unavailable</option>{/if}{#each runtimes as runtime (runtime.id)}<option value={runtime.id} disabled={!runtime.valid}>{runtime.displayName}{runtime.valid ? ` · Java ${runtime.major ?? '?'}` : ' · unavailable'}</option>{/each}</select></label><label>Java version<input type="number" min="1" required={!managed && definition.process.java.mode === 'jar'} value={definition.process.java.minimumVersion ?? ''} placeholder={managed ? 'Resolved by provider' : '21'} oninput={(event) => updateJava('minimumVersion', event.currentTarget.valueAsNumber || null)} />{#if javaVersionError}<small class="field-error">{javaVersionError}</small>{/if}</label><label>Initial heap<input value={definition.process.java.initialHeap ?? ''} placeholder="1G" oninput={(event) => updateJava('initialHeap', event.currentTarget.value)} /></label><label>Maximum heap<input value={definition.process.java.maximumHeap ?? ''} placeholder="4G" oninput={(event) => updateJava('maximumHeap', event.currentTarget.value)} /></label>{#if !managed && definition.process.java.mode === 'jar'}<label class="wide">Server JAR<input value={definition.process.java.jar ?? ''} oninput={(event) => updateJava('jar', event.currentTarget.value)} /></label>{/if}<label class="wide">JVM arguments<textarea rows="3" bind:value={jvmArgsText} placeholder='-XX:+UseG1GC -Dlabel="My server"'></textarea><small>These values are passed directly to Java before the memory and server arguments.</small></label></div></section>
              {:else if definition.process.family === 'script'}<section class="editor-card"><h3>Script targets</h3><div class="form-grid"><label>Unix script<input bind:value={definition.process.script.unix} /></label><label>Windows script<input bind:value={definition.process.script.windows} /></label></div></section>
              {:else}<section class="editor-card"><h3>Executable target</h3><label>Command<input bind:value={definition.process.exec.command} /></label></section>
              {/if}
              <section class="editor-card"><h3>Stop policy</h3><div class="form-grid"><label>Method<select value={definition.process.stop.method} onchange={(event) => changeStop(event.currentTarget.value as 'stdin' | 'terminate' | 'kill')}><option value="stdin">stdin command</option><option value="terminate">Terminate</option><option value="kill">Kill</option></select></label>{#if definition.process.stop.method === 'stdin'}<label>Command<input bind:value={definition.process.stop.command} /></label>{/if}{#if definition.process.stop.method !== 'kill'}<label>Timeout seconds<input type="number" min="1" bind:value={definition.process.stop.timeoutSeconds} /></label>{/if}</div></section>
            {/if}
          </fieldset>
        </div>
        <footer><button type="button" disabled={saving} onclick={() => closeEditor()}>Cancel</button><button type="submit" class="primary" disabled={!dirty || saving || externallyChanged || Boolean(javaVersionError) || serverStatus !== 'offline'}><Save size={15} /> {saving ? 'Saving…' : 'Save changes'}</button></footer>
      </form>
    </div>
  </dialog>
{/if}

{#if dialogMode}<InstanceManifestDialog mode={dialogMode} {serverStatus} detectedManifest={instance.initialization.manifestExists} onClose={closeManifestDialog} onSaved={manifestSaved} />{/if}

<style>
  .instance-view { flex: 1; min-height: 0; display: flex; flex-direction: column; background: #15181b; }
  .instance-head { min-height: 76px; padding: 12px 16px 12px 20px; display: grid; grid-template-columns: minmax(0, 1fr) auto; align-items: center; gap: 16px; border-bottom: 1px solid var(--line); background: rgba(255, 255, 255, .012); }
  .instance-head-copy { min-width: 0; } .instance-kicker { display: flex; align-items: center; gap: 7px; color: var(--accent); font: 700 9px ui-monospace, monospace; letter-spacing: .08em; } .instance-head h2 { margin: 3px 0; color: var(--paper); font-size: 15px; font-weight: 660; letter-spacing: -.01em; } .instance-head p { margin: 0; overflow: hidden; color: var(--subtle); font-size: 9px; text-overflow: ellipsis; white-space: nowrap; }
  .instance-actions { display: flex; align-items: center; gap: 8px; } .instance-actions button { height: 36px; padding: 0 13px; }
  .instance-scroll { flex: 1; min-height: 0; display: grid; align-content: start; gap: 16px; padding: 18px 20px 28px; overflow-y: auto; scrollbar-color: #42484f #15181b; }
  .dialog-header span { display: flex; align-items: center; gap: 6px; color: var(--accent); font-size: .66rem; font-weight: 800; letter-spacing: .12em; }
  button { display: inline-flex; align-items: center; justify-content: center; gap: 7px; padding: 8px 11px; border: 1px solid var(--line); border-radius: 8px; background: var(--surface-raised); color: var(--text); cursor: pointer; font-weight: 700; } button.primary { border-color: transparent; background: var(--accent); color: #18232d; } button:disabled { opacity: .42; cursor: not-allowed; }
  .message, .state { display: flex; align-items: center; gap: 9px; padding: 12px; border: 1px solid var(--line); border-radius: 10px; background: var(--surface-raised); color: var(--muted); } .message.error { color: var(--danger); } .message button { margin-left: auto; padding: 5px 8px; } .state { min-height: 180px; justify-content: center; }
  .recovery, .setup { display: grid; gap: 16px; padding: 20px; border: 1px solid var(--line); border-radius: 12px; background: var(--surface-raised); } .recovery { color: var(--danger); } .setup { justify-items: start; } h2, h3, p { margin: 0; } .recovery p, .setup p { margin-top: 4px; color: var(--muted); font-size: .8rem; } code { color: var(--accent); }
  .diagnostic { display: grid; gap: 3px; padding: 10px; border-radius: 8px; background: #c9827014; font-size: .76rem; } .diagnostic span { color: var(--text); }
  .overview-grid { display: grid; gap: 12px; }
  .overview-card { display: grid; align-content: start; gap: 14px; min-width: 0; padding: 17px; border: 1px solid var(--line); border-radius: 12px; background: var(--surface-raised); }
  .card-heading { display: grid; grid-template-columns: auto 1fr auto; gap: 11px; align-items: center; } .card-icon { display: grid; place-items: center; width: 38px; height: 38px; border-radius: 10px; color: var(--accent); background: #88a9c614; } .card-heading span { color: var(--muted); font-size: .62rem; font-weight: 800; letter-spacing: .11em; } .card-heading h2 { margin-top: 3px; font-size: .92rem; } .edit { padding: 6px 8px; font-size: .69rem; }
  .card-actions, .editor-card-heading { display: flex; align-items: center; justify-content: space-between; gap: 7px; } .card-actions button, .editor-card-heading button { padding: 6px 8px; font-size: .69rem; } .spin { display: inline-flex; animation: spin .9s linear infinite; } @keyframes spin { to { transform: rotate(360deg); } }
  .summary-grid { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 1px; overflow: hidden; border: 1px solid var(--line); border-radius: 8px; background: var(--line); } .summary-grid > div { display: grid; gap: 4px; min-width: 0; padding: 10px; background: var(--surface-soft); } .summary-grid span { color: var(--muted); font-size: .61rem; letter-spacing: .06em; text-transform: uppercase; } .summary-grid strong { overflow: hidden; font-size: .72rem; text-overflow: ellipsis; white-space: nowrap; } .summary-grid .wide { grid-column: 1 / -1; }
  .execution-card { gap: 0; } .execution-card > .card-heading { padding-bottom: 14px; } .contract-block { display: grid; gap: 10px; padding-top: 14px; border-top: 1px solid var(--line); } .shutdown-block { margin-top: 14px; } .contract-block-heading { display: flex; align-items: center; justify-content: space-between; gap: 12px; } .contract-block-heading span { color: var(--muted); font-size: .64rem; font-weight: 800; letter-spacing: .09em; text-transform: uppercase; } .contract-block-heading strong { font-size: .72rem; text-transform: capitalize; }
  .launch-warning { display: flex; align-items: flex-start; gap: 8px; padding: 9px 10px; border: 1px solid #d7a84b45; border-radius: 8px; background: #d7a84b10; color: #d7a84b; font-size: .7rem; line-height: 1.45; }
  .field-error { color: var(--danger); font-size: .68rem; line-height: 1.4; }
  .command { display: block; padding: 10px; overflow: hidden; border-radius: 8px; background: #080b0f; color: #a8b8c7; font: .69rem/1.55 ui-monospace, SFMono-Regular, Menlo, monospace; text-overflow: ellipsis; white-space: nowrap; }
  .editor-dialog { width: min(820px, calc(100vw - 28px)); max-height: calc(100vh - 32px); padding: 0; border: 1px solid var(--line-strong); border-radius: 15px; background: var(--surface); color: var(--text); box-shadow: 0 24px 90px #000c; } .editor-dialog::backdrop { background: #06080ddd; backdrop-filter: blur(6px); }
  .identity-dialog { width: min(460px, calc(100vw - 28px)); }
  .dialog-shell { display: grid; max-height: calc(100vh - 34px); } .dialog-header { display: grid; grid-template-columns: auto 1fr auto; gap: 12px; align-items: center; padding: 18px 20px; border-bottom: 1px solid var(--line); } .dialog-header h2 { margin-top: 3px; font-size: 1.05rem; } .close { align-self: start; padding: 5px; border: 0; background: transparent; color: var(--muted); }
  form { min-height: 0; display: grid; grid-template-rows: minmax(0, 1fr) auto; } .dialog-body { min-height: 0; display: grid; align-content: start; gap: 12px; padding: 18px 20px; overflow-y: auto; } fieldset { min-width: 0; display: grid; gap: 12px; margin: 0; padding: 0; border: 0; } fieldset:disabled { opacity: .66; }
  .editor-card, .command-review { display: grid; gap: 12px; padding: 15px; border: 1px solid var(--line); border-radius: 10px; background: var(--surface-raised); } .editor-card h3 { font-size: .76rem; letter-spacing: .07em; text-transform: uppercase; } .command-review span { color: var(--accent); font-size: .63rem; font-weight: 800; letter-spacing: .1em; } .command-review code { padding: 10px; overflow-wrap: anywhere; border-radius: 7px; background: #080b0f; font-size: .72rem; line-height: 1.55; } .command-review p { color: var(--muted); font-size: .72rem; line-height: 1.5; }
  .form-grid { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 11px; } .form-grid .wide { grid-column: 1 / -1; }
  label { display: grid; gap: 6px; color: var(--muted); font-size: .72rem; font-weight: 700; } label small { color: var(--subtle); font-weight: 500; line-height: 1.45; }
  input, select, textarea { width: 100%; box-sizing: border-box; padding: 9px 10px; border: 1px solid var(--line); border-radius: 8px; background: var(--surface-soft); color: var(--text); font: inherit; } textarea { resize: vertical; font-family: ui-monospace, monospace; line-height: 1.45; } input:focus, select:focus, textarea:focus { outline: 1px solid var(--accent); border-color: var(--accent); }
  footer { display: flex; justify-content: flex-end; gap: 8px; padding: 14px 20px; border-top: 1px solid var(--line); }
  @media (max-width: 760px) { .instance-head { min-height: 72px; padding: 10px 12px; gap: 9px; } .instance-kicker { font-size: 7px; } .instance-head h2 { font-size: 13px; } .instance-actions button { height: 34px; padding: 0 9px; font-size: 10px; } .instance-scroll { padding: 14px 12px 22px; } .overview-grid { grid-template-columns: 1fr; } .form-grid { grid-template-columns: 1fr; } .form-grid .wide { grid-column: auto; } .card-heading { grid-template-columns: auto 1fr; } .card-actions { grid-column: 1 / -1; justify-content: flex-end; } }
  @media (max-width: 520px) { .card-heading { grid-template-columns: auto 1fr; } .card-heading .edit { grid-column: 1 / -1; justify-self: start; } .summary-grid { grid-template-columns: 1fr; } .summary-grid .wide { grid-column: auto; } .dialog-header, .dialog-body { padding-left: 15px; padding-right: 15px; } footer { padding: 12px 15px; } }
</style>
