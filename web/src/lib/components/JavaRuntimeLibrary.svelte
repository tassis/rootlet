<script lang="ts">
  import { onDestroy, onMount } from 'svelte';
  import { AlertTriangle, Check, Download, HardDrive, RefreshCw, ShieldCheck, X } from '@lucide/svelte';
  import { getJavaCatalog, getJavaInventory, installJavaRuntime, type JavaCatalog, type JavaInventory } from '#lib/api/rootlet.ts';

  let { onClose, onInventoryChanged, onInstalled, onBusyChange }: {
    onClose: () => void;
    onInventoryChanged?: (inventory: JavaInventory) => void;
    onInstalled?: () => Promise<void> | void;
    onBusyChange?: (busy: boolean) => void;
  } = $props();
  const uid = $props.id();
  let dialog: HTMLDialogElement;
  let disposed = false;
  let inventory = $state.raw<JavaInventory>();
  let inventoryLoading = $state(true);
  let inventoryError = $state('');
  let catalog = $state.raw<JavaCatalog>();
  let catalogLoading = $state(true);
  let catalogError = $state('');
  let selectedMajor = $state('');
  let installing = $state(false);
  let installError = $state('');
  let installNotice = $state('');
  const majors = $derived([...(catalog?.availableReleases ?? [])].sort((left, right) => right - left));

  onMount(() => { void loadInventory(); void loadCatalog(); });
  onDestroy(() => { disposed = true; onBusyChange?.(false); });

  function attachDialog(node: HTMLDialogElement) {
    dialog = node;
    node.showModal();
    return () => node.close();
  }
  function close() { if (!installing) dialog.close(); }

  async function loadInventory() {
    inventoryLoading = true;
    inventoryError = '';
    try {
      const result = await getJavaInventory();
      if (!disposed) { inventory = result; onInventoryChanged?.(result); }
    } catch (cause) {
      if (!disposed) inventoryError = cause instanceof Error ? cause.message : 'Unable to scan Java runtimes';
    } finally { if (!disposed) inventoryLoading = false; }
  }

  async function loadCatalog() {
    catalogLoading = true;
    catalogError = '';
    try {
      const result = await getJavaCatalog();
      if (disposed) return;
      catalog = result;
      if (!selectedMajor || !result.availableReleases.includes(Number(selectedMajor))) {
        selectedMajor = String(result.mostRecentLts || result.availableLtsReleases.at(-1) || result.availableReleases.at(-1) || '');
      }
    } catch (cause) {
      if (!disposed) catalogError = cause instanceof Error ? cause.message : 'Unable to load the Temurin catalog';
    } finally { if (!disposed) catalogLoading = false; }
  }

  async function installRuntime() {
    const major = Number(selectedMajor);
    if (!Number.isInteger(major) || major <= 0 || installing || inventoryLoading) return;
    installing = true;
    onBusyChange?.(true);
    installError = '';
    installNotice = '';
    try {
      await installJavaRuntime(major);
      if (disposed) return;
      installNotice = `Temurin ${major} was downloaded, verified, and installed.`;
      await loadInventory();
      try { await onInstalled?.(); }
      catch { if (!disposed) installNotice += ' Refresh the Instance to update readiness.'; }
    } catch (cause) {
      if (!disposed) installError = cause instanceof Error ? cause.message : `Unable to install Temurin ${major}`;
    } finally {
      if (!disposed) { installing = false; onBusyChange?.(false); }
    }
  }
</script>

