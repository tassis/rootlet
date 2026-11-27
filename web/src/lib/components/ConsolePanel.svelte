<script lang="ts">
  import { getContext } from 'svelte';
  import { RefreshCw, Send } from '@lucide/svelte';
  import { serverContextKey, type ServerContext } from '#lib/rootlet.ts';

  const { instance, runtime, preparation, logs, actionPending, sendCommand } = getContext<ServerContext>(serverContextKey);
  let command = $state('');
  let consoleElement: HTMLDivElement | undefined;
  let followingTail = true;

  let isOnline = $derived($runtime.status === 'online');
  let isPreparing = $derived($runtime.status === 'preparing' || $preparation?.state === 'running');
  let preparationPercent = $derived($preparation?.state === 'running' ? $preparation.percent : 0);
  let preparationAction = $derived($preparation?.currentAction ?? 'Preparing Instance');

  type LogSegment = { text: string; classes: string };
  type FormatState = {
    color: string;
    bold: boolean;
    italic: boolean;
    underline: boolean;
    strikethrough: boolean;
  };

  const ansiColors: Record<number, string> = {
    30: 'log-black', 31: 'log-dark-red', 32: 'log-dark-green', 33: 'log-gold',
    34: 'log-dark-blue', 35: 'log-dark-purple', 36: 'log-dark-aqua', 37: 'log-gray',
    90: 'log-dark-gray', 91: 'log-red', 92: 'log-green', 93: 'log-yellow',
    94: 'log-blue', 95: 'log-light-purple', 96: 'log-aqua', 97: 'log-white'
  };
  const minecraftColors: Record<string, string> = {
    '0': 'log-black', '1': 'log-dark-blue', '2': 'log-dark-green', '3': 'log-dark-aqua',
    '4': 'log-dark-red', '5': 'log-dark-purple', '6': 'log-gold', '7': 'log-gray',
    '8': 'log-dark-gray', '9': 'log-blue', a: 'log-green', b: 'log-aqua',
    c: 'log-red', d: 'log-light-purple', e: 'log-yellow', f: 'log-white'
  };
  const formattingPattern = /\u001b\[([0-9;]*)m|\u00a7([0-9a-fk-or])/gi;

  function attachConsole(node: HTMLDivElement) {
    consoleElement = node;
    let frame = 0;
    const follow = () => {
      if (!followingTail) return;
      cancelAnimationFrame(frame);
      frame = requestAnimationFrame(() => node.scrollTo({ top: node.scrollHeight }));
    };
    const observer = new MutationObserver(follow);
    observer.observe(node, { childList: true, subtree: true });
    follow();
    return () => {
      observer.disconnect();
      cancelAnimationFrame(frame);
      if (consoleElement === node) consoleElement = undefined;
    };
  }

  function trackScroll() {
    if (!consoleElement) return;
    followingTail = consoleElement.scrollHeight - consoleElement.scrollTop - consoleElement.clientHeight < 48;
  }

  function resetFormat(state: FormatState) {
    state.color = '';
    state.bold = false;
    state.italic = false;
    state.underline = false;
    state.strikethrough = false;
  }

  function segmentClasses(state: FormatState) {
    return [
      state.color,
      state.bold && 'log-bold',
      state.italic && 'log-italic',
      state.underline && 'log-underline',
      state.strikethrough && 'log-strikethrough'
    ].filter(Boolean).join(' ');
  }

  function applyAnsiFormat(state: FormatState, value: string) {
    const codes = (value || '0').split(';').map(Number);
    for (let index = 0; index < codes.length; index += 1) {
      const code = codes[index];
      if (code === 38 && codes[index + 1] === 5) {
        index += 2;
        continue;
      }
      if (code === 38 && codes[index + 1] === 2) {
        index += 4;
        continue;
      }
      if (code === 0) resetFormat(state);
      else if (code === 1) state.bold = true;
      else if (code === 3) state.italic = true;
      else if (code === 4) state.underline = true;
      else if (code === 9) state.strikethrough = true;
      else if (code === 22) state.bold = false;
      else if (code === 23) state.italic = false;
      else if (code === 24) state.underline = false;
      else if (code === 29) state.strikethrough = false;
      else if (code === 39) state.color = '';
      else if (ansiColors[code]) state.color = ansiColors[code];
    }
  }

  function applyMinecraftFormat(state: FormatState, value: string) {
    const code = value.toLowerCase();
    if (minecraftColors[code]) {
      resetFormat(state);
      state.color = minecraftColors[code];
    } else if (code === 'l') state.bold = true;
    else if (code === 'm') state.strikethrough = true;
    else if (code === 'n') state.underline = true;
    else if (code === 'o') state.italic = true;
    else if (code === 'r') resetFormat(state);
  }

  function formatLogLine(line: string): LogSegment[] {
    const text = line || ' ';
    if (!text.includes('\u001b') && !text.includes('\u00a7')) return [{ text, classes: '' }];

    const state: FormatState = { color: '', bold: false, italic: false, underline: false, strikethrough: false };
    const segments: LogSegment[] = [];
    let cursor = 0;
    formattingPattern.lastIndex = 0;
    for (let match = formattingPattern.exec(text); match; match = formattingPattern.exec(text)) {
      if (match.index > cursor) segments.push({ text: text.slice(cursor, match.index), classes: segmentClasses(state) });
      if (match[1] !== undefined) applyAnsiFormat(state, match[1]);
      else if (match[2] !== undefined) applyMinecraftFormat(state, match[2]);
      cursor = formattingPattern.lastIndex;
    }
    if (cursor < text.length) segments.push({ text: text.slice(cursor), classes: segmentClasses(state) });
    return segments.length > 0 ? segments : [{ text: ' ', classes: '' }];
  }

  function logTone(line: string) {
    const plain = line.replace(formattingPattern, '');
    if (/\b(?:ERROR|FATAL|SEVERE)\b|\bException\b|Caused by:/i.test(plain)) return 'tone-error';
    if (/\bWARN(?:ING)?\b/i.test(plain)) return 'tone-warning';
    if (/^\[Rootlet\]/.test(plain)) return 'tone-rootlet';
    if (/^>\s/.test(plain)) return 'tone-command';
    if (/\bDone \([\d.]+s\)!|All dimensions are saved/i.test(plain)) return 'tone-success';
    return 'tone-default';
  }

  async function submit() {
    const value = command.trim();
    if (!value || !isOnline) return;
    if (await sendCommand(value)) command = '';
  }
</script>

{#if isPreparing}
  <section class="preparation-status" role="status" aria-live="polite">
    <div><RefreshCw size={15} class="spin" /><span><strong>Preparing before launch</strong><small>{preparationAction}</small></span><b>{preparationPercent}%</b></div>
    <progress max="100" value={preparationPercent} aria-label={`Instance preparation ${preparationPercent}%`}>{preparationPercent}%</progress>
  </section>
{/if}

<div class="console" {@attach attachConsole} onscroll={trackScroll}>
  {#if $logs.length > 0}
    {#each $logs as line, index (index)}
      <div class={['log-line', logTone(line)]}>
        {#each formatLogLine(line) as segment, segmentIndex (`${segment.text}:${segment.classes}:${segmentIndex}`)}<span class={segment.classes}>{segment.text}</span>{/each}
      </div>
    {/each}
  {:else}
    <div class="empty-console">
      <div class={['server-glyph', { online: isOnline }]}>
        <div class="cube-top"></div><div class="cube-left"></div><div class="cube-right"></div>
      </div>
      <div class="empty-kicker">{isOnline ? 'Process active' : isPreparing ? 'Preparing Instance' : $runtime.status === 'starting' ? 'Starting server' : 'Process at rest'}</div>
      <h2>{isOnline ? 'Waiting for server output' : isPreparing ? preparationAction : $runtime.status === 'starting' ? 'Preparing your world' : 'Your world is quiet'}</h2>
      <p>
        {#if isPreparing}
          Rootlet is completing verified setup before it launches the process. Progress updates above come from the backend.
        {:else if !$instance.configured}
          Open Instance and resolve the launch contract before starting this service.
        {:else if $runtime.status === 'starting'}
          The process is running. Rootlet is waiting for the server console or driver integration.
        {:else if !isOnline}
          Ready to launch <code>{$instance.launch.target}</code> from the managed root.
        {:else}
          Rootlet is connected. New console lines will appear automatically.
        {/if}
      </p>
    </div>
  {/if}
</div>

<form class="command-bar" onsubmit={(event) => { event.preventDefault(); submit(); }}>
  <span class="prompt-mark">&gt;_</span>
  <input bind:value={command} disabled={!isOnline} placeholder={isOnline ? 'Enter a server command' : 'Start the instance to use the console'} />
  <button disabled={!isOnline || !command.trim() || $actionPending} aria-label="Send command"><Send size={17} /></button>
</form>

<style>
  .preparation-status { display: grid; gap: 8px; padding: 11px 16px; border-bottom: 1px solid var(--line); background: #88a9c60d; }
  .preparation-status > div { display: grid; grid-template-columns: auto minmax(0, 1fr) auto; align-items: center; gap: 10px; color: var(--accent); }
  .preparation-status span { display: grid; gap: 2px; }
  .preparation-status strong { color: var(--text); font-size: .72rem; }
  .preparation-status small { overflow: hidden; color: var(--muted); font-size: .65rem; text-overflow: ellipsis; white-space: nowrap; }
  .preparation-status b { font: 700 .72rem ui-monospace, monospace; }
  progress { width: 100%; height: 5px; overflow: hidden; border: 0; border-radius: 999px; background: var(--surface-soft); accent-color: var(--accent); }
  progress::-webkit-progress-bar { background: var(--surface-soft); }
  progress::-webkit-progress-value { background: var(--accent); }
  progress::-moz-progress-bar { background: var(--accent); }
  .spin { animation: spin .9s linear infinite; }
  @keyframes spin { to { transform: rotate(360deg); } }
</style>
