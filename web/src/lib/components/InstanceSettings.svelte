<script lang="ts">
  import { getContext, onDestroy, onMount } from 'svelte';
  import {
    AlertTriangle,
    Box,
    Check,
    Cpu,
    FileCode2,
    MemoryStick,
    RefreshCw,
    RotateCcw,
    Save,
    TerminalSquare
  } from '@lucide/svelte';
  import {
    getJavaInventory,
    getInstanceSettings,
    saveInstanceSettings,
    type InstanceSettingsDocument,
    type InstanceSettingsUpdate,
    type JavaInventory,
    type JavaRuntimeDescriptor
  } from '#lib/api/rootlet.ts';
  import { serverContextKey, type ServerContext } from '#lib/rootlet.ts';

  let {
    onDirtyChange = () => {},
    onSaved = () => {}
  }: {
    onDirtyChange?: (dirty: boolean) => void;
    onSaved?: () => void;
  } = $props();

  const { instance, runtime } = getContext<ServerContext>(serverContextKey);

  let settings = $state<InstanceSettingsDocument>();
  let driver = $state('minecraft-java');
  let launchType = $state<'jar' | 'argfile'>('jar');
  let javaRuntime = $state('auto');
  let legacyJava = $state('');
  let javaVersion = $state<number>();
  let jar = $state('server.jar');
  let unixArgsFile = $state('');
  let windowsArgsFile = $state('');
  let initialMemory = $state('');
  let maximumMemory = $state('');
  let jvmArgs = $state('');
  let serverArgs = $state('');
  let command = $state('');
  let customArgs = $state('');
  let workingDirectory = $state('.');
  let stopCommand = $state('stop');
  let originalSnapshot = $state('');
  let loadedFor = $state('');
  let loading = $state(false);
  let saving = $state(false);
  let error = $state('');
  let loadFailed = $state(false);
  let notice = $state('');
  let javaInventory = $state<JavaInventory>();
  let inventoryLoading = $state(true);
  let inventoryError = $state('');

  let dirty = $derived(settings !== undefined && (!$instance.manifest.exists || settingsSnapshot() !== originalSnapshot));
  let locked = $derived($runtime.status !== 'offline' || settings?.editable === false);
  let resolvedRuntime = $derived($instance.launch.java ?? $instance.launch.target ?? 'Unavailable');
  let resolvedSelection = $derived(`${$instance.launch.javaRuntime || 'Legacy'} · ${$instance.launch.javaSource || 'unknown source'}`);
  let resolvedJava = $derived(`${$instance.launch.javaVendor || 'Unknown vendor'} · ${$instance.launch.javaRuntimeVersion || `major ${$instance.launch.javaVersion ?? '?'}`}`);
  let resolvedMethod = $derived($instance.launch.type ?? 'Unresolved');
  let resolvedMemory = $derived(`${$instance.launch.initialMemory ?? '--'} / ${$instance.launch.maximumMemory ?? '--'}`);
  let resolvedTarget = $derived($instance.launch.target ?? 'Unavailable');
  let resolvedCommand = $derived($instance.launch.resolvedCommand.length > 0
    ? JSON.stringify($instance.launch.resolvedCommand)
    : ($instance.launch.error ?? 'Launch command has not been resolved.'));

  $effect(() => onDirtyChange(dirty));
  $effect(() => {
    const key = $instance.root;
    if (!key || key === 'Connecting...' || key === loadedFor || loading) return;
    loadedFor = key;
    void loadSettings();
  });

  onMount(() => void loadJavaInventory());
  onDestroy(() => onDirtyChange(false));

  async function loadSettings() {
    loading = true;
    error = '';
    loadFailed = false;
    try {
      applySettings(await getInstanceSettings());
    } catch (cause) {
      error = cause instanceof Error ? cause.message : 'Unable to load instance settings';
      loadFailed = true;
    } finally {
      loading = false;
    }
  }

  function retrySettings() {
    if (loading) return;
    void loadSettings();
  }

  async function loadJavaInventory() {
    inventoryLoading = true;
    inventoryError = '';
    try {
      javaInventory = await getJavaInventory();
    } catch (cause) {
      inventoryError = cause instanceof Error ? cause.message : 'Unable to scan Java runtimes';
    } finally {
      inventoryLoading = false;
    }
  }

  function applySettings(response: InstanceSettingsDocument) {
    settings = response;
    driver = response.driver || 'minecraft-java';
    const minecraft = response.minecraft;
    launchType = minecraft?.type ?? 'jar';
    legacyJava = minecraft?.java ?? '';
    javaRuntime = legacyJava && !minecraft?.javaRuntime ? '__legacy__' : (minecraft?.javaRuntime ?? 'auto');
    javaVersion = minecraft?.javaVersion && minecraft.javaVersion > 0 ? minecraft.javaVersion : undefined;
    jar = minecraft?.jar ?? 'server.jar';
    unixArgsFile = minecraft?.unixArgsFile ?? '';
    windowsArgsFile = minecraft?.windowsArgsFile ?? '';
    initialMemory = minecraft?.initialMemory ?? '1G';
    maximumMemory = minecraft?.maximumMemory ?? '2G';
    jvmArgs = (minecraft?.jvmArgs ?? []).join('\n');
    serverArgs = (minecraft?.serverArgs ?? (minecraft ? [] : ['nogui'])).join('\n');
    command = response.custom?.command ?? '';
    customArgs = (response.custom?.args ?? []).join('\n');
    workingDirectory = response.custom?.workingDirectory ?? '.';
    stopCommand = response.custom?.stopCommand ?? 'stop';
    originalSnapshot = settingsSnapshot();
  }

  function resetChanges() {
    if (settings) applySettings(settings);
    error = '';
    notice = '';
  }

  function lines(value: string) {
    return value.split('\n').map((line) => line.trim()).filter(Boolean);
  }

  function currentUpdate(revision: string): InstanceSettingsUpdate | undefined {
    if (driver === 'minecraft-java') {
      return {
        driver,
        revision,
        minecraft: {
          type: launchType,
          java: javaRuntime === '__legacy__' ? legacyJava : undefined,
          javaRuntime: javaRuntime === '__legacy__' ? undefined : javaRuntime,
          javaVersion,
          jar: launchType === 'jar' ? jar.trim() : undefined,
          unixArgsFile: launchType === 'argfile' ? unixArgsFile.trim() : undefined,
          windowsArgsFile: launchType === 'argfile' ? windowsArgsFile.trim() : undefined,
          initialMemory: initialMemory.trim(),
          maximumMemory: maximumMemory.trim(),
          jvmArgs: lines(jvmArgs),
          serverArgs: lines(serverArgs)
        }
      };
    }
    if (driver === 'custom') {
      return {
        driver,
        revision,
        custom: {
          command: command.trim(),
          args: lines(customArgs),
          workingDirectory: workingDirectory.trim(),
          stopCommand: stopCommand.trim()
        }
      };
    }
  }

  function settingsSnapshot() {
    return JSON.stringify(currentUpdate(''));
  }

  function runtimes(source: JavaRuntimeDescriptor['source']) {
    return (javaInventory?.runtimes ?? []).filter((runtime) => runtime.source === source);
  }

  function selectedRuntimeIsMissing() {
    if (javaRuntime === 'auto' || javaRuntime === '__legacy__') return false;
    return !(javaInventory?.runtimes ?? []).some((runtime) => runtime.id === javaRuntime);
  }

  function runtimeOptionLabel(runtime: JavaRuntimeDescriptor) {
    const version = runtime.version ? ` · ${runtime.version}` : runtime.major ? ` · Java ${runtime.major}` : '';
    const architecture = runtime.architecture ? ` · ${runtime.architecture}` : '';
    const invalid = runtime.valid ? '' : ' · invalid';
    return `${runtime.displayName}${version}${architecture}${invalid}`;
  }

  async function saveSettings() {
    if (!settings || !dirty || saving || locked) return;
    const update = currentUpdate(settings.revision);
    if (!update) {
      error = 'The selected driver is not editable.';
      return;
    }
    saving = true;
    error = '';
    notice = '';
    try {
      applySettings(await saveInstanceSettings(update));
      await onSaved();
      notice = 'Launch configuration saved to rootlet.toml.';
    } catch (cause) {
      error = cause instanceof Error ? cause.message : 'Unable to save instance settings';
    } finally {
      saving = false;
    }
  }

