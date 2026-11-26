<script lang="ts">
  import { onMount } from 'svelte';
  import { AlertTriangle, Check, RefreshCw, RotateCcw, Save, Search, SlidersHorizontal } from '@lucide/svelte';
  import {
    getServerSettings,
    saveServerSettings,
    type ServerSettingsDocument,
    type ServerSettingsUpdate,
    type SettingField
  } from '#lib/providers/minecraft.ts';

  let {
    serverStatus,
    onDirtyChange = () => {},
    onSaved = () => {}
  }: {
    serverStatus: string;
    onDirtyChange?: (dirty: boolean) => void;
    onSaved?: () => void;
  } = $props();

  const groupNames: Record<string, string> = {
    general: 'General',
    gameplay: 'Gameplay',
    network: 'Network',
    performance: 'Performance'
  };

  let exists = $state(false);
  let fields = $state<SettingField[]>([]);
  let properties = $state<Record<string, string>>({});
  let original = $state<Record<string, string>>({});
  let raw = $state('');
  let originalRaw = $state('');
  let revision = $state('');
  let mode = $state<'editor' | 'raw'>('editor');
  let unknownKeys = $state<string[]>([]);
  let modifiedAt = $state('');
  let query = $state('');
  let loading = $state(true);
  let saving = $state(false);
  let error = $state('');
  let notice = $state('');

  let editorDirty = $derived(fields.some((field) => properties[field.key] !== original[field.key]));
  let rawDirty = $derived(raw !== originalRaw);
  let dirty = $derived(mode === 'editor' ? editorDirty : rawDirty);
  let dirtyAny = $derived(editorDirty || rawDirty);
  let rconInvalid = $derived(mode === 'editor' && properties['enable-rcon'] === 'true' && !(properties['rcon.password'] ?? '').trim());
  let filteredFields = $derived(fields.filter((field) => {
    const needle = query.trim().toLowerCase();
    return !needle || `${field.label} ${field.key} ${field.description}`.toLowerCase().includes(needle);
  }));
  let visibleGroups = $derived(Object.keys(groupNames).filter((group) => filteredFields.some((field) => field.group === group)));

  function reportDirty() {
    onDirtyChange(fields.some((field) => properties[field.key] !== original[field.key]) || raw !== originalRaw);
  }

  onMount(() => {
    loadSettings();
    const warnBeforeUnload = (event: BeforeUnloadEvent) => {
      if (!dirtyAny) return;
      event.preventDefault();
      event.returnValue = '';
    };
    window.addEventListener('beforeunload', warnBeforeUnload);
    return () => {
      window.removeEventListener('beforeunload', warnBeforeUnload);
      onDirtyChange(false);
    };
  });

  async function loadSettings() {
    loading = true;
    error = '';
    try {
      applyResponse(await getServerSettings());
    } catch (cause) {
      error = cause instanceof Error ? cause.message : 'Unable to load server settings';
    } finally {
      loading = false;
    }
  }

  function applyResponse(response: ServerSettingsDocument) {
    exists = response.exists;
    fields = response.fields ?? [];
    properties = { ...response.properties };
    original = { ...response.properties };
    raw = response.raw ?? '';
    originalRaw = response.raw ?? '';
    revision = response.revision ?? '';
    unknownKeys = response.unknownKeys ?? [];
    modifiedAt = response.modifiedAt ?? '';
    onDirtyChange(false);
  }

  function setValue(key: string, value: string) {
    properties = { ...properties, [key]: value };
    notice = '';
    reportDirty();
  }

  function resetChanges() {
    if (mode === 'editor') properties = { ...original };
    else raw = originalRaw;
    error = '';
    notice = '';
    reportDirty();
  }

  async function saveSettings() {
    if (!dirty || saving || !exists || rconInvalid) return;
    const body: ServerSettingsUpdate = { revision };
    if (mode === 'raw') {
      body.raw = originalRaw.includes('\r\n') ? raw.replace(/\r?\n/g, '\r\n') : raw;
    } else {
      const changes: Record<string, string> = {};
      for (const field of fields) {
        if (properties[field.key] !== original[field.key]) changes[field.key] = properties[field.key];
      }
      body.properties = changes;
    }
    saving = true;
    error = '';
    notice = '';
    try {
      applyResponse(await saveServerSettings(body));
      onSaved();
      notice = serverStatus === 'offline'
        ? `${mode === 'raw' ? 'Raw document' : 'Settings'} saved. It will be used on the next start.`
        : `${mode === 'raw' ? 'Raw document' : 'Settings'} saved. Restart the server to apply it.`;
    } catch (cause) {
      error = cause instanceof Error ? cause.message : 'Unable to save server settings';
    } finally {
      saving = false;
    }
  }

</script>