<dialog {@attach attachDialog} class="runtime-dialog" aria-labelledby={`${uid}-title`}
  onclose={onClose} oncancel={(event) => { if (installing) event.preventDefault(); }}
  onclick={(event) => { if (event.target === event.currentTarget) close(); }}>
  <div class="shell">
    <header>
      <div class="runtime-icon"><HardDrive size={22} /></div>
      <div><span>MANAGED JAVA</span><h2 id={`${uid}-title`}>Runtime library</h2><p>Inspect local Java installations or add a verified Temurin runtime.</p></div>
      <button type="button" class="close" aria-label="Close runtime library" disabled={installing} onclick={close}><X size={17} /></button>
    </header>
    <div class="body">
      {#if installNotice}<div class="message success" role="status"><Check size={16} /><span>{installNotice}</span></div>{/if}
      <section>
        <div class="section-heading"><div><span>01</span><h3>Runtime inventory</h3></div>
          <button type="button" disabled={inventoryLoading || installing} onclick={loadInventory}><RefreshCw size={13} class={inventoryLoading ? 'spin' : ''} /> {inventoryLoading ? 'Scanning' : 'Scan / Refresh'}</button>
        </div>
        {#if inventoryError}
          <div class="inline-state error" role="alert"><AlertTriangle size={17} /><div><strong>Runtime scan failed</strong><p>{inventoryError}</p></div><button type="button" disabled={installing} onclick={loadInventory}>Retry scan</button></div>
        {:else if inventoryLoading}
          <div class="inline-state" role="status"><RefreshCw size={17} class="spin" /><div><strong>Scanning local Java runtimes</strong><p>Checking the managed library and machine Java locations.</p></div></div>
        {:else if !inventory?.runtimes.length}
          <div class="inline-state"><HardDrive size={17} /><div><strong>No Java runtimes found</strong><p>Install Temurin below or add Java to this machine, then scan again.</p></div></div>
        {:else}
          <div class="inventory-list">
            {#each inventory.runtimes as runtime (runtime.id)}
              <article class={['runtime-entry', { invalid: !runtime.valid }]}>
                <div class="runtime-entry-head"><div><span class={{ managed: runtime.source === 'managed' }}>{runtime.source}</span><strong title={runtime.displayName}>{runtime.displayName}</strong></div><small class={{ valid: runtime.valid }}>{runtime.valid ? 'READY' : 'INVALID'}</small></div>
                <dl><div><dt>Vendor</dt><dd title={runtime.vendor || 'Unknown'}>{runtime.vendor || 'Unknown'}</dd></div><div><dt>Version</dt><dd title={`${runtime.version || 'Unknown'}${runtime.major ? ` (Java ${runtime.major})` : ''}`}>{runtime.version || 'Unknown'}{runtime.major ? ` (Java ${runtime.major})` : ''}</dd></div><div><dt>Architecture</dt><dd title={runtime.architecture || 'Unknown'}>{runtime.architecture || 'Unknown'}</dd></div></dl>
                {#if runtime.unavailableReason}<p class="runtime-error"><AlertTriangle size={13} /> {runtime.unavailableReason === 'probe-failed' ? 'Runtime validation failed. Rescan or reinstall this Java runtime.' : 'This Java runtime is unavailable.'}</p>{/if}
                {#if runtime.installedRelease && runtime.availableRelease && runtime.installedRelease.releaseName !== runtime.availableRelease.releaseName}<p class="update-note">A newer Temurin {runtime.major} release is available. Installing that major again replaces the managed slot.</p>{/if}
              </article>
            {/each}
          </div>
        {/if}
      </section>
      <section>
        <div class="section-heading"><div><span>02</span><h3>Install Temurin</h3></div><small>ADOPTIUM</small></div>
        <div class="install-card">
          <div class="install-copy"><div class="runtime-icon"><Download size={22} /></div><div><strong>Verified managed runtime</strong><p>Rootlet downloads the platform package over HTTPS, verifies its SHA-256 checksum, extracts it safely, and atomically activates the selected major.</p></div></div>
          {#if catalogError}
            <div class="inline-state catalog-state error" role="alert"><AlertTriangle size={16} /><div><strong>Temurin catalog unavailable</strong><p>{catalogError} Local runtime scanning remains available offline.</p></div><button type="button" disabled={installing || catalogLoading} onclick={loadCatalog}>Retry catalog</button></div>
          {:else}
            <div class="install-controls"><label>Release line<select bind:value={selectedMajor} disabled={catalogLoading || installing || !majors.length}>{#each majors as major (major)}<option value={String(major)}>Java {major}{catalog?.availableLtsReleases.includes(major) ? ' · LTS' : ''}</option>{/each}</select></label>
              <button type="button" class="primary" disabled={catalogLoading || inventoryLoading || !selectedMajor || installing} onclick={installRuntime}>{#if installing}<RefreshCw size={14} class="spin" /> Installing Temurin {selectedMajor}{:else}<ShieldCheck size={14} /> Install / Reinstall{/if}</button>
            </div>
            {#if catalogLoading}<p class="catalog-loading" role="status"><RefreshCw size={13} class="spin" /> Loading available Temurin releases</p>{/if}
          {/if}
          {#if installError}<p class="runtime-error install-error" role="alert">{installError}</p>{/if}
          {#if installing}<p class="install-pending" role="status">The request stays open while the package downloads, verifies, and installs. Runtime and directory controls are temporarily disabled.</p>{/if}
        </div>
      </section>
    </div>
  </div>
</dialog>

<style>
  .runtime-dialog { width: min(860px, calc(100vw - 32px)); max-width: none; max-height: min(820px, calc(100vh - 32px)); padding: 0; overflow: hidden; border: 1px solid var(--line-bright); border-radius: 11px; color: var(--text); background: #181b1f; box-shadow: 0 24px 80px #0008; }
  dialog::backdrop { background: #07090bb8; backdrop-filter: blur(3px); }
  .shell { max-height: min(820px, calc(100vh - 32px)); display: flex; flex-direction: column; }
  header { flex: 0 0 auto; min-height: 82px; padding: 14px 16px; display: grid; grid-template-columns: 44px minmax(0, 1fr) 34px; align-items: center; gap: 13px; border-bottom: 1px solid var(--line); background: linear-gradient(115deg, #4d6f8b21, #ffffff03 62%); }
  header span { color: var(--accent); font: 700 8px ui-monospace, monospace; letter-spacing: .08em; } h2 { margin: 4px 0 2px; color: var(--paper); font-size: 19px; font-weight: 640; letter-spacing: -.015em; } header p { margin: 0; color: var(--muted); font-size: 10px; line-height: 1.45; }
  button { display: inline-flex; align-items: center; justify-content: center; gap: 6px; padding: 6px 10px; border: 1px solid var(--line-bright); border-radius: 6px; color: #aeb7bf; background: #22272b; cursor: pointer; font: 650 10px ui-monospace, monospace; }
  button:disabled, select:disabled { opacity: .42; cursor: not-allowed; } .close { width: 34px; height: 34px; padding: 0; }
  .body { min-height: 0; padding: 18px; overflow-y: auto; scrollbar-color: #42484f #181b1f; } section + section { margin-top: 22px; padding-top: 18px; border-top: 1px solid var(--line); }
  .runtime-icon { width: 44px; height: 44px; display: grid; place-items: center; border: 1px solid #88a9c63d; border-radius: 9px; color: #abc2d6; background: #5b80a01c; }
  .section-heading { margin-bottom: 10px; display: flex; align-items: center; justify-content: space-between; gap: 14px; } .section-heading > div { display: flex; align-items: center; gap: 9px; } .section-heading span { width: 24px; color: #66717b; font: 700 9px ui-monospace, monospace; } h3 { margin: 0; color: #cfd5db; font-size: 13px; font-weight: 680; } .section-heading small { color: var(--subtle); font: 600 9px ui-monospace, monospace; }
  .message, .inline-state { padding: 14px; display: flex; align-items: center; gap: 11px; border: 1px solid var(--line); border-radius: 8px; color: #82909b; background: #1b1f23; font-size: 11px; } .message { margin-bottom: 12px; } .success { color: #b3d49a; border-color: #8bae6a47; background: #53773c1f; } .error { color: #cf998a; border-color: #c9827047; background: #7d46391a; }
  .inline-state > div { min-width: 0; } .inline-state strong { color: #c8d0d7; font-size: 11px; } .inline-state p { margin: 4px 0 0; color: #7b858e; font-size: 10px; line-height: 1.5; } .inline-state button { margin-left: auto; flex-shrink: 0; }
  .inventory-list { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 9px; } .runtime-entry { min-width: 0; padding: 13px; border: 1px solid var(--line); border-radius: 8px; background: #1b1f23; } .runtime-entry.invalid { border-color: #c9827040; }
  .runtime-entry-head, .runtime-entry-head > div { display: flex; align-items: center; gap: 8px; } .runtime-entry-head { align-items: flex-start; justify-content: space-between; gap: 10px; } .runtime-entry-head > div { min-width: 0; } .runtime-entry-head span { padding: 3px 5px; border: 1px solid #9fa6ac3d; border-radius: 10px; color: #9aa3ab; font: 700 7px ui-monospace, monospace; text-transform: uppercase; } .runtime-entry-head span.managed { color: #abc2d6; border-color: #88a9c647; background: #4d6f8b1f; } .runtime-entry-head strong { overflow: hidden; color: #d2d8dd; font-size: 11px; text-overflow: ellipsis; white-space: nowrap; } .runtime-entry-head small { color: #c58f80; font: 700 8px ui-monospace, monospace; } .runtime-entry-head small.valid { color: #a8c88b; }
  dl { margin: 12px 0 0; display: grid; grid-template-columns: 1fr 1fr; gap: 9px; } dl > div { min-width: 0; } dt { margin-bottom: 4px; color: #66717b; font: 650 8px ui-monospace, monospace; text-transform: uppercase; } dd { margin: 0; overflow: hidden; color: #aab4bc; font: 9px ui-monospace, monospace; text-overflow: ellipsis; white-space: nowrap; }
  .runtime-error, .update-note, .install-pending, .catalog-loading { margin: 11px 0 0; display: flex; align-items: flex-start; gap: 6px; color: #c99182; font-size: 10px; line-height: 1.5; } .update-note { color: #aebd8c; } .runtime-error :global(svg) { flex-shrink: 0; }
  .install-card { overflow: hidden; border: 1px solid var(--line); border-radius: 9px; background: #1b1f23; } .install-copy { padding: 14px 16px; display: grid; grid-template-columns: 44px minmax(0, 1fr); align-items: center; gap: 13px; border-bottom: 1px solid var(--line); background: linear-gradient(115deg, #53773c1a, transparent 62%); } .install-copy strong { color: #d4dadd; font-size: 11px; } .install-copy p { margin: 5px 0 0; color: #818b94; font-size: 10px; line-height: 1.55; }
  .catalog-state { margin: 14px; } .install-controls { padding: 14px 16px; display: grid; grid-template-columns: minmax(180px, .5fr) auto; align-items: end; gap: 12px; } label { display: flex; flex-direction: column; gap: 8px; color: #d5dbe0; font-size: 11px; font-weight: 660; } select { height: 38px; min-width: 0; padding: 0 10px; border: 1px solid var(--line-bright); border-radius: 6px; color: #e0e5e9; background: #15181b; font: 11px ui-monospace, monospace; } .primary { height: 38px; border: 0; color: #18232d; background: var(--accent); font-weight: 700; }
  .install-error, .install-pending, .catalog-loading { margin: 0 16px 14px; } .install-pending { color: #9eabb5; } .catalog-loading { color: #82909b; }
  :global(.runtime-dialog .spin) { animation: spin .8s linear infinite; } @keyframes spin { to { transform: rotate(360deg); } }
  @media (max-width: 760px) { .runtime-dialog { width: calc(100vw - 20px); max-height: calc(100vh - 20px); } .shell { max-height: calc(100vh - 20px); } header { grid-template-columns: 38px minmax(0, 1fr) 32px; padding: 12px; gap: 10px; } header .runtime-icon { width: 38px; height: 38px; } header p { display: none; } .body { padding: 14px 12px; } .inventory-list, .install-controls, dl { grid-template-columns: 1fr; } .inline-state { flex-wrap: wrap; } }
</style>
