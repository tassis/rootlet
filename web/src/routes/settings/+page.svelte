<script lang="ts">
  import { getContext, onDestroy, onMount } from 'svelte';
  import { AlertTriangle, Check, Coffee, FolderTree, HardDrive, RefreshCw, RotateCcw, Save } from '@lucide/svelte';
  import JavaRuntimeLibrary from '#components/JavaRuntimeLibrary.svelte';
  import { getRootletSettings, saveRootletSettings, type RootletSettingsDocument } from '#lib/api/rootlet.ts';
  import { serverContextKey, type ServerContext } from '#lib/rootlet.ts';

  const { instance, settingsDirty, refreshInstance } = getContext<ServerContext>(serverContextKey);
  let settings = $state<RootletSettingsDocument>();
  let libraryOpen = $state(false);
  let installing = $state(false);
  let managedDirectory = $state('');
  let originalDirectory = $state('');
  let loading = $state(true);
  let saving = $state(false);
  let settingsError = $state('');
  let notice = $state('');
  let disposed = false;
  let requestGeneration = 0;
  const dirty = $derived(settings !== undefined && managedDirectory.trim() !== originalDirectory);
  const busy = $derived(saving || installing);

  onDestroy(() => { disposed = true; requestGeneration++; settingsDirty.set(false); });
  onMount(() => { void loadSettings(); });

  async function loadSettings() {
    const request = ++requestGeneration;
    loading = true;
    settingsError = '';
    notice = '';
    try {
      const result = await getRootletSettings();
      if (!disposed && request === requestGeneration) applySettings(result);
    }
    catch (cause) { if (!disposed && request === requestGeneration) settingsError = cause instanceof Error ? cause.message : 'Unable to load Rootlet settings'; }
    finally { if (!disposed && request === requestGeneration) loading = false; }
  }

  function applySettings(document: RootletSettingsDocument) {
    settings = document;
    managedDirectory = document.java.managedDirectory;
    originalDirectory = document.java.managedDirectory;
    settingsDirty.set(false);
  }
  function setManagedDirectory(value: string) {
    managedDirectory = value;
    settingsDirty.set(settings !== undefined && value.trim() !== originalDirectory);
  }
  function resetChanges() { setManagedDirectory(originalDirectory); settingsError = ''; notice = ''; }

  async function saveSettings() {
    if (!settings || !dirty || busy) return;
    const request = ++requestGeneration;
    saving = true;
    settingsError = '';
    notice = '';
    try {
      const result = await saveRootletSettings({ java: { managedDirectory: managedDirectory.trim() }, revision: settings.revision });
      if (disposed || request !== requestGeneration) return;
      applySettings(result);
      notice = 'Rootlet settings saved. The runtime library uses the active directory.';
      try { await refreshInstance(); }
      catch { if (!disposed && request === requestGeneration) notice += ' Refresh the Instance to update readiness.'; }
    } catch (cause) { if (!disposed && request === requestGeneration) settingsError = cause instanceof Error ? cause.message : 'Unable to save Rootlet settings'; }
    finally { if (!disposed && request === requestGeneration) saving = false; }
  }
</script>