<div class="settings-view">
  <div class="settings-head">
    <div>
      <div class="settings-kicker"><SlidersHorizontal size={14} /> SERVER.PROPERTIES</div>
      <h2>Server settings</h2>
      <p>{loading ? 'Loading configuration' : rconInvalid ? 'RCON password required' : dirtyAny ? 'Unsaved changes' : 'Changes are saved'}</p>
    </div>
    <div class="settings-actions">
      <button type="button" class="secondary" disabled={!dirty || saving || !exists} onclick={resetChanges}><RotateCcw size={14} /> Reset</button>
      <button type="button" class="primary" disabled={!dirty || saving || rconInvalid || !exists} onclick={saveSettings}>
        {#if saving}<RefreshCw size={14} class="spin" /> Saving{:else}<Save size={14} /> Save{/if}
      </button>
    </div>
  </div>

  {#if error}
    <div class="settings-message error"><AlertTriangle size={16} /><span>{error}</span></div>
  {/if}
  {#if notice}
    <div class="settings-message success"><Check size={16} /><span>{notice}</span></div>
  {/if}

  {#if loading}
    <div class="settings-state"><RefreshCw size={22} class="spin" /><span>Reading server.properties</span></div>
  {:else if !exists}
    <div class="settings-state missing">
      <AlertTriangle size={28} />
      <h3>server.properties has not been generated</h3>
      <p>Start the Minecraft server once. After it creates the file, return here to edit its settings.</p>
      <button type="button" onclick={loadSettings}><RefreshCw size={14} /> Check again</button>
    </div>
  {:else}
    <div class={['settings-scroll', { 'raw-mode': mode === 'raw' }]}>
      <div class="settings-tools">
        <label class={['settings-search', { disabled: mode === 'raw' }]}>
          <Search size={15} />
          <input bind:value={query} disabled={mode === 'raw'} placeholder={mode === 'raw' ? 'Search unavailable in Raw mode' : 'Search settings'} aria-label="Search server settings" />
        </label>
        <div class="mode-switch" aria-label="Settings mode">
          <button type="button" class={{ active: mode === 'editor' }} disabled={mode === 'raw' && dirtyAny} onclick={() => (mode = 'editor')}>Editor</button>
          <button type="button" class={{ active: mode === 'raw' }} disabled={mode === 'editor' && dirtyAny} onclick={() => (mode = 'raw')}>Raw</button>
        </div>
      </div>
      {#if mode === 'raw'}
        <div class="raw-editor-head">
          <div>
            <strong>Direct file editor</strong>
            <span>UTF-8 text is saved as written using the file's existing line endings. Invalid properties can prevent Minecraft from starting.</span>
          </div>
          <code>{new TextEncoder().encode(raw).length} bytes</code>
        </div>
        <textarea
          class="raw-editor"
          value={raw}
          spellcheck="false"
          aria-label="Raw server.properties"
          oninput={(event) => { raw = event.currentTarget.value; notice = ''; reportDirty(); }}
        ></textarea>
      {:else}
        <div class="settings-meta">
          <span>{fields.length} managed settings</span>
          <span>{unknownKeys.length} additional properties preserved</span>
          {#if modifiedAt}<span>Updated {new Date(modifiedAt).toLocaleString()}</span>{/if}
        </div>

        {#each visibleGroups as group (group)}
          <section class="settings-group">
            <div class="group-heading">
              <h3>{groupNames[group]}</h3>
              <span>{filteredFields.filter((field) => field.group === group).length}</span>
            </div>
              <div class="settings-grid">
                {#each filteredFields.filter((field) => field.group === group) as field (field.key)}
                {@const disabled = (field.key === 'rcon.port' || field.key === 'rcon.password') && properties['enable-rcon'] !== 'true'}
                <label class={['setting-field', { 'boolean-field': field.type === 'boolean', disabled }]}>
                  <span class="field-copy">
                    <strong>{field.label}</strong>
                    <code>{field.key}</code>
                    <small>{field.description}</small>
                  </span>
                  {#if field.type === 'boolean'}
                    <button
                      type="button"
                      class={['toggle', { on: properties[field.key] === 'true' }]}
                      aria-pressed={properties[field.key] === 'true'}
                      onclick={() => setValue(field.key, properties[field.key] === 'true' ? 'false' : 'true')}
                    ><span></span><b>{properties[field.key] === 'true' ? 'On' : 'Off'}</b></button>
                  {:else if field.type === 'select'}
                    <select value={properties[field.key]} disabled={disabled} onchange={(event) => setValue(field.key, event.currentTarget.value)}>
                      {#if !(field.options ?? []).some((option) => option.value === properties[field.key])}
                        <option value={properties[field.key]}>Unsupported current value: {properties[field.key]}</option>
                      {/if}
                      {#each field.options ?? [] as option (option.value)}<option value={option.value}>{option.label}</option>{/each}
                    </select>
                  {:else}
                    <input
                      type={field.type}
                      value={properties[field.key]}
                      disabled={disabled}
                      autocomplete={field.type === 'password' ? 'new-password' : undefined}
                      spellcheck={field.type === 'password' ? false : undefined}
                      min={field.min}
                      max={field.max}
                      oninput={(event) => setValue(field.key, event.currentTarget.value)}
                    />
                  {/if}
                </label>
              {/each}
            </div>
          </section>
        {/each}

        {#if visibleGroups.length === 0}
          <div class="settings-state compact"><Search size={22} /><span>No settings match “{query}”.</span></div>
        {/if}
      {/if}
    </div>

  {/if}
</div>

<style>
  .settings-view { flex: 1; min-height: 0; display: flex; flex-direction: column; background: #15181b; }
  .settings-head { min-height: 76px; padding: 12px 16px 12px 20px; display: grid; grid-template-columns: minmax(0, 1fr) auto; align-items: center; gap: 16px; border-bottom: 1px solid var(--line); background: rgba(255, 255, 255, 0.012); }
  .settings-kicker { display: flex; align-items: center; gap: 7px; color: var(--accent); font: 700 9px ui-monospace, monospace; letter-spacing: 0.08em; }
  .settings-head h2 { margin: 3px 0; color: var(--paper); font-size: 15px; font-weight: 660; letter-spacing: -0.01em; }
  .settings-head p { margin: 0; overflow: hidden; color: var(--subtle); font-size: 9px; text-overflow: ellipsis; white-space: nowrap; }
  .settings-actions { display: flex; align-items: center; gap: 8px; }
  .settings-actions button, .settings-state button { height: 36px; padding: 0 13px; display: flex; align-items: center; justify-content: center; gap: 7px; border: 1px solid var(--line-bright); border-radius: 7px; color: #b7bec6; background: #252a2f; cursor: pointer; font-size: 11px; font-weight: 680; white-space: nowrap; }
  .settings-actions button.primary { color: #18232d; border-color: transparent; background: var(--accent); }
  .settings-actions button:disabled { opacity: 0.38; cursor: not-allowed; }
  .settings-tools { width: 100%; margin-bottom: 14px; display: flex; align-items: center; justify-content: flex-end; gap: 10px; }
  .mode-switch { flex: 0 0 auto; height: 38px; padding: 3px; display: flex; border: 1px solid var(--line-bright); border-radius: 8px; background: #15181b; }
  .mode-switch button { min-width: 62px; padding: 0 11px; border: 0; border-radius: 5px; color: #747d86; background: transparent; cursor: pointer; font: 680 10px ui-monospace, monospace; }
  .mode-switch button.active { color: #d9e5ef; background: rgba(91, 128, 160, 0.28); box-shadow: inset 0 0 0 1px rgba(136, 169, 198, 0.16); }
  .mode-switch button:disabled { opacity: 0.42; cursor: not-allowed; }
  .settings-search { width: 240px; height: 38px; padding: 0 11px; display: flex; align-items: center; gap: 8px; border: 1px solid var(--line-bright); border-radius: 7px; color: var(--subtle); background: #1c2024; }
  .settings-search:focus-within { color: var(--accent); border-color: rgba(136, 169, 198, 0.45); }
  .settings-search.disabled { opacity: 0.42; }
  .settings-search input { min-width: 0; width: 100%; border: 0; outline: 0; color: var(--text); background: transparent; font-size: 11px; }
  .settings-message { margin: 12px 18px 0; padding: 10px 12px; display: flex; align-items: center; gap: 9px; border: 1px solid; border-radius: 7px; font-size: 11px; }
  .settings-message.error { color: #e0aa9b; border-color: rgba(201, 130, 112, 0.3); background: rgba(125, 70, 57, 0.12); }
  .settings-message.success { color: #b3d49a; border-color: rgba(139, 174, 106, 0.28); background: rgba(83, 117, 60, 0.12); }
  .settings-scroll { flex: 1; min-height: 0; padding: 18px 20px 26px; overflow-y: auto; scrollbar-color: #42484f #15181b; }
  .settings-scroll.raw-mode { display: flex; flex-direction: column; gap: 10px; overflow: hidden; }
  .settings-scroll.raw-mode .settings-tools { flex: 0 0 auto; }
  .raw-editor-head { display: flex; align-items: center; justify-content: space-between; gap: 16px; }
  .raw-editor-head > div { min-width: 0; display: flex; flex-direction: column; gap: 3px; }
  .raw-editor-head strong { color: #d2d7dc; font-size: 11px; }
  .raw-editor-head span { color: #bd8879; font-size: 9px; line-height: 1.4; }
  .raw-editor-head code { flex: 0 0 auto; color: var(--subtle); font: 9px ui-monospace, monospace; }
  .raw-editor { flex: 1; min-height: 0; width: 100%; padding: 14px 16px; resize: none; border: 1px solid var(--line-bright); border-radius: 7px; outline: 0; color: #c7d0d8; background: #101215; font: 11px/1.65 ui-monospace, SFMono-Regular, Menlo, Consolas, monospace; tab-size: 2; white-space: pre; overflow: auto; scrollbar-color: #42484f #101215; }
  .raw-editor:focus { border-color: rgba(136, 169, 198, 0.5); }
  .settings-meta { margin-bottom: 18px; display: flex; flex-wrap: wrap; gap: 8px; color: var(--subtle); font: 550 9px ui-monospace, monospace; }
  .settings-meta span { padding: 5px 8px; border: 1px solid var(--line); border-radius: 10px; background: rgba(255, 255, 255, 0.018); }
  .settings-group + .settings-group { margin-top: 24px; }
  .group-heading { margin-bottom: 10px; padding-bottom: 8px; display: flex; align-items: center; justify-content: space-between; border-bottom: 1px solid var(--line); }
  .group-heading h3 { margin: 0; color: #cfd5db; font-size: 12px; font-weight: 680; letter-spacing: 0.02em; }
  .group-heading span { color: var(--subtle); font: 650 9px ui-monospace, monospace; }
  .settings-grid { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 9px; }
  .setting-field { min-width: 0; min-height: 118px; padding: 13px; display: flex; flex-direction: column; justify-content: space-between; gap: 12px; border: 1px solid var(--line); border-radius: 8px; background: #1c2024; }
  .setting-field.boolean-field { min-height: 104px; flex-direction: row; align-items: center; }
  .setting-field.disabled { opacity: 0.52; }
  .field-copy { min-width: 0; display: grid; grid-template-columns: auto 1fr; gap: 3px 8px; align-items: baseline; }
  .field-copy strong { color: #d9dde2; font-size: 11px; font-weight: 640; }
  .field-copy code { overflow: hidden; color: #68727c; font: 9px ui-monospace, monospace; text-overflow: ellipsis; white-space: nowrap; }
  .field-copy small { grid-column: 1 / -1; color: #828b94; font-size: 10px; line-height: 1.45; }
  .setting-field > input, .setting-field select { width: 100%; height: 34px; padding: 0 10px; border: 1px solid var(--line-bright); border-radius: 6px; outline: 0; color: #dce1e6; background: #15181b; font: 11px ui-monospace, monospace; }
  .setting-field > input:focus, .setting-field select:focus { border-color: rgba(136, 169, 198, 0.55); }
  .toggle { flex: 0 0 auto; width: 70px; height: 32px; padding: 3px 7px 3px 4px; display: flex; align-items: center; justify-content: space-between; border: 1px solid var(--line-bright); border-radius: 16px; color: #7d858e; background: #15181b; cursor: pointer; }
  .toggle span { width: 24px; height: 24px; border-radius: 50%; background: #555d65; transition: 140ms ease; }
  .toggle b { font: 700 9px ui-monospace, monospace; text-transform: uppercase; }
  .toggle.on { flex-direction: row-reverse; color: #a9c98b; border-color: rgba(139, 174, 106, 0.3); background: rgba(83, 117, 60, 0.1); }
  .toggle.on span { background: #8bae6a; }
  .settings-state { flex: 1; padding: 30px; display: flex; flex-direction: column; align-items: center; justify-content: center; gap: 10px; color: var(--muted); text-align: center; }
  .settings-state.missing :global(svg) { color: #bd8879; }
  .settings-state h3 { margin: 4px 0 0; color: var(--paper); font-size: 18px; font-weight: 600; }
  .settings-state p { max-width: 470px; margin: 0 0 10px; color: var(--muted); font-size: 11px; line-height: 1.6; }
  .settings-state.compact { min-height: 220px; }
  .settings-view :global(.spin) { animation: spin 0.8s linear infinite; }
  @keyframes spin { to { transform: rotate(360deg); } }

  @media (max-width: 680px) {
    .settings-head { min-height: 72px; padding: 10px 12px; gap: 9px; }
    .settings-kicker { font-size: 7px; }
    .settings-head h2 { font-size: 13px; }
    .settings-actions { gap: 6px; }
    .settings-actions button { height: 34px; padding: 0 9px; font-size: 10px; }
    .settings-tools { align-items: stretch; flex-direction: column; }
    .mode-switch button { flex: 1; }
    .settings-search { width: 100%; }
    .settings-scroll { padding: 14px 12px 20px; }
    .settings-grid { grid-template-columns: 1fr; }
  }
</style>
