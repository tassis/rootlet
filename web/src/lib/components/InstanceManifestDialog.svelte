<script lang="ts">
  import { onDestroy } from 'svelte';
  import { AlertTriangle, Download, FileUp, RefreshCw, Save, X } from '@lucide/svelte';
  import {
    bootstrapInstance,
    downloadInstanceExport,
    getInstanceExport,
    getInstanceConfiguration,
    getInstance,
    overwriteInstanceExport,
    type InstanceExportPreview,
    type BootstrapConfirmation,
    type InstanceBootstrapRequest
  } from '#lib/api/rootlet.ts';
  import type { ServerStatus } from '#lib/rootlet.ts';
  import { createDraftSession } from '#lib/onboarding-draft.js';

  let {
    mode,
    serverStatus,
    detectedManifest = false,
    onClose,
    onSaved
  }: {
    mode: 'import' | 'export';
    serverStatus: ServerStatus;
    detectedManifest?: boolean;
    onClose: () => void;
    onSaved: (confirmation?: BootstrapConfirmation) => Promise<void> | void;
  } = $props();

  let loading = $state(false);
  let exportSaving = $state(false);
  const session = createDraftSession({ kind: '' }, (next) => { flow = next; });
  let flow = $state.raw(session.state);
  const saving = $derived(exportSaving || flow.status === 'submitting' || flow.status === 'uncertain');
  let uploadGeneration = 0;
  let mounted = true;
  let error = $state('');
  let content = $state('');
  let exportPreview = $state.raw<InstanceExportPreview>();
  let confirmOverwrite = $state(false);
  const exampleDeclaration = 'schema_version=1\nkind="minecraft-java"\n[setup]\nmode="managed"\n[minecraft-java]\nversion="1.21.1"\nplatform="vanilla"\n[process.java]\njvm_args=[]\nargs=["nogui"]';
  const title = $derived(mode === 'export' ? 'Export instance.toml' : 'Initialize from instance.toml');
  onDestroy(() => { mounted = false; uploadGeneration++; session.dispose(); });

  function attachDialog(node: HTMLDialogElement) {
    node.showModal();
    if (mode === 'export') void loadExport();
    return () => node.close();
  }

  async function loadExport() {
    loading = true;
    error = '';
    try {
      const preview = await getInstanceExport();
      if (!mounted) return;
      exportPreview = preview;
      confirmOverwrite = false;
    } catch (cause) {
      if (mounted) error = cause instanceof Error ? cause.message : 'Unable to load export';
    } finally {
      loading = false;
    }
  }

  async function selectUpload(event: Event) {
    const file = (event.currentTarget as HTMLInputElement).files?.[0];
    const generation = ++uploadGeneration;
    if (!file || saving) return;
    try {
      const text = await file.text();
      if (mounted && generation === uploadGeneration && !saving) content = text;
    } catch (cause) {
      if (mounted && generation === uploadGeneration && !saving) error = cause instanceof Error ? cause.message : 'Unable to read uploaded declaration.';
    }
  }

  async function readAuthority(): Promise<BootstrapConfirmation | null> {
    const configuration = await getInstanceConfiguration();
    if (configuration.state === 'absent' && !configuration.exists) return null;
    if (configuration.state !== 'valid' || !configuration.exists) throw new Error('Local authority needs attention.');
    const refreshed = await getInstance().catch(() => undefined);
    return { configuration, readiness: refreshed?.readiness ?? null };
  }

  async function completed(confirmation: BootstrapConfirmation | undefined) {
    if (!confirmation) return;
    try { await onSaved(confirmation); onClose(); }
    catch { error = 'Initialization was saved. Refresh instance state; do not initialize again.'; }
  }

  async function adopt(request: InstanceBootstrapRequest) {
    uploadGeneration++;
    error = '';
    await completed(await session.submit(() => bootstrapInstance(request), readAuthority));
  }

  async function initialize() {
    if (!content.trim() || saving || serverStatus !== 'offline') return;
    await adopt({ source: 'upload', content });
  }

  async function initializeFromRoot() {
    if (!detectedManifest || saving || serverStatus !== 'offline') return;
    await adopt({ source: 'root' });
  }

  async function overwriteExport() {
    if (!exportPreview || !confirmOverwrite || saving || serverStatus !== 'offline') return;
    exportSaving = true;
    error = '';
    try {
      exportPreview = await overwriteInstanceExport({
        localRevision: exportPreview.localRevision,
        expectedDestinationExists: exportPreview.destinationExists,
        destinationRevision: exportPreview.destinationRevision,
        confirmOverwrite: true
      });
      await onSaved();
      onClose();
    } catch (cause) {
      error = cause instanceof Error ? cause.message : 'Unable to overwrite instance.toml';
    } finally {
      exportSaving = false;
    }
  }
</script>