<div class="settings-view">
  <header class="settings-head">
    <div class="settings-head-copy"><div class="settings-kicker"><Coffee size={14} /> ROOTLET SETTINGS</div><h2>Runtime environment</h2><p>{loading ? 'Loading settings' : dirty ? 'Unsaved changes' : 'Changes are saved'}</p></div>
    <div class="settings-actions">
      <button type="button" class="secondary" disabled={!dirty || busy} onclick={resetChanges}><RotateCcw size={14} /> Reset</button>
      <button type="button" class="primary" disabled={!dirty || busy} onclick={saveSettings}>{#if saving}<RefreshCw size={14} class="spin" /> Saving{:else}<Save size={14} /> Save{/if}</button>
    </div>
  </header>
  <div class="settings-scroll">
    {#if settingsError}<div class="settings-message error"><AlertTriangle size={16} /><span>{settingsError}</span><button type="button" onclick={loadSettings}>Retry</button></div>{/if}
    {#if notice}<div class="settings-message success"><Check size={16} /><span>{notice}</span></div>{/if}
    <section>
      <div class="section-heading"><div><span>01</span><h3>Managed Java</h3></div><small>INSTANCE LOCAL</small></div>
      {#if loading}
        <div class="settings-loading"><RefreshCw size={18} class="spin" /> Loading Rootlet settings</div>
      {:else if settings}
        <div class="runtime-card">
          <div class="runtime-intro">
            <div class="runtime-icon"><Coffee size={24} /></div>
            <div><strong>Java runtime library</strong><p>Future Java installations will be stored below this directory, grouped by vendor and version.</p></div>
            <div class="runtime-intro-actions"><span class={settings.java.usesDefault && !dirty ? 'portable' : ''}>{settings.java.usesDefault && !dirty ? 'PORTABLE DEFAULT' : 'CUSTOM'}</span><button type="button" disabled={saving} onclick={() => libraryOpen = true}><HardDrive size={14} /> Runtime library</button></div>
          </div>
          <div class="runtime-form">
            <label><span>Managed Java directory</span><div class="path-control"><FolderTree size={17} /><input value={managedDirectory} disabled={busy} placeholder=".rootlet/java" spellcheck="false" oninput={(event) => setManagedDirectory(event.currentTarget.value)} /></div><small>Optional. Relative paths stay inside <code>{$instance.root}</code>; absolute paths may share Java across instances. Leave blank to use <code>.rootlet/java</code>.</small></label>
            <button type="button" class="default-button" disabled={managedDirectory === '' || busy} onclick={() => setManagedDirectory('')}>Use portable default</button>
          </div>
          <dl class="path-facts"><div><dt>Active directory</dt><dd title={settings.java.effectiveManagedDirectory}>{settings.java.effectiveManagedDirectory}</dd></div><div><dt>Settings file</dt><dd title={settings.configurationPath}>{settings.configurationPath}</dd></div></dl>
        </div>
      {/if}
    </section>
  </div>
</div>

{#if libraryOpen}<JavaRuntimeLibrary onClose={() => libraryOpen = false} onBusyChange={(busy) => installing = busy} onInstalled={refreshInstance} />{/if}

<style>
  .settings-view { flex: 1; min-height: 0; display: flex; flex-direction: column; background: #15181b; }
  .settings-head { min-height: 76px; padding: 12px 16px 12px 20px; display: grid; grid-template-columns: minmax(0, 1fr) auto; align-items: center; gap: 16px; border-bottom: 1px solid var(--line); background: #ffffff03; }
  .settings-head-copy { min-width: 0; } .settings-kicker { display: flex; align-items: center; gap: 7px; color: var(--accent); font: 700 9px ui-monospace, monospace; letter-spacing: .08em; } .settings-head h2 { margin: 3px 0; color: var(--paper); font-size: 15px; font-weight: 660; letter-spacing: -.01em; } .settings-head p { margin: 0; overflow: hidden; color: var(--subtle); font-size: 9px; text-overflow: ellipsis; white-space: nowrap; }
  .settings-scroll { flex: 1; min-height: 0; padding: 18px 20px 28px; overflow-y: auto; scrollbar-color: #42484f #15181b; }
  .settings-message { margin-bottom: 12px; padding: 10px 12px; display: flex; align-items: center; gap: 9px; border: 1px solid; border-radius: 7px; font-size: 11px; } .settings-message.error { color: #e0aa9b; border-color: #c982704d; background: #7d46391f; } .settings-message.success { color: #b3d49a; border-color: #8bae6a47; background: #53773c1f; } .settings-message button { margin-left: auto; padding: 4px 8px; border: 1px solid currentColor; border-radius: 5px; color: inherit; background: transparent; cursor: pointer; font: 650 9px ui-monospace, monospace; }
  .section-heading { margin-bottom: 10px; display: flex; align-items: center; justify-content: space-between; gap: 14px; } .section-heading > div { display: flex; align-items: center; gap: 9px; } .section-heading span { width: 24px; color: #66717b; font: 700 9px ui-monospace, monospace; } .section-heading h3 { margin: 0; color: #cfd5db; font-size: 13px; font-weight: 680; letter-spacing: .02em; } .section-heading small { color: var(--subtle); font: 600 9px ui-monospace, monospace; }
  .runtime-card { overflow: hidden; border: 1px solid var(--line); border-radius: 9px; background: #1b1f23; } .runtime-intro { min-height: 82px; padding: 14px 16px; display: grid; grid-template-columns: 44px minmax(0, 1fr) auto; align-items: center; gap: 13px; border-bottom: 1px solid var(--line); background: linear-gradient(115deg, #4d6f8b1f, transparent 62%); } .runtime-icon { width: 44px; height: 44px; display: grid; place-items: center; border: 1px solid #88a9c63d; border-radius: 9px; color: #abc2d6; background: #5b80a01c; }
  .runtime-intro strong { color: #d6dce1; font-size: 12px; font-weight: 680; } .runtime-intro p { margin: 5px 0 0; color: #818b94; font-size: 10px; line-height: 1.5; } .runtime-intro-actions { display: flex; flex-direction: column; align-items: flex-end; gap: 8px; } .runtime-intro-actions > span { padding: 3px 8px; border: 1px solid #9fa6ac3d; border-radius: 12px; color: #9aa3ab; background: #757e861a; font: 700 8px ui-monospace, monospace; letter-spacing: .06em; } .runtime-intro-actions > span.portable { color: #a9c98b; border-color: #8bae6a47; background: #53773c1f; } .runtime-intro-actions > button { height: 32px; padding: 0 10px; display: flex; align-items: center; gap: 7px; border: 1px solid #88a9c647; border-radius: 7px; color: #b9cee0; background: #5b80a021; cursor: pointer; font-size: 10px; font-weight: 680; white-space: nowrap; } .runtime-intro-actions > button:hover { border-color: #88a9c675; background: #5b80a033; }
  .runtime-form { padding: 16px; display: grid; grid-template-columns: minmax(0, 1fr) auto; align-items: end; gap: 12px; } .runtime-form label { min-width: 0; display: flex; flex-direction: column; gap: 8px; } .runtime-form label > span { color: #d5dbe0; font-size: 11px; font-weight: 660; } .path-control { height: 40px; display: grid; grid-template-columns: 38px minmax(0, 1fr); align-items: center; border: 1px solid var(--line-bright); border-radius: 6px; color: #78838d; background: #15181b; } .path-control:focus-within { border-color: #88a9c68c; } .path-control :global(svg) { justify-self: center; } .path-control input { min-width: 0; height: 100%; padding: 0 11px 0 0; border: 0; outline: 0; color: #e0e5e9; background: transparent; font: 11px ui-monospace, monospace; } .path-control input::placeholder { color: #5f6871; } .runtime-form small { color: #818b94; font-size: 10px; line-height: 1.5; } .runtime-form code { color: #a6b3be; font-family: ui-monospace, monospace; }
  .default-button { height: 40px; padding: 0 13px; border: 1px solid var(--line-bright); border-radius: 7px; color: #b7bec6; background: #252a2f; cursor: pointer; font-size: 10px; font-weight: 650; white-space: nowrap; } button:disabled, input:disabled { opacity: .38; cursor: not-allowed; }
  .path-facts { margin: 0; padding: 0 16px 14px; display: grid; grid-template-columns: 1fr 1fr; gap: 9px; } .path-facts > div { min-width: 0; padding: 10px 11px; border: 1px solid #ffffff0b; border-radius: 6px; background: #00000014; } .path-facts dt { margin-bottom: 5px; color: #69737c; font: 650 8px ui-monospace, monospace; letter-spacing: .06em; text-transform: uppercase; } .path-facts dd { margin: 0; overflow: hidden; color: #aeb8c1; font: 10px ui-monospace, monospace; text-overflow: ellipsis; white-space: nowrap; }
  .settings-actions { display: flex; align-items: center; gap: 8px; } .settings-actions button { height: 36px; padding: 0 13px; display: flex; align-items: center; justify-content: center; gap: 7px; border: 1px solid var(--line-bright); border-radius: 7px; color: #b7bec6; background: #252a2f; cursor: pointer; font-size: 11px; font-weight: 680; } .settings-actions button.primary { color: #18232d; border-color: transparent; background: var(--accent); } .settings-loading { min-height: 160px; display: flex; align-items: center; justify-content: center; gap: 8px; border: 1px solid var(--line); border-radius: 9px; color: var(--muted); background: #1b1f23; font-size: 11px; }
  .settings-view :global(.spin) { animation: spin .8s linear infinite; } @keyframes spin { to { transform: rotate(360deg); } }
  @media (max-width: 760px) { .settings-head { min-height: 72px; padding: 10px 12px; gap: 9px; } .settings-kicker { font-size: 7px; } .settings-head h2 { font-size: 13px; } .settings-scroll { padding: 14px 12px 22px; } .runtime-intro { grid-template-columns: 44px minmax(0, 1fr); } .runtime-intro-actions { grid-column: 1 / -1; width: 100%; flex-direction: row; align-items: center; justify-content: space-between; } .runtime-form, .path-facts { grid-template-columns: 1fr; } .default-button { width: 100%; } .settings-actions { gap: 6px; } .settings-actions button { height: 34px; padding: 0 9px; font-size: 10px; } }
</style>
