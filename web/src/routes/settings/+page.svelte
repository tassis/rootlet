<script lang="ts">
  import { getContext, onDestroy, onMount } from 'svelte';
  import {
    AlertTriangle,
    Check,
    Coffee,
    Download,
    FolderTree,
    HardDrive,
    RefreshCw,
    RotateCcw,
    Save,
    ShieldCheck,
    X
  } from '@lucide/svelte';
  import {
    getJavaCatalog,
    getJavaInventory,
    getRootletSettings,
    installJavaRuntime,
    saveRootletSettings,
    type JavaCatalog,
    type JavaInventory,
    type RootletSettingsDocument
  } from '#lib/api/rootlet.ts';
  import { serverContextKey, type ServerContext } from '#lib/rootlet.ts';

  const { instance, settingsDirty, refreshInstance } = getContext<ServerContext>(serverContextKey);

  let settings = $state<RootletSettingsDocument>();
  let libraryDialog = $state<HTMLDialogElement>();
  let managedDirectory = $state('');
  let originalDirectory = $state('');
  let loading = $state(true);
  let saving = $state(false);
  let settingsError = $state('');
  let inventory = $state<JavaInventory>();
  let inventoryLoading = $state(true);
  let inventoryError = $state('');
  let catalog = $state<JavaCatalog>();
  let catalogLoading = $state(true);
  let catalogError = $state('');
  let selectedMajor = $state('');
  let installing = $state(false);
  let installError = $state('');
  let installNotice = $state('');
  let notice = $state('');

  let dirty = $derived(settings !== undefined && managedDirectory.trim() !== originalDirectory);
  let busy = $derived(saving || installing);

  onDestroy(() => settingsDirty.set(false));
  onMount(() => {
    void loadSettings();
  });

  function openRuntimeLibrary() {
    libraryDialog?.showModal();
    void loadInventory();
    if (!catalog) void loadCatalog();
  }

  function attachRuntimeLibrary(node: HTMLDialogElement) {
    libraryDialog = node;
    return () => {
      if (libraryDialog === node) libraryDialog = undefined;
    };
  }

  function closeRuntimeLibrary() {
    if (!installing) libraryDialog?.close();
  }

  async function loadSettings() {
    loading = true;
    settingsError = '';
    notice = '';
    try {
      applySettings(await getRootletSettings());
    } catch (cause) {
      settingsError = cause instanceof Error ? cause.message : 'Unable to load Rootlet settings';
    } finally {
      loading = false;
    }
  }

  async function loadInventory() {
    inventoryLoading = true;
    inventoryError = '';
    try {
      inventory = await getJavaInventory();
    } catch (cause) {
      inventoryError = cause instanceof Error ? cause.message : 'Unable to scan Java runtimes';
    } finally {
      inventoryLoading = false;
    }
  }

  async function loadCatalog() {
    catalogLoading = true;
    catalogError = '';
    try {
      const response = await getJavaCatalog();
      catalog = response;
      if (!selectedMajor || !response.availableReleases.includes(Number(selectedMajor))) {
        selectedMajor = String(response.mostRecentLts || response.availableLtsReleases.at(-1) || response.availableReleases.at(-1) || '');
      }
    } catch (cause) {
      catalogError = cause instanceof Error ? cause.message : 'Unable to load the Temurin catalog';
    } finally {
      catalogLoading = false;
    }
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

  function resetChanges() {
    setManagedDirectory(originalDirectory);
    settingsError = '';
    notice = '';
  }

  async function saveSettings() {
    if (!settings || !dirty || busy) return;
    saving = true;
    settingsError = '';
    notice = '';
    try {
      applySettings(await saveRootletSettings({
        java: { managedDirectory: managedDirectory.trim() },
        revision: settings.revision
      }));
      notice = 'Rootlet settings saved. Runtime inventory refreshed from the active directory.';
      await Promise.all([loadInventory(), refreshInstance()]);
    } catch (cause) {
      settingsError = cause instanceof Error ? cause.message : 'Unable to save Rootlet settings';
    } finally {
      saving = false;
    }
  }

  async function installRuntime() {
    const major = Number(selectedMajor);
    if (!Number.isInteger(major) || major <= 0 || busy || inventoryLoading) return;
    installing = true;
    installError = '';
    installNotice = '';
    try {
      await installJavaRuntime(major);
      installNotice = `Temurin ${major} was downloaded, verified, and installed.`;
      await Promise.all([loadInventory(), refreshInstance()]);
    } catch (cause) {
      installError = cause instanceof Error ? cause.message : `Unable to install Temurin ${major}`;
    } finally {
      installing = false;
    }
  }

  function availableMajors() {
    return [...(catalog?.availableReleases ?? [])].sort((left, right) => right - left);
  }

  function releaseLabel(major: number) {
    return catalog?.availableLtsReleases.includes(major) ? `Java ${major} · LTS` : `Java ${major}`;
  }
</script>

<div class="settings-view">
  <header class="settings-head">
    <div class="settings-head-copy">
      <div class="settings-kicker"><Coffee size={14} /> ROOTLET SETTINGS</div>
      <h2>Runtime environment</h2>
      <p>{loading ? 'Loading settings' : dirty ? 'Unsaved changes' : 'Changes are saved'}</p>
    </div>
    <div class="settings-actions">
      <button type="button" class="secondary" disabled={!dirty || busy} onclick={resetChanges}><RotateCcw size={14} /> Reset</button>
      <button type="button" class="primary" disabled={!dirty || busy} onclick={saveSettings}>
        {#if saving}<RefreshCw size={14} class="spin" /> Saving{:else}<Save size={14} /> Save{/if}
      </button>
    </div>
  </header>

  <div class="settings-scroll">
    {#if settingsError}
      <div class="settings-message error"><AlertTriangle size={16} /><span>{settingsError}</span><button type="button" onclick={loadSettings}>Retry</button></div>
    {/if}
    {#if notice}<div class="settings-message success"><Check size={16} /><span>{notice}</span></div>{/if}

    <section class="settings-section">
      <div class="section-heading">
        <div><span>01</span><h3>Managed Java</h3></div>
        <small>INSTANCE LOCAL</small>
      </div>

      {#if loading}
        <div class="settings-loading"><RefreshCw size={18} class="spin" /> Loading Rootlet settings</div>
      {:else if settings}
        <div class="runtime-card">
          <div class="runtime-intro">
            <div class="runtime-icon"><Coffee size={24} /></div>
            <div>
              <strong>Java runtime library</strong>
              <p>Future Java installations will be stored below this directory, grouped by vendor and version.</p>
            </div>
            <div class="runtime-intro-actions">
              <span class={settings.java.usesDefault && !dirty ? 'portable' : ''}>{settings.java.usesDefault && !dirty ? 'PORTABLE DEFAULT' : 'CUSTOM'}</span>
              <button type="button" disabled={saving} onclick={openRuntimeLibrary}><HardDrive size={14} /> Runtime library</button>
            </div>
          </div>

          <div class="runtime-form">
            <label>
              <span>Managed Java directory</span>
              <div class="path-control">
                <FolderTree size={17} />
                <input value={managedDirectory} disabled={busy} placeholder=".rootlet/java" spellcheck="false" oninput={(event) => setManagedDirectory(event.currentTarget.value)} />
              </div>
              <small>Optional. Relative paths stay inside <code>{$instance.root}</code>; absolute paths may share Java across instances. Leave blank to use <code>.rootlet/java</code>.</small>
            </label>
            <button type="button" class="default-button" disabled={managedDirectory === '' || busy} onclick={() => setManagedDirectory('')}>Use portable default</button>
          </div>

          <dl class="path-facts">
            <div><dt>Active directory</dt><dd title={settings.java.effectiveManagedDirectory}>{settings.java.effectiveManagedDirectory}</dd></div>
            <div><dt>Settings file</dt><dd title={settings.configurationPath}>{settings.configurationPath}</dd></div>
          </dl>
        </div>

      {/if}
    </section>

  </div>
</div>

<dialog
  {@attach attachRuntimeLibrary}
  class="runtime-dialog"
  aria-labelledby="runtime-library-title"
  oncancel={(event) => { if (installing) event.preventDefault(); }}
  onclick={(event) => { if (event.target === event.currentTarget) closeRuntimeLibrary(); }}
>
  <div class="runtime-dialog-shell">
    <header class="runtime-dialog-head">
      <div class="runtime-icon"><HardDrive size={22} /></div>
      <div><span>MANAGED JAVA</span><h2 id="runtime-library-title">Runtime library</h2><p>Inspect local Java installations or add a verified Temurin runtime.</p></div>
      <button type="button" aria-label="Close runtime library" disabled={installing} onclick={closeRuntimeLibrary}><X size={17} /></button>
    </header>

    <div class="runtime-dialog-body">
      {#if installNotice}<div class="settings-message success"><Check size={16} /><span>{installNotice}</span></div>{/if}

      <section class="library-section">
        <div class="section-heading section-heading-action">
          <div><span>01</span><h3>Runtime inventory</h3></div>
          <button type="button" disabled={inventoryLoading || busy} onclick={loadInventory}>
            <RefreshCw size={13} class={inventoryLoading ? 'spin' : ''} /> {inventoryLoading ? 'Scanning' : 'Scan / Refresh'}
          </button>
        </div>

        {#if inventoryError}
          <div class="inline-state error-state">
            <AlertTriangle size={17} />
            <div><strong>Runtime scan failed</strong><p>{inventoryError}</p></div>
            <button type="button" disabled={busy} onclick={loadInventory}>Retry</button>
          </div>
        {:else if inventoryLoading}
          <div class="inline-state"><RefreshCw size={17} class="spin" /><div><strong>Scanning local Java runtimes</strong><p>Checking the managed library and machine Java locations.</p></div></div>
        {:else if !inventory || inventory.runtimes.length === 0}
          <div class="inline-state"><HardDrive size={17} /><div><strong>No Java runtimes found</strong><p>Install Temurin below or add Java to this machine, then scan again.</p></div></div>
        {:else}
          <div class="inventory-list">
            {#each inventory.runtimes as runtime (runtime.id)}
              <article class:invalid={!runtime.valid} class="runtime-entry">
                <div class="runtime-entry-head">
                  <div>
                    <span class:managed={runtime.source === 'managed'}>{runtime.source}</span>
                    <strong title={runtime.displayName}>{runtime.displayName}</strong>
                  </div>
                  <small class:valid={runtime.valid}>{runtime.valid ? 'READY' : 'INVALID'}</small>
                </div>
                <dl>
                  <div><dt>Vendor</dt><dd title={runtime.vendor || 'Unknown'}>{runtime.vendor || 'Unknown'}</dd></div>
                  <div><dt>Version</dt><dd title={`${runtime.version || 'Unknown'}${runtime.major ? ` (Java ${runtime.major})` : ''}`}>{runtime.version || 'Unknown'}{runtime.major ? ` (Java ${runtime.major})` : ''}</dd></div>
                  <div><dt>Architecture</dt><dd title={runtime.architecture || 'Unknown'}>{runtime.architecture || 'Unknown'}</dd></div>
                </dl>
                {#if runtime.unavailableReason}<p class="runtime-error"><AlertTriangle size={13} /> {runtime.unavailableReason === 'probe-failed' ? 'Runtime validation failed. Rescan or reinstall this Java runtime.' : 'This Java runtime is unavailable.'}</p>{/if}
                {#if runtime.installedRelease && runtime.availableRelease && runtime.installedRelease.releaseName !== runtime.availableRelease.releaseName}
                  <p class="update-note">A newer Temurin {runtime.major} release is available. Installing that major again replaces the managed slot.</p>
                {/if}
              </article>
            {/each}
          </div>
        {/if}
      </section>

      <section class="library-section">
        <div class="section-heading">
          <div><span>02</span><h3>Install Temurin</h3></div>
          <small>ADOPTIUM</small>
        </div>

        <div class="install-card">
          <div class="install-copy">
            <div class="runtime-icon"><Download size={22} /></div>
            <div>
              <strong>Verified managed runtime</strong>
              <p>Rootlet downloads the platform package over HTTPS, verifies its SHA-256 checksum, extracts it safely, and atomically activates the selected major.</p>
            </div>
          </div>

          {#if catalogError}
            <div class="catalog-state error-state">
              <AlertTriangle size={16} />
              <div><strong>Temurin catalog unavailable</strong><p>{catalogError} Local runtime scanning remains available offline.</p></div>
              <button type="button" disabled={busy} onclick={loadCatalog}>Retry</button>
            </div>
          {:else}
            <div class="install-controls">
              <label>
                <span>Release line</span>
                <select bind:value={selectedMajor} disabled={catalogLoading || busy || availableMajors().length === 0}>
                  {#each availableMajors() as major (major)}
                    <option value={String(major)}>{releaseLabel(major)}</option>
                  {/each}
                </select>
              </label>
              <button type="button" class="primary install-button" disabled={catalogLoading || inventoryLoading || !selectedMajor || busy} onclick={installRuntime}>
                {#if installing}<RefreshCw size={14} class="spin" /> Installing Temurin {selectedMajor}{:else}<ShieldCheck size={14} /> Install / Reinstall{/if}
              </button>
            </div>
            {#if catalogLoading}<p class="catalog-loading"><RefreshCw size={13} class="spin" /> Loading available Temurin releases</p>{/if}
            {#if installError}<p class="runtime-error install-error"><AlertTriangle size={13} /> {installError}</p>{/if}
            {#if installing}<p class="install-pending">The request stays open while the package downloads, verifies, and installs. Runtime and directory controls are temporarily disabled.</p>{/if}
          {/if}
        </div>
      </section>
    </div>
  </div>
</dialog>

<style>
  .settings-view { flex: 1; min-height: 0; display: flex; flex-direction: column; background: #15181b; }
  .settings-head { min-height: 76px; padding: 12px 16px 12px 20px; display: grid; grid-template-columns: minmax(0, 1fr) auto; align-items: center; gap: 16px; border-bottom: 1px solid var(--line); background: rgba(255, 255, 255, 0.012); }
  .settings-head-copy { min-width: 0; }
  .settings-kicker { display: flex; align-items: center; gap: 7px; color: var(--accent); font: 700 9px ui-monospace, monospace; letter-spacing: 0.08em; }
  .settings-head h2 { margin: 3px 0; color: var(--paper); font-size: 15px; font-weight: 660; letter-spacing: -0.01em; }
  .settings-head p { margin: 0; overflow: hidden; color: var(--subtle); font-size: 9px; text-overflow: ellipsis; white-space: nowrap; }
  .settings-scroll { flex: 1; min-height: 0; padding: 18px 20px 28px; overflow-y: auto; scrollbar-color: #42484f #15181b; }
  .settings-message { margin-bottom: 12px; padding: 10px 12px; display: flex; align-items: center; gap: 9px; border: 1px solid; border-radius: 7px; font-size: 11px; }
  .settings-message.error { color: #e0aa9b; border-color: rgba(201, 130, 112, 0.3); background: rgba(125, 70, 57, 0.12); }
  .settings-message.success { color: #b3d49a; border-color: rgba(139, 174, 106, 0.28); background: rgba(83, 117, 60, 0.12); }
  .settings-message button { margin-left: auto; padding: 4px 8px; border: 1px solid currentColor; border-radius: 5px; color: inherit; background: transparent; cursor: pointer; font: 650 9px ui-monospace, monospace; }
  .section-heading { margin-bottom: 10px; display: flex; align-items: center; justify-content: space-between; gap: 14px; }
  .section-heading > div { display: flex; align-items: center; gap: 9px; }
  .section-heading span { width: 24px; color: #66717b; font: 700 9px ui-monospace, monospace; }
  .section-heading h3 { margin: 0; color: #cfd5db; font-size: 13px; font-weight: 680; letter-spacing: 0.02em; }
  .section-heading small { color: var(--subtle); font: 600 9px ui-monospace, monospace; letter-spacing: 0.05em; }
  .section-heading-action > button { height: 30px; padding: 0 10px; display: flex; align-items: center; gap: 6px; border: 1px solid var(--line-bright); border-radius: 6px; color: #aeb7bf; background: #22272b; cursor: pointer; font: 650 9px ui-monospace, monospace; }
  .section-heading-action > button:disabled { opacity: 0.45; cursor: not-allowed; }
  .runtime-card { overflow: hidden; border: 1px solid var(--line); border-radius: 9px; background: #1b1f23; }
  .runtime-intro { min-height: 82px; padding: 14px 16px; display: grid; grid-template-columns: 44px minmax(0, 1fr) auto; align-items: center; gap: 13px; border-bottom: 1px solid var(--line); background: linear-gradient(115deg, rgba(77, 111, 139, 0.12), transparent 62%); }
  .runtime-icon { width: 44px; height: 44px; display: grid; place-items: center; border: 1px solid rgba(136, 169, 198, 0.24); border-radius: 9px; color: #abc2d6; background: rgba(91, 128, 160, 0.11); }
  .runtime-intro strong { color: #d6dce1; font-size: 12px; font-weight: 680; }
  .runtime-intro p { margin: 5px 0 0; color: #818b94; font-size: 10px; line-height: 1.5; }
  .runtime-intro-actions { display: flex; flex-direction: column; align-items: flex-end; gap: 8px; }
  .runtime-intro-actions > span { padding: 5px 8px; border: 1px solid rgba(201, 130, 112, 0.24); border-radius: 12px; color: #c39487; background: rgba(125, 70, 57, 0.11); font: 700 8px ui-monospace, monospace; letter-spacing: 0.06em; }
  .runtime-intro-actions > span.portable { color: #a9c98b; border-color: rgba(139, 174, 106, 0.28); background: rgba(83, 117, 60, 0.12); }
  .runtime-intro-actions > button { height: 32px; padding: 0 10px; display: flex; align-items: center; gap: 7px; border: 1px solid rgba(136, 169, 198, 0.28); border-radius: 7px; color: #b9cee0; background: rgba(91, 128, 160, 0.13); cursor: pointer; font-size: 10px; font-weight: 680; white-space: nowrap; }
  .runtime-intro-actions > button:hover { border-color: rgba(136, 169, 198, 0.46); background: rgba(91, 128, 160, 0.2); }
  .runtime-intro-actions > button:disabled { opacity: 0.42; cursor: not-allowed; }
  .runtime-form { padding: 16px; display: grid; grid-template-columns: minmax(0, 1fr) auto; align-items: end; gap: 12px; }
  .runtime-form label { min-width: 0; display: flex; flex-direction: column; gap: 8px; }
  .runtime-form label > span { color: #d5dbe0; font-size: 11px; font-weight: 660; }
  .path-control { height: 40px; display: grid; grid-template-columns: 38px minmax(0, 1fr); align-items: center; border: 1px solid var(--line-bright); border-radius: 6px; color: #78838d; background: #15181b; }
  .path-control:focus-within { border-color: rgba(136, 169, 198, 0.55); }
  .path-control :global(svg) { justify-self: center; }
  .path-control input { min-width: 0; height: 100%; padding: 0 11px 0 0; border: 0; outline: 0; color: #e0e5e9; background: transparent; font: 11px ui-monospace, monospace; }
  .path-control input::placeholder { color: #5f6871; }
  .path-control input:disabled { opacity: 0.5; }
  .runtime-form small { color: #818b94; font-size: 10px; line-height: 1.5; }
  .runtime-form code { color: #a6b3be; font-family: ui-monospace, monospace; }
  .default-button { height: 40px; padding: 0 13px; border: 1px solid var(--line-bright); border-radius: 7px; color: #b7bec6; background: #252a2f; cursor: pointer; font-size: 10px; font-weight: 650; white-space: nowrap; }
  .default-button:disabled { opacity: 0.38; cursor: not-allowed; }
  .path-facts { margin: 0; padding: 0 16px 14px; display: grid; grid-template-columns: 1fr 1fr; gap: 9px; }
  .path-facts > div { min-width: 0; padding: 10px 11px; border: 1px solid rgba(255, 255, 255, 0.045); border-radius: 6px; background: rgba(0, 0, 0, 0.08); }
  .path-facts dt { margin-bottom: 5px; color: #69737c; font: 650 8px ui-monospace, monospace; letter-spacing: 0.06em; text-transform: uppercase; }
  .path-facts dd { margin: 0; overflow: hidden; color: #aeb8c1; font: 10px ui-monospace, monospace; text-overflow: ellipsis; white-space: nowrap; }
  .settings-actions { display: flex; align-items: center; gap: 8px; }
  .settings-actions button { height: 36px; padding: 0 13px; display: flex; align-items: center; justify-content: center; gap: 7px; border: 1px solid var(--line-bright); border-radius: 7px; color: #b7bec6; background: #252a2f; cursor: pointer; font-size: 11px; font-weight: 680; }
  .settings-actions button.primary { color: #18232d; border-color: transparent; background: var(--accent); }
  .settings-actions button:disabled { opacity: 0.38; cursor: not-allowed; }
  .settings-loading { min-height: 160px; display: flex; align-items: center; justify-content: center; gap: 8px; border: 1px solid var(--line); border-radius: 9px; color: var(--muted); background: #1b1f23; font-size: 11px; }
  .inline-state, .catalog-state { min-height: 76px; padding: 14px; display: flex; align-items: center; gap: 11px; border: 1px solid var(--line); border-radius: 8px; color: #82909b; background: #1b1f23; }
  .inline-state > div, .catalog-state > div { min-width: 0; }
  .inline-state strong, .catalog-state strong { color: #c8d0d7; font-size: 11px; }
  .inline-state p, .catalog-state p { margin: 4px 0 0; color: #7b858e; font-size: 10px; line-height: 1.5; }
  .inline-state > button, .catalog-state > button { margin-left: auto; padding: 5px 9px; border: 1px solid currentColor; border-radius: 5px; color: inherit; background: transparent; cursor: pointer; font: 650 9px ui-monospace, monospace; }
  .error-state { color: #cf998a; border-color: rgba(201, 130, 112, 0.28); background: rgba(125, 70, 57, 0.1); }
  .inventory-list { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 9px; }
  .runtime-entry { min-width: 0; padding: 13px; border: 1px solid var(--line); border-radius: 8px; background: #1b1f23; }
  .runtime-entry.invalid { border-color: rgba(201, 130, 112, 0.25); }
  .runtime-entry-head { display: flex; align-items: flex-start; justify-content: space-between; gap: 10px; }
  .runtime-entry-head > div { min-width: 0; display: flex; align-items: center; gap: 8px; }
  .runtime-entry-head span { padding: 3px 5px; border: 1px solid rgba(159, 166, 172, 0.24); border-radius: 10px; color: #9aa3ab; background: rgba(117, 126, 134, 0.1); font: 700 7px ui-monospace, monospace; letter-spacing: 0.06em; text-transform: uppercase; }
  .runtime-entry-head span.managed { color: #abc2d6; border-color: rgba(136, 169, 198, 0.28); background: rgba(77, 111, 139, 0.12); }
  .runtime-entry-head strong { overflow: hidden; color: #d2d8dd; font-size: 11px; text-overflow: ellipsis; white-space: nowrap; }
  .runtime-entry-head small { color: #c58f80; font: 700 8px ui-monospace, monospace; letter-spacing: 0.05em; }
  .runtime-entry-head small.valid { color: #a8c88b; }
  .runtime-entry dl { margin: 12px 0 0; display: grid; grid-template-columns: 1fr 1fr; gap: 9px; }
  .runtime-entry dl > div { min-width: 0; }
  .runtime-entry dt { margin-bottom: 4px; color: #66717b; font: 650 8px ui-monospace, monospace; letter-spacing: 0.05em; text-transform: uppercase; }
  .runtime-entry dd { margin: 0; overflow: hidden; color: #aab4bc; font: 9px ui-monospace, monospace; text-overflow: ellipsis; white-space: nowrap; }
  .runtime-error, .update-note, .install-pending, .catalog-loading { margin: 11px 0 0; display: flex; align-items: flex-start; gap: 6px; color: #c99182; font-size: 9px; line-height: 1.5; }
  .runtime-error :global(svg) { flex: 0 0 auto; margin-top: 1px; }
  .update-note { color: #aebd8c; }
  .install-card { overflow: hidden; border: 1px solid var(--line); border-radius: 9px; background: #1b1f23; }
  .install-copy { padding: 14px 16px; display: grid; grid-template-columns: 44px minmax(0, 1fr); align-items: center; gap: 13px; border-bottom: 1px solid var(--line); background: linear-gradient(115deg, rgba(83, 117, 60, 0.1), transparent 62%); }
  .install-copy strong { color: #d4dadd; font-size: 11px; }
  .install-copy p { margin: 5px 0 0; color: #818b94; font-size: 10px; line-height: 1.55; }
  .catalog-state { margin: 14px; }
  .install-controls { padding: 14px 16px; display: grid; grid-template-columns: minmax(180px, 0.5fr) auto; align-items: end; gap: 12px; }
  .install-controls label { display: flex; flex-direction: column; gap: 8px; }
  .install-controls label > span { color: #d5dbe0; font-size: 11px; font-weight: 660; }
  .install-controls select { height: 38px; padding: 0 10px; border: 1px solid var(--line-bright); border-radius: 6px; outline: 0; color: #e0e5e9; background: #15181b; font: 11px ui-monospace, monospace; }
  .install-button { height: 38px; padding: 0 13px; display: flex; align-items: center; justify-content: center; gap: 7px; border: 0; border-radius: 7px; color: #18232d; background: var(--accent); cursor: pointer; font-size: 10px; font-weight: 700; white-space: nowrap; }
  .install-button:disabled, .install-controls select:disabled { opacity: 0.42; cursor: not-allowed; }
  .install-error, .install-pending, .catalog-loading { margin: 0 16px 14px; }
  .install-pending { color: #9eabb5; }
  .catalog-loading { align-items: center; color: #82909b; }
  .runtime-dialog { width: min(860px, calc(100vw - 32px)); max-width: none; max-height: min(820px, calc(100vh - 32px)); padding: 0; overflow: hidden; border: 1px solid var(--line-bright); border-radius: 11px; color: var(--text); background: #181b1f; box-shadow: 0 24px 80px rgba(0, 0, 0, 0.52); }
  .runtime-dialog::backdrop { background: rgba(7, 9, 11, 0.72); backdrop-filter: blur(3px); }
  .runtime-dialog-shell { max-height: min(820px, calc(100vh - 32px)); display: flex; flex-direction: column; }
  .runtime-dialog-head { flex: 0 0 auto; min-height: 82px; padding: 14px 16px; display: grid; grid-template-columns: 44px minmax(0, 1fr) 34px; align-items: center; gap: 13px; border-bottom: 1px solid var(--line); background: linear-gradient(115deg, rgba(77, 111, 139, 0.13), rgba(255, 255, 255, 0.012) 60%); }
  .runtime-dialog-head span { color: var(--accent); font: 700 8px ui-monospace, monospace; letter-spacing: 0.08em; }
  .runtime-dialog-head h2 { margin: 4px 0 2px; color: var(--paper); font-size: 19px; font-weight: 640; letter-spacing: -0.015em; }
  .runtime-dialog-head p { margin: 0; color: var(--muted); font-size: 10px; line-height: 1.45; }
  .runtime-dialog-head > button { width: 34px; height: 34px; display: grid; place-items: center; border: 1px solid var(--line-bright); border-radius: 7px; color: #929ba4; background: #252a2f; cursor: pointer; }
  .runtime-dialog-head > button:hover:not(:disabled) { color: var(--text); background: #2c3136; }
  .runtime-dialog-head > button:disabled { opacity: 0.38; cursor: not-allowed; }
  .runtime-dialog-body { min-height: 0; padding: 18px; overflow-y: auto; scrollbar-color: #42484f #181b1f; }
  .library-section + .library-section { margin-top: 22px; padding-top: 18px; border-top: 1px solid var(--line); }
  .settings-view :global(.spin) { animation: spin 0.8s linear infinite; }
  @keyframes spin { to { transform: rotate(360deg); } }

  @media (max-width: 760px) {
    .settings-head { min-height: 72px; padding: 10px 12px; gap: 9px; }
    .settings-kicker { font-size: 7px; }
    .settings-head h2 { font-size: 13px; }
    .settings-scroll { padding: 14px 12px 22px; }
    .runtime-intro { grid-template-columns: 44px minmax(0, 1fr); }
    .runtime-intro-actions { grid-column: 1 / -1; width: 100%; flex-direction: row; align-items: center; justify-content: space-between; }
    .runtime-form, .path-facts, .inventory-list, .install-controls { grid-template-columns: 1fr; }
    .default-button { width: 100%; }
    .install-button { width: 100%; }
    .runtime-entry dl { grid-template-columns: 1fr; }
    .settings-actions { gap: 6px; }
    .settings-actions button { height: 34px; padding: 0 9px; font-size: 10px; }
    .runtime-dialog { width: calc(100vw - 20px); max-height: calc(100vh - 20px); }
    .runtime-dialog-shell { max-height: calc(100vh - 20px); }
    .runtime-dialog-head { grid-template-columns: 38px minmax(0, 1fr) 32px; padding: 12px; gap: 10px; }
    .runtime-dialog-head .runtime-icon { width: 38px; height: 38px; }
    .runtime-dialog-head p { display: none; }
    .runtime-dialog-body { padding: 14px 12px; }
  }
</style>