</script>

<div class="instance-view">
  <header class="instance-toolbar">
    <div class="instance-toolbar-copy">
      <span><FileCode2 size={13} /> INSTANCE SETTINGS · ROOTLET.TOML</span>
      <strong>Launch configuration</strong>
      <small>
        {#if loading}
          Loading settings
        {:else if settings?.editable === false}
          Selected driver is read-only
        {:else if locked}
          Stop the instance to make changes
        {:else if dirty}
          Unsaved changes
        {:else}
          Changes are saved
        {/if}
      </small>
    </div>
    <div class="instance-toolbar-actions">
      <button type="button" class="secondary" disabled={!dirty || saving || locked} onclick={resetChanges}><RotateCcw size={14} /> Reset</button>
      <button type="button" class="primary" disabled={!dirty || saving || locked} onclick={saveSettings}>
        {#if saving}<RefreshCw size={14} class="spin" /> Saving{:else}<Save size={14} /> Save{/if}
      </button>
    </div>
  </header>

  {#if error || notice}
    <div class="instance-alerts">
      {#if error}<div class="instance-message error"><AlertTriangle size={16} /><span>{error}</span>{#if loadFailed}<button type="button" onclick={retrySettings}>Retry</button>{/if}</div>{/if}
      {#if notice}<div class="instance-message success"><Check size={16} /><span>{notice}</span></div>{/if}
    </div>
  {/if}

  <div class="instance-scroll">
    {#if $instance.manifest.exists}
      <section class="launch-section">
        <div class="section-heading"><div><h3>Resolved launch</h3></div><small>{$instance.driver.label ?? $instance.driver.id ?? 'Unknown driver'}</small></div>
        <div class="launch-grid">
          <article class="launch-summary">
            <div class="summary-row"><span><Cpu size={15} /> Runtime</span><strong title={resolvedRuntime}>{resolvedRuntime}</strong></div>
            {#if $instance.launch.javaRuntime || $instance.launch.javaSource}
              <div class="summary-row"><span><Box size={15} /> Selection</span><strong title={resolvedSelection}>{resolvedSelection}</strong></div>
            {/if}
            {#if $instance.launch.javaRuntimeVersion || $instance.launch.javaVendor}
              <div class="summary-row"><span><FileCode2 size={15} /> Java</span><strong title={resolvedJava}>{resolvedJava}</strong></div>
            {/if}
            <div class="summary-row"><span><FileCode2 size={15} /> Method</span><strong title={resolvedMethod}>{resolvedMethod}</strong></div>
            <div class="summary-row"><span><MemoryStick size={15} /> Memory</span><strong title={resolvedMemory}>{resolvedMemory}</strong></div>
            <div class="summary-row"><span><TerminalSquare size={15} /> Target</span><strong title={resolvedTarget}>{resolvedTarget}</strong></div>
          </article>
          <article class="command-preview">
            <div><TerminalSquare size={14} /><span>FINAL ARGV</span></div>
            <code title={resolvedCommand}>{resolvedCommand}</code>
          </article>
        </div>
      </section>
    {/if}

    <section class="override-section">
      {#if loading}
        <div class="settings-loading"><RefreshCw size={18} class="spin" /> Loading launch settings</div>
      {:else if settings}
        <div class="driver-row">
          <label>
            <span>Driver</span>
            <select bind:value={driver} disabled={locked}>
              <option value="minecraft-java">Minecraft: Java Edition</option>
              <option value="custom">Custom process</option>
              {#if driver !== 'minecraft-java' && driver !== 'custom'}<option value={driver}>{driver}</option>{/if}
            </select>
            <small>The driver determines how Rootlet validates, launches, and stops this instance.</small>
          </label>
        </div>

        {#if driver === 'minecraft-java'}
          <div class="editor-groups">
            <section class="editor-group">
              <div class="group-heading"><strong>Runtime</strong><span>Java process</span></div>
              <div class="field-grid runtime-grid">
                <label>
                  <span>Launch method</span>
                  <select bind:value={launchType} disabled={locked}>
                    <option value="jar">Executable JAR</option>
                    <option value="argfile">Loader argument files</option>
                  </select>
                </label>
                <label class="runtime-selector">
                  <span>Java runtime</span>
                  <div class="select-action">
                    <select bind:value={javaRuntime} disabled={locked || inventoryLoading}>
                      <option value="auto">Auto · managed first, then system</option>
                      {#if javaRuntime === '__legacy__'}
                        <option value="__legacy__">Legacy executable · {legacyJava}</option>
                      {/if}
                      {#if selectedRuntimeIsMissing()}
                        <option value={javaRuntime}>Unavailable saved runtime · {javaRuntime}</option>
                      {/if}
                      {#if runtimes('managed').length > 0}
                        <optgroup label="Managed runtimes">
                          {#each runtimes('managed') as candidate (candidate.id)}
                            <option value={candidate.id} disabled={!candidate.valid && candidate.id !== javaRuntime}>{runtimeOptionLabel(candidate)}</option>
                          {/each}
                        </optgroup>
                      {/if}
                      {#if runtimes('system').length > 0}
                        <optgroup label="System runtimes">
                          {#each runtimes('system') as candidate (candidate.id)}
                            <option value={candidate.id} disabled={!candidate.valid && candidate.id !== javaRuntime}>{runtimeOptionLabel(candidate)}</option>
                          {/each}
                        </optgroup>
                      {/if}
                    </select>
                    <button type="button" disabled={inventoryLoading || saving} onclick={loadJavaInventory} aria-label="Scan Java runtimes" title="Scan Java runtimes">
                      <RefreshCw size={14} class={inventoryLoading ? 'spin' : ''} />
                    </button>
                  </div>
                  {#if javaRuntime === '__legacy__'}
                    <small>This manifest uses the read-only legacy executable <code>{legacyJava}</code>. It remains unchanged until you select Auto or a discovered runtime.</small>
                  {:else if selectedRuntimeIsMissing()}
                    <small>The saved runtime ID is not currently discovered. It will remain saved unless you deliberately choose another option.</small>
                  {:else}
                    <small>Auto prefers a compatible managed runtime, then searches machine Java locations.</small>
                  {/if}
                  {#if inventoryError}
                    <div class="inventory-warning"><AlertTriangle size={12} /><span>{inventoryError}. Other instance edits remain available.</span></div>
                  {/if}
                </label>
                <label>
                  <span>Required Java version</span>
                  <input bind:value={javaVersion} disabled={locked} type="number" min="1" step="1" placeholder="21" />
                  <small>Optional minimum major. Auto and explicit selections must provide this version or newer.</small>
                </label>
              </div>
            </section>

            <section class="editor-group">
              <div class="group-heading"><strong>Target</strong><span>{launchType === 'jar' ? 'Server artifact' : 'Loader artifacts'}</span></div>
              <div class="field-grid target-grid">
                {#if launchType === 'jar'}
                  <label class="span-two">
                    <span>Server JAR</span>
                    <input bind:value={jar} disabled={locked} placeholder="server.jar" />
                    <small>Path relative to the managed root.</small>
                  </label>
                {:else}
                  <label>
                    <span>Unix argument file</span>
                    <input bind:value={unixArgsFile} disabled={locked} placeholder="libraries/loader/unix_args.txt" />
                  </label>
                  <label>
                    <span>Windows argument file</span>
                    <input bind:value={windowsArgsFile} disabled={locked} placeholder="libraries/loader/win_args.txt" />
                  </label>
                {/if}
              </div>
            </section>

            <section class="editor-group">
              <div class="group-heading"><strong>Memory</strong><span>JVM heap allocation</span></div>
              <div class="field-grid memory-grid">
                <label>
                  <span>Initial memory</span>
                  <input bind:value={initialMemory} disabled={locked} placeholder="1G" />
                </label>
                <label>
                  <span>Maximum memory</span>
                  <input bind:value={maximumMemory} disabled={locked} placeholder="2G" />
                </label>
              </div>
            </section>

            <section class="editor-group">
              <div class="group-heading"><strong>Arguments</strong><span>One value per line</span></div>
              <div class="field-grid arguments-grid">
                <label class="argument-field">
                  <span>JVM arguments</span>
                  <textarea bind:value={jvmArgs} disabled={locked} placeholder="-XX:+UseG1GC"></textarea>
                  <small>Applied before the launch target.</small>
                </label>
                <label class="argument-field">
                  <span>Server arguments</span>
                  <textarea bind:value={serverArgs} disabled={locked} placeholder="nogui"></textarea>
                  <small>Applied after the launch target.</small>
                </label>
              </div>
            </section>
          </div>
        {:else if driver === 'custom'}
          <div class="editor-groups">
            <section class="editor-group">
              <div class="group-heading"><strong>Process</strong><span>Direct execution</span></div>
              <div class="field-grid process-grid">
                <label class="span-two">
                  <span>Command</span>
                  <input bind:value={command} disabled={locked} placeholder="bin/server" />
                  <small>Executable name or path. Rootlet invokes it directly without a shell.</small>
                </label>
                <label>
                  <span>Working directory</span>
                  <input bind:value={workingDirectory} disabled={locked} placeholder="." />
                  <small>Relative to the managed root.</small>
                </label>
                <label>
                  <span>Stop command</span>
                  <input bind:value={stopCommand} disabled={locked} placeholder="stop" />
                  <small>Line written to process stdin.</small>
                </label>
              </div>
            </section>
            <section class="editor-group">
              <div class="group-heading"><strong>Arguments</strong><span>One value per line</span></div>
              <div class="field-grid">
                <label class="argument-field">
                  <span>Process arguments</span>
                  <textarea bind:value={customArgs} disabled={locked} placeholder="--config&#10;config/server.toml"></textarea>
                  <small>Values are passed directly and are not shell-expanded.</small>
                </label>
              </div>
            </section>
          </div>
        {:else}
          <div class="unsupported-driver">The <code>{driver}</code> driver is not editable in this Rootlet version.</div>
        {/if}

      {/if}
    </section>

  </div>
</div>

<style>
  .instance-view { flex: 1; min-height: 0; display: flex; flex-direction: column; background: #15181b; }
  .instance-toolbar { min-height: 76px; padding: 12px 16px 12px 20px; display: grid; grid-template-columns: minmax(0, 1fr) auto; align-items: center; gap: 16px; border-bottom: 1px solid var(--line); background: rgba(255, 255, 255, 0.012); }
  .instance-toolbar-copy { min-width: 0; display: flex; flex-direction: column; gap: 3px; }
  .instance-toolbar-copy > span { display: flex; align-items: center; gap: 6px; color: var(--accent); font: 700 8px ui-monospace, monospace; letter-spacing: 0.07em; }
  .instance-toolbar-copy > strong { color: var(--paper); font-size: 15px; font-weight: 660; }
  .instance-toolbar-copy > small { overflow: hidden; color: var(--subtle); font-size: 9px; text-overflow: ellipsis; white-space: nowrap; }
  .instance-toolbar-actions { display: flex; align-items: center; gap: 8px; }
  .instance-toolbar-actions button { height: 36px; padding: 0 13px; display: flex; align-items: center; justify-content: center; gap: 7px; border: 1px solid var(--line-bright); border-radius: 7px; color: #b7bec6; background: #252a2f; cursor: pointer; font-size: 11px; font-weight: 680; white-space: nowrap; }
  .instance-toolbar-actions button.primary { color: #18232d; border-color: transparent; background: var(--accent); }
  .instance-toolbar-actions button:disabled { opacity: 0.38; cursor: not-allowed; }
  .instance-alerts { padding: 12px 20px 0; }
  .instance-scroll { flex: 1; min-height: 0; padding: 18px 20px 28px; overflow-y: auto; scrollbar-color: #42484f #15181b; }
  .instance-message { padding: 10px 12px; display: flex; align-items: center; gap: 9px; border: 1px solid; border-radius: 7px; font-size: 11px; }
  .instance-message + .instance-message { margin-top: 8px; }
  .instance-message.error { color: #e0aa9b; border-color: rgba(201, 130, 112, 0.3); background: rgba(125, 70, 57, 0.12); }
  .instance-message.success { color: #b3d49a; border-color: rgba(139, 174, 106, 0.28); background: rgba(83, 117, 60, 0.12); }
  .instance-message button { margin-left: auto; padding: 4px 8px; border: 1px solid currentColor; border-radius: 5px; color: inherit; background: transparent; cursor: pointer; font: 650 9px ui-monospace, monospace; }
  .section-heading { margin-bottom: 10px; display: flex; align-items: center; justify-content: space-between; gap: 14px; }
  .section-heading > div { display: flex; align-items: center; gap: 9px; }
  .section-heading h3 { margin: 0; color: #cfd5db; font-size: 13px; font-weight: 680; letter-spacing: 0.02em; }
  .section-heading small { color: var(--subtle); font: 600 10px ui-monospace, monospace; }
  .launch-section + .override-section { margin-top: 22px; }
  .launch-grid { display: grid; grid-template-columns: minmax(220px, 0.75fr) minmax(0, 1.25fr); gap: 9px; }
  .launch-summary, .command-preview { padding: 13px; border: 1px solid var(--line); border-radius: 8px; background: #1b1f23; }
  .summary-row { min-height: 31px; display: flex; align-items: center; justify-content: space-between; gap: 14px; border-bottom: 1px solid rgba(255, 255, 255, 0.035); }
  .summary-row:last-child { border-bottom: 0; }
  .summary-row span { display: flex; align-items: center; gap: 7px; color: #7f8992; font-size: 10px; }
  .summary-row strong { overflow: hidden; color: #cbd2d8; font: 600 10px ui-monospace, monospace; text-overflow: ellipsis; white-space: nowrap; }
  .command-preview > div { margin-bottom: 10px; display: flex; align-items: center; gap: 7px; color: #7b8791; font: 700 9px ui-monospace, monospace; letter-spacing: 0.08em; }
  .command-preview code { display: block; max-height: 92px; padding: 11px; overflow: auto; border-radius: 6px; color: #b7c8d5; background: #101215; font: 10px/1.55 ui-monospace, monospace; white-space: pre-wrap; word-break: break-all; }
  .driver-row { margin-bottom: 9px; display: grid; grid-template-columns: minmax(0, 1fr); }
  .driver-row label { min-width: 0; padding: 13px; display: flex; flex-direction: column; gap: 8px; border: 1px solid var(--line); border-radius: 8px; background: #1b1f23; }
  .driver-row label { border-color: rgba(136, 169, 198, 0.28); background: linear-gradient(115deg, rgba(77, 111, 139, 0.12), #1b1f23 65%); }
  .driver-row label > span, .field-grid label > span { color: #d5dbe0; font-size: 11px; font-weight: 660; }
  .editor-groups { display: flex; flex-direction: column; gap: 10px; }
  .editor-group { overflow: hidden; border: 1px solid var(--line); border-radius: 8px; background: #1b1f23; }
  .group-heading { min-height: 38px; padding: 9px 12px; display: flex; align-items: baseline; justify-content: space-between; gap: 12px; border-bottom: 1px solid var(--line); background: rgba(255, 255, 255, 0.014); }
  .group-heading strong { color: #cfd6dc; font-size: 11px; font-weight: 690; letter-spacing: 0.015em; }
  .group-heading span { color: #69737c; font: 600 9px ui-monospace, monospace; }
  .field-grid { padding: 13px; display: grid; gap: 14px 12px; }
  .field-grid label { min-width: 0; display: flex; flex-direction: column; gap: 8px; }
  .runtime-grid { grid-template-columns: repeat(3, minmax(0, 1fr)); }
  .target-grid, .memory-grid, .arguments-grid, .process-grid { grid-template-columns: repeat(2, minmax(0, 1fr)); }
  .span-two { grid-column: span 2; }
  .driver-row select, .field-grid input, .field-grid select, .field-grid textarea { width: 100%; padding: 0 11px; border: 1px solid var(--line-bright); border-radius: 6px; outline: 0; color: #e0e5e9; background: #15181b; font: 11px ui-monospace, monospace; }
  .driver-row select, .field-grid input, .field-grid select { height: 38px; }
  .select-action { display: grid; grid-template-columns: minmax(0, 1fr) 38px; gap: 6px; }
  .select-action button { display: grid; place-items: center; border: 1px solid var(--line-bright); border-radius: 6px; color: #9eabb5; background: #22272b; cursor: pointer; }
  .select-action button:hover:not(:disabled) { color: #cbd4db; border-color: rgba(136, 169, 198, 0.45); }
  .select-action button:disabled { opacity: 0.42; cursor: not-allowed; }
  .field-grid textarea { min-height: 96px; padding-block: 10px; resize: vertical; line-height: 1.55; }
  .driver-row select:focus, .field-grid input:focus, .field-grid select:focus, .field-grid textarea:focus { border-color: rgba(136, 169, 198, 0.55); }
  .driver-row select:disabled, .field-grid :is(input, select, textarea):disabled { opacity: 0.48; }
  .driver-row small, .field-grid small { color: #818b94; font-size: 10px; line-height: 1.5; }
  .field-grid code { color: #a6b3be; }
  .inventory-warning { padding: 7px 8px; display: flex; align-items: flex-start; gap: 6px; border: 1px solid rgba(201, 130, 112, 0.24); border-radius: 5px; color: #c89485; background: rgba(125, 70, 57, 0.09); font-size: 9px; line-height: 1.45; }
  .inventory-warning :global(svg) { flex: 0 0 auto; margin-top: 1px; }
  .unsupported-driver { padding: 16px; border: 1px solid rgba(201, 130, 112, 0.25); border-radius: 8px; color: #c89383; background: rgba(125, 70, 57, 0.1); font-size: 11px; }
  .settings-loading { min-height: 80px; display: flex; align-items: center; justify-content: center; gap: 8px; color: var(--muted); font-size: 11px; }
  .instance-view :global(.spin) { animation: spin 0.8s linear infinite; }
  @keyframes spin { to { transform: rotate(360deg); } }

  @media (max-width: 760px) {
    .instance-toolbar { min-height: 72px; padding: 10px 12px; gap: 9px; }
    .instance-toolbar-copy > span { font-size: 7px; }
    .instance-toolbar-copy > strong { font-size: 13px; }
    .instance-toolbar-actions { gap: 6px; }
    .instance-toolbar-actions button { height: 34px; padding: 0 9px; font-size: 10px; }
    .instance-alerts { padding: 10px 12px 0; }
    .instance-scroll { padding: 14px 12px 22px; }
    .launch-grid, .driver-row, .runtime-grid, .target-grid, .arguments-grid, .process-grid { grid-template-columns: 1fr; }
    .span-two { grid-column: span 1; }
  }
</style>
