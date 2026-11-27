<script lang="ts">
  import { AlertTriangle, Box, Check, CircleDashed, Cpu, Gamepad2, MemoryStick, Minus, RefreshCw, X } from '@lucide/svelte';
  import type { Instance, PreparationPlanStep, PreparationStep, PreparationProgress, Runtime } from '#lib/rootlet.ts';

  let {
    instance,
    runtime,
    progress,
    preparing,
    onClose,
    onPrepare
  }: {
    instance: Instance;
    runtime: Runtime;
    progress: PreparationProgress | null;
    preparing: boolean;
    onClose: () => void;
    onPrepare: () => Promise<boolean>;
  } = $props();

  let submitting = $state(false);
  let completed = $state(false);
  const busy = $derived(submitting || preparing || runtime.status === 'preparing');
  const failed = $derived(instance.deployment.state === 'failed');
  const javaLaunch = $derived(instance.driver.id === 'minecraft-java' || ['managed', 'jar', 'argfile'].includes(instance.launch.type || ''));
  const game = $derived(instance.deployment.version ? `Minecraft ${instance.deployment.version}` : instance.driver.label || 'Instance');
  const platform = $derived(platformLabel(instance.deployment.platform || instance.driver.id || 'custom'));
  const memory = $derived(instance.launch.initialMemory || instance.launch.maximumMemory
    ? `${instance.launch.initialMemory || 'Default'} → ${instance.launch.maximumMemory || 'Default'}`
    : 'Runtime default');
  const javaVersion = $derived(instance.launch.javaVersion ? `Java ${instance.launch.javaVersion}` : 'Resolved during preparation');
  const progressPercent = $derived(busy && progress?.state !== 'running' ? 0 : progress?.percent ?? 0);
  const finalProgressUnavailable = $derived(completed && progress?.state !== 'succeeded');
  const indeterminateProgress = $derived(finalProgressUnavailable || (busy && (!progress || progressPercent <= 0)));
  const planBlocked = $derived(instance.preparationPlan.some((step) => step.decision === 'blocked'));
  const visiblePlan = $derived.by((): Array<PreparationPlanStep | PreparationStep> => {
    if (progress?.state === 'running' && runtime.status === 'preparing') return progress.steps;
    if (progress && completed && progress.state === 'succeeded') return progress.steps;
    if (progress && failed && progress.state === 'failed' && !busy) return progress.steps;
    return instance.preparationPlan;
  });
  const currentAction = $derived(completed
    ? progress?.state === 'succeeded' ? progress.currentAction : 'Preparation complete'
    : progress?.state === 'running'
    ? progress.currentAction
    : submitting
      ? 'Starting preparation'
      : progress?.state === 'failed'
        ? progress.currentAction
        : 'Preparing Instance');

  function attachDialog(node: HTMLDialogElement) {
    node.showModal();
    return () => node.close();
  }

  function quoteArgument(value: string) {
    return /\s|["']/.test(value) ? JSON.stringify(value) : value;
  }

  function platformLabel(value: string) {
    if (value === 'neoforge') return 'NeoForge';
    if (value === 'minecraft-java') return 'Minecraft Java';
    if (value === 'generic-server') return 'Generic server';
    return value[0].toUpperCase() + value.slice(1);
  }

  function commandPreview() {
    if (!javaLaunch) {
      const target = instance.launch.type === 'script' ? '<platform script>' : '<executable>';
      return [target, ...instance.launch.serverArgs].map(quoteArgument).join(' ');
    }
    const command = ['java'];
    command.push(...instance.launch.jvmArgs);
    if (instance.launch.initialMemory) command.push(`-Xms${instance.launch.initialMemory}`);
    if (instance.launch.maximumMemory) command.push(`-Xmx${instance.launch.maximumMemory}`);
    if (instance.deployment.mode === 'managed' || instance.launch.type === 'managed') {
      command.push('<managed launch target>');
    } else if (instance.launch.type === 'jar') {
      command.push('-jar', '<server.jar>');
    } else {
      command.push('<generated launch target>');
    }
    command.push(...instance.launch.serverArgs);
    return command.map(quoteArgument).join(' ');
  }

  function stepState(step: PreparationPlanStep | PreparationStep) {
    return 'state' in step ? step.state : step.decision === 'blocked' ? 'blocked' : step.decision === 'skip' ? 'skipped' : 'pending';
  }

  function formatBytes(value: number) {
    if (value < 1024) return `${value} B`;
    if (value < 1024 * 1024) return `${(value / 1024).toFixed(1)} KiB`;
    return `${(value / (1024 * 1024)).toFixed(1)} MiB`;
  }

  function stepDetail(step: PreparationPlanStep | PreparationStep) {
    if ('state' in step && step.unit === 'bytes' && step.total) {
      return `${formatBytes(step.completed ?? 0)} / ${formatBytes(step.total)} · ${step.detail}`;
    }
    return step.detail;
  }

  function closeDialog() {
    if (!busy) onClose();
  }

  async function prepare() {
    if (busy || planBlocked || runtime.status !== 'offline') return;
    submitting = true;
    completed = false;
    try {
      completed = await onPrepare();
    } finally {
      submitting = false;
    }
  }
</script>

<dialog
  {@attach attachDialog}
  aria-labelledby="preparation-preview-title"
  oncancel={(event) => { if (busy) event.preventDefault(); else closeDialog(); }}
  onclick={(event) => { if (event.target === event.currentTarget) closeDialog(); }}
>
  <div class="shell">
    <header>
      <div class="mark"><Box size={21} /></div>
       <div><span>INSTANCE SETUP</span><h2 id="preparation-preview-title">{completed ? 'Preparation complete' : failed ? 'Retry preparation' : 'Review preparation'}</h2><p>{completed ? 'Review the completed operations, then close this dialog when you are ready.' : 'Confirm the artifacts and runtime Rootlet will prepare. This does not start the server.'}</p></div>
      <button type="button" class="close" aria-label="Close preparation preview" disabled={busy} onclick={closeDialog}><X size={17} /></button>
    </header>

    <div class="body">
      {#if busy || completed || (failed && progress?.state === 'failed')}
        <section class="progress" aria-live="polite">
          <div><RefreshCw size={16} class={busy ? 'spin' : undefined} /><strong>{currentAction}</strong><b>{finalProgressUnavailable ? 'COMPLETE' : indeterminateProgress ? 'IN PROGRESS' : `${progressPercent}%`}</b></div>
          <div class={['progress-track', { indeterminate: indeterminateProgress && busy }]} role="progressbar" aria-label="Instance preparation progress" aria-valuemin="0" aria-valuemax="100" aria-valuenow={indeterminateProgress ? undefined : progressPercent} aria-valuetext={finalProgressUnavailable ? 'Preparation complete; final progress snapshot unavailable' : indeterminateProgress ? `${currentAction} — progress is not yet measurable` : `${progressPercent}% — ${currentAction}`}>
            <span style:--progress={indeterminateProgress ? undefined : `${progressPercent}%`}></span>
          </div>
          <p>This percentage comes from completed backend operations and measured transfer bytes. It may stay at one value during verification, extraction, or installer work.</p>
        </section>
      {/if}

      {#if instance.deployment.preparationError}<div class="message error" role="alert"><AlertTriangle size={16} /><span>{instance.deployment.preparationError}</span></div>{/if}

      <section class="identity">
        <div class="identity-icon"><Gamepad2 size={21} /></div>
        <div><span>GAME & PLATFORM</span><strong>{game}</strong><small>{platform}</small></div>
        <span class="mode">{instance.deployment.mode || 'managed'}</span>
      </section>

      <dl class="facts">
        {#if javaLaunch}
          <div><dt><MemoryStick size={13} /> Memory</dt><dd>{memory}</dd></div>
          <div><dt><Cpu size={13} /> Java version</dt><dd>{javaVersion}</dd></div>
        {:else}
          <div><dt><Cpu size={13} /> Launch family</dt><dd>{instance.launch.type || 'process'}</dd></div>
          <div><dt><Box size={13} /> Setup mode</dt><dd>{instance.deployment.mode || 'hook'}</dd></div>
        {/if}
      </dl>

      <section class="command-review">
        <span>COMMAND PREVIEW</span>
        <code>{commandPreview()}</code>
        <p>The generated target stays owned by Rootlet. Provider URLs, cache paths, and host executable paths are not exposed.</p>
      </section>

      <section class="plan">
        <span>PREPARATION PLAN</span>
        {#each visiblePlan as step (step.id)}
          {@const state = stepState(step)}
          <div class={['plan-step', { active: state === 'running', muted: state === 'skipped', blocked: step.decision === 'blocked' }]}>
            {#if state === 'completed'}<Check size={14} />
            {:else if state === 'running'}<RefreshCw size={14} class="spin" />
            {:else if state === 'skipped'}<Minus size={14} />
            {:else if state === 'failed' || state === 'blocked'}<AlertTriangle size={14} />
            {:else}<CircleDashed size={14} />{/if}
            <p><strong>{step.label}</strong><small>{stepDetail(step)}</small></p>
            <em>{state === 'failed' ? 'FAILED' : step.decision === 'blocked' ? 'BLOCKED' : state === 'skipped' ? 'SKIP' : step.decision === 'conditional' ? 'IF NEEDED' : state === 'completed' ? 'DONE' : state === 'running' ? 'NOW' : 'RUN'}</em>
          </div>
        {/each}
      </section>

    </div>

    <footer>
      {#if completed}
        <button type="button" class="primary" onclick={closeDialog}><Check size={14} /> Done</button>
      {:else}
        <button type="button" class="secondary" disabled={busy} onclick={closeDialog}>Cancel</button>
        <button type="button" class="primary" disabled={busy || planBlocked || runtime.status !== 'offline'} onclick={prepare}>
          {#if busy}<RefreshCw size={14} class="spin" /> Preparing…{:else}<Box size={14} /> {failed ? 'Retry preparation' : 'Prepare Instance'}{/if}
        </button>
      {/if}
    </footer>
  </div>
</dialog>

<style>
  dialog { width: min(720px, calc(100vw - 28px)); max-height: calc(100vh - 32px); padding: 0; overflow: hidden; border: 1px solid var(--line-strong); border-radius: 16px; background: var(--surface); color: var(--text); box-shadow: 0 24px 90px #000c; }
  dialog::backdrop { background: #06080ddd; backdrop-filter: blur(6px); }
  .shell { display: grid; grid-template-rows: auto minmax(0, 1fr) auto; max-height: calc(100vh - 34px); }
  header { display: grid; grid-template-columns: auto 1fr auto; align-items: start; gap: 13px; padding: 20px 22px; border-bottom: 1px solid var(--line); }
  .mark, .identity-icon { display: grid; place-items: center; width: 42px; height: 42px; border-radius: 11px; color: var(--accent); background: #88a9c61a; }
  header span, .identity span, .command-review > span, .plan > span { color: var(--accent); font-size: .64rem; font-weight: 800; letter-spacing: .12em; }
  h2 { margin: 3px 0; font-size: 1.14rem; } header p { margin: 0; color: var(--muted); font-size: .76rem; line-height: 1.5; }
  .close { align-self: start; padding: 5px; border: 0; background: transparent; color: var(--muted); }
  .body { min-height: 0; display: grid; gap: 12px; padding: 18px 22px; overflow-y: auto; }
  .message { display: flex; align-items: flex-start; gap: 8px; padding: 10px; border-radius: 8px; } .message.error { color: var(--danger); background: #c9827014; }
  .identity { display: grid; grid-template-columns: auto 1fr auto; align-items: center; gap: 12px; padding: 14px; border: 1px solid var(--line); border-radius: 10px; background: var(--surface-raised); }
  .identity > div:nth-child(2) { min-width: 0; display: grid; gap: 3px; } .identity strong { font-size: .9rem; } .identity small { color: var(--muted); font-size: .72rem; } .identity .mode { padding: 5px 7px; border: 1px solid var(--line); border-radius: 999px; color: var(--muted); text-transform: uppercase; }
  .facts { margin: 0; display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 1px; overflow: hidden; border: 1px solid var(--line); border-radius: 9px; background: var(--line); }
  .facts > div { min-width: 0; padding: 11px; background: var(--surface-soft); } .facts dt { display: flex; align-items: center; gap: 6px; color: var(--muted); font-size: .62rem; letter-spacing: .06em; text-transform: uppercase; } .facts dd { margin: 5px 0 0; overflow: hidden; font-size: .76rem; font-weight: 750; text-overflow: ellipsis; white-space: nowrap; }
  .command-review, .plan, .progress { display: grid; gap: 10px; padding: 14px; border: 1px solid var(--line); border-radius: 10px; background: var(--surface-raised); }
  .command-review code { padding: 10px; overflow-wrap: anywhere; border-radius: 7px; background: #080b0f; color: #a8b8c7; font: .7rem/1.5 ui-monospace, SFMono-Regular, Menlo, monospace; }
  .command-review p, .progress p { margin: 0; color: var(--muted); font-size: .7rem; line-height: 1.5; }
  .plan-step { display: grid; grid-template-columns: auto minmax(0, 1fr) auto; align-items: flex-start; gap: 9px; color: var(--accent); } .plan-step.active { color: var(--accent); } .plan-step.muted { color: var(--muted); } .plan-step.blocked { color: var(--danger); } .plan p { margin: 0; display: grid; gap: 2px; } .plan strong { color: var(--text); font-size: .73rem; } .plan small { color: var(--muted); font-size: .68rem; line-height: 1.4; } .plan em { padding: 2px 5px; border: 1px solid var(--line); border-radius: 999px; color: var(--muted); font-size: .54rem; font-style: normal; font-weight: 800; letter-spacing: .06em; white-space: nowrap; }
  .progress { position: sticky; top: 0; z-index: 2; border-color: #88a9c633; background: var(--surface-raised); box-shadow: 0 8px 18px #06080dbf; } .progress > div:first-child { display: flex; align-items: center; gap: 8px; color: var(--accent); font-size: .76rem; } .progress > div:first-child b { margin-left: auto; font-variant-numeric: tabular-nums; } .progress-track { position: relative; height: 7px; overflow: hidden; border-radius: 999px; background: #0b0e12; } .progress-track span { display: block; width: var(--progress); height: 100%; border-radius: inherit; background: var(--accent); transition: width .2s ease-out; } .progress-track.indeterminate span { position: absolute; width: 38%; animation: indeterminate 1.15s ease-in-out infinite; }
  footer { display: flex; justify-content: flex-end; gap: 8px; padding: 15px 22px; border-top: 1px solid var(--line); } button { display: inline-flex; align-items: center; justify-content: center; gap: 7px; padding: 9px 13px; border: 1px solid var(--line); border-radius: 8px; color: var(--text); background: var(--surface-raised); cursor: pointer; font-weight: 750; } button.primary { border-color: transparent; color: #18232d; background: var(--accent); } button.secondary { border-color: transparent; color: var(--muted); background: transparent; } button:disabled { opacity: .45; cursor: not-allowed; }
  dialog :global(.spin) { animation: spin .9s linear infinite; }
  @keyframes spin { to { transform: rotate(360deg); } }
  @keyframes indeterminate { from { transform: translateX(-110%); } to { transform: translateX(285%); } }
  @media (prefers-reduced-motion: reduce) {
    dialog :global(.spin) { animation: none; }
    .progress-track span { transition: none; }
    .progress-track.indeterminate span { width: 100%; animation: none; opacity: .65; }
  }
  @media (max-width: 600px) { header, .body { padding-left: 16px; padding-right: 16px; } .facts { grid-template-columns: 1fr; } .identity { grid-template-columns: auto 1fr; } .identity .mode { grid-column: 1 / -1; justify-self: start; } footer { padding: 13px 16px; } footer button { flex: 1; } }
</style>