<dialog {@attach attachDialog} aria-labelledby="manifest-dialog-title" oncancel={(event) => { event.preventDefault(); if (!saving) onClose(); }} onclick={(event) => { if (event.target === event.currentTarget && !saving) onClose(); }}>
  <div class="shell">
    <header>
      <div><span>PORTABLE INSTANCE DECLARATION</span><h2 id="manifest-dialog-title">{title}</h2><p>{mode === 'export' ? 'Export is generated from local authority.' : 'The declaration is adopted once. Later edits use local configuration.'}</p></div>
      <button type="button" aria-label="Close dialog" disabled={saving} onclick={onClose}><X size={17} /></button>
    </header>
    <div class="body">
      {#if error}<div class="message error" role="alert"><AlertTriangle size={16} /><span>{error}</span></div>{/if}
      {#if flow.error}<div class="message error" role="alert">{flow.error}</div>{/if}
      {#if flow.status === 'uncertain'}<button type="button" disabled={flow.checkingAuthority} onclick={async () => completed(await session.checkAuthority(readAuthority))}>Check instance state</button>{/if}
      {#if loading}
        <div class="loading" aria-live="polite"><RefreshCw size={18} /> Loading export</div>
      {:else if mode === 'export' && exportPreview}
        <div class="export-actions"><button type="button" onclick={() => downloadInstanceExport(exportPreview!)}><Download size={15} /> Download</button><span>{exportPreview.destinationExists ? 'instance.toml already exists in the Instance root.' : 'No instance.toml exists in the Instance root.'}</span></div>
        <pre>{exportPreview.content}</pre>
        <label class="confirm"><input type="checkbox" bind:checked={confirmOverwrite} /><span>I understand canonical export replaces comments, ordering, and formatting.</span></label>
      {:else if mode === 'import'}
        {#if detectedManifest}<div class="detected"><div><strong>Detected instance.toml</strong><span>Import the declaration already present in the Instance root.</span></div><button type="button" disabled={saving || serverStatus !== 'offline'} onclick={initializeFromRoot}>Import detected file</button></div>{/if}
        <label class="upload"><FileUp size={15} /> Choose instance.toml<input type="file" disabled={saving} accept=".toml,text/plain" onchange={selectUpload} /></label>
        <label class="declaration">Declaration<textarea rows="16" disabled={saving} bind:value={content} oninput={() => uploadGeneration++} placeholder={exampleDeclaration}></textarea></label>
      {/if}
    </div>
    <footer>
      <button type="button" class="secondary" disabled={saving} onclick={onClose}>Cancel</button>
      {#if mode === 'export'}
        <button type="button" class="primary" disabled={!exportPreview || !confirmOverwrite || saving || serverStatus !== 'offline'} onclick={overwriteExport}><Save size={14} /> Write instance.toml</button>
      {:else}
        <button type="button" class="primary" disabled={!content.trim() || saving || serverStatus !== 'offline'} onclick={initialize}><Save size={14} /> Initialize Instance</button>
      {/if}
    </footer>
  </div>
</dialog>

<style>
  dialog { width: min(780px, calc(100vw - 28px)); max-height: calc(100vh - 32px); padding: 0; border: 1px solid var(--line-strong); border-radius: 16px; background: var(--surface); color: var(--text); box-shadow: 0 24px 90px #000a; }
  dialog::backdrop { background: #06080dcc; backdrop-filter: blur(5px); } .shell { display: grid; max-height: calc(100vh - 34px); }
  header { display: flex; justify-content: space-between; gap: 18px; padding: 20px 22px; border-bottom: 1px solid var(--line); } header span { color: var(--accent); font-size: .67rem; font-weight: 800; letter-spacing: .13em; } h2 { margin: 4px 0; font-size: 1.12rem; } header p { margin: 0; color: var(--muted); font-size: .78rem; } header button { align-self: start; border: 0; background: transparent; color: var(--muted); cursor: pointer; }
  .body { min-height: 260px; padding: 20px 22px; overflow: auto; } .loading { display: flex; justify-content: center; gap: 8px; padding: 50px; color: var(--muted); }
  .message { display: flex; gap: 9px; align-items: flex-start; padding: 10px; border-radius: 8px; } .message span { flex: 1; } .error { color: var(--danger); background: #c9827014; }
  .export-actions { display: flex; align-items: center; flex-wrap: wrap; gap: 10px; margin-bottom: 14px; color: var(--muted); font-size: .76rem; } .detected { display: flex; align-items: center; justify-content: space-between; gap: 12px; margin-bottom: 14px; padding: 12px; border: 1px solid var(--accent); border-radius: 9px; background: #88a9c612; } .detected div { display: grid; gap: 3px; } .detected span { color: var(--muted); font-size: .73rem; }
  button, .upload { display: inline-flex; align-items: center; gap: 7px; padding: 8px 11px; border: 1px solid var(--line); border-radius: 8px; background: var(--surface-raised); color: var(--text); cursor: pointer; font-weight: 700; } .upload { width: fit-content; margin-bottom: 12px; } .upload input { display: none; }
  .declaration { display: grid; gap: 7px; color: var(--muted); font-size: .75rem; font-weight: 700; } textarea { width: 100%; box-sizing: border-box; padding: 12px; border: 1px solid var(--line); border-radius: 9px; background: #111417; color: var(--text); font: .76rem/1.5 ui-monospace, monospace; resize: vertical; }
  .confirm { display: flex; gap: 9px; align-items: flex-start; margin-top: 14px; color: var(--muted); font-size: .76rem; } .confirm input { margin-top: 2px; }
  pre { max-height: 320px; padding: 14px; overflow: auto; border: 1px solid var(--line); border-radius: 9px; background: #111417; color: var(--accent-strong); font-size: .73rem; white-space: pre-wrap; }
  footer { display: flex; justify-content: flex-end; gap: 9px; padding: 15px 22px; border-top: 1px solid var(--line); } footer button { border: 0; } .secondary { background: transparent; color: var(--muted); } .primary { background: var(--accent); color: #18232d; } button:disabled { opacity: .4; cursor: not-allowed; }
</style>
