/** @typedef {'runtime' | 'logs' | 'instance' | 'preparation'} LiveDomain */
/** @typedef {'connecting' | 'live' | 'fallback' | 'paused' | 'closed'} LiveStatus */
/** @typedef {ReturnType<typeof setTimeout>} Timer */
/** @typedef {{ setTimeout: (callback: () => void, delay: number) => Timer, clearTimeout: (timer: Timer) => void }} LiveClock */
/** @typedef {{ isCurrent: () => boolean, metadataObserver: (response: Response) => boolean, signal: AbortSignal }} LiveReadScope */
/** @typedef {{ set: (callback: () => void, delay: number) => void, clear: () => void, readonly scheduled: boolean }} TimerSlot */
/** @typedef {{ pending: boolean, running: boolean, failures: number, retry: TimerSlot }} ReadJob */
/**
 * @typedef {object} LiveUpdateOptions
 * @property {string} url Same-origin API route supplied by the API module.
 * @property {Record<LiveDomain, (scope: LiveReadScope) => Promise<void>>} refresh
 * Resolve only after an accepted read was applied; reject failures. Consumers
 * must recheck scope.isCurrent() after decoding and immediately before UI writes.
 * @property {((url: string) => EventSource) | null} [createEventSource]
 * @property {LiveClock} [clock]
 * @property {(previous: string | null, next: string) => void} [onEpochChange]
 * @property {(status: LiveStatus) => void} [onStatus]
 * @property {(domain: LiveDomain, error: unknown) => void} [onReadError]
 * @property {(error: unknown) => boolean} [isObsoleteError]
 * @property {boolean} [visible]
 */

/** @type {LiveDomain[]} */
const domains = ['runtime', 'logs', 'instance', 'preparation'];
const maxEventCharacters = 4096;
const handshakeDelay = 5000;
const staleDelay = 45000;
const fallbackDelay = 10000;

/** @param {unknown} value @returns {value is string} */
function validEpoch(value) {
  return typeof value === 'string' && value.length > 0 && value.length <= 128 && !/[\u0000-\u0020\u007f]/u.test(value);
}

/** @param {number} attempt */
function backoff(attempt) { return Math.min(1000 * 2 ** Math.min(attempt, 5), 30000); }

/**
 * One layout-owned live transport, not a store or a general request scheduler.
 * Only the supplied snapshot readers can run; no write is retried here.
 * @param {LiveUpdateOptions} options
 */
export function createLiveUpdates(options) {
  const clock = options.clock ?? { setTimeout: (callback, delay) => setTimeout(callback, delay), clearTimeout: (timer) => clearTimeout(timer) };
  const factory = options.createEventSource === undefined
    ? (typeof globalThis.EventSource === 'function' ? (/** @type {string} */ url) => new globalThis.EventSource(url) : null)
    : options.createEventSource;
  const onEpochChange = options.onEpochChange ?? (() => {});
  const onStatus = options.onStatus ?? (() => {});
  const onReadError = options.onReadError ?? (() => {});
  const isObsoleteError = options.isObsoleteError ?? (() => false);

  /** @returns {TimerSlot} */
  function timerSlot() {
    /** @type {Timer | undefined} */
    let handle;
    let token = 0;
    function clear() { token++; if (handle !== undefined) clock.clearTimeout(handle); handle = undefined; }
    return {
      clear,
      set(callback, delay) {
        clear();
        const captured = token;
        handle = clock.setTimeout(() => {
          // A cleared task can already be queued. It must not clear a newer
          // timer's slot or act on a replacement connection/read generation.
          if (captured !== token) return;
          handle = undefined;
          callback();
        }, delay);
      },
      get scheduled() { return handle !== undefined; }
    };
  }
  /** @returns {ReadJob} */
  function readJob() { return { pending: false, running: false, failures: 0, retry: timerSlot() }; }
  /** @type {Record<LiveDomain, ReadJob>} */
  const jobs = { runtime: readJob(), logs: readJob(), instance: readJob(), preparation: readJob() };
  let started = false;
  let disposed = false;
  let visible = options.visible ?? true;
  /** @type {LiveStatus} */
  let status = 'paused';
  /** @type {string | null} */
  let epoch = null;
  let generation = 0;
  let reads = new AbortController();
  /** @type {EventSource | null} */
  let source = null;
  let sourceToken = 0;
  let ready = false;
  let fallback = false;
  let reconnectAttempts = 0;
  /** @type {(() => void) | undefined} */
  let removeListeners;
  const dispatchTimer = timerSlot(), handshakeTimer = timerSlot(), staleTimer = timerSlot(), fallbackTimer = timerSlot(), reconnectTimer = timerSlot();

  /** @param {LiveStatus} next */
  function setStatus(next) {
    if (!disposed && status !== next) { status = next; onStatus(next); }
  }

  function active() { return started && visible && !disposed; }

  function invalidateReads() {
    generation++;
    reads.abort();
    reads = new AbortController();
  }

  function dispatchSoon() {
    if (!active() || dispatchTimer.scheduled) return;
    dispatchTimer.set(() => {
      if (!active()) return;
      for (const domain of domains) {
        const job = jobs[domain];
        if (job.pending && !job.running && !job.retry.scheduled) void runRead(domain);
      }
    }, 0);
  }

  /** @param {LiveDomain[]} selected @param {boolean} [immediate] */
  function requestSync(selected = domains, immediate = false) {
    if (disposed) return;
    for (const domain of selected) {
      if (!domains.includes(domain)) continue;
      const job = jobs[domain];
      job.pending = true;
      if (immediate) { job.retry.clear(); job.failures = 0; }
    }
    dispatchSoon();
  }

  /** @param {LiveDomain} domain */
  async function runRead(domain) {
    const job = jobs[domain];
    job.running = true;
    job.pending = false;
    const scope = captureRead();
    try {
      await options.refresh[domain](scope);
      if (scope.isCurrent()) job.failures = 0;
      else if (!disposed) job.pending = true;
    } catch (error) {
      if (!disposed) job.pending = true;
      if (scope.isCurrent() && !isObsoleteError(error)) {
        const delay = backoff(job.failures++);
        job.retry.set(dispatchSoon, delay);
        onReadError(domain, error);
      }
    } finally {
      job.running = false;
      if (job.pending && !job.retry.scheduled) dispatchSoon();
    }
  }

  function closeSource() {
    sourceToken++;
    const old = source;
    source = null;
    ready = false;
    removeListeners?.();
    removeListeners = undefined;
    old?.close();
    handshakeTimer.clear();
    staleTimer.clear();
  }

  function stopFallback() {
    fallback = false;
    fallbackTimer.clear();
  }

  function fallbackTick() {
    if (!active() || !fallback) return;
    requestSync();
    fallbackTimer.set(fallbackTick, fallbackDelay);
  }

  function enterFallback() {
    if (!active()) return;
    setStatus('fallback');
    if (!fallback) { fallback = true; requestSync(); }
    if (!fallbackTimer.scheduled) fallbackTimer.set(fallbackTick, fallbackDelay);
  }

  function reconnectSoon() {
    if (!active() || !factory || reconnectTimer.scheduled) return;
    reconnectTimer.set(connect, backoff(reconnectAttempts++));
  }

  function recoverStream() {
    closeSource();
    enterFallback();
    reconnectSoon();
  }

  function armStaleTimer() {
    const captured = sourceToken;
    staleTimer.set(() => { if (active() && captured === sourceToken) recoverStream(); }, staleDelay);
  }

  /** @param {string} next @param {'http' | 'stream'} origin */
  function observeEpoch(next, origin) {
    if (epoch === next) return;
    const previous = epoch;
    epoch = next;
    // Initial discovery must fence sibling reads too: another initial GET may
    // still be returning from an old process. Retry the discovering batch as
    // well rather than giving one scope a privileged generation adoption.
    invalidateReads();
    requestSync(domains, true);
    // This also applies to first discovery by fallback/manual HTTP: a stream
    // without its handshake could still belong to the previous process.
    if (origin === 'http' && source !== null) recoverStream();
    onEpochChange(previous, next);
  }

  /** @returns {LiveReadScope} */
  function captureRead() {
    const captured = generation;
    const signal = reads.signal;
    const isCurrent = () => !disposed && captured === generation;
    return {
      signal,
      isCurrent,
      metadataObserver(response) {
        if (!isCurrent()) return false;
        const next = response.headers.get('X-Rootlet-Epoch');
        if (response.ok && !validEpoch(next)) throw new Error('Live response is missing a valid server epoch.');
        if (validEpoch(next)) observeEpoch(next, 'http');
        return isCurrent();
      }
    };
  }

  /** @param {Event} event @param {boolean} heartbeat */
  function parseEvent(event, heartbeat) {
    const raw = /** @type {MessageEvent} */ (event).data;
    if (typeof raw !== 'string' || raw.length > maxEventCharacters) return null;
    try {
      const value = JSON.parse(raw);
      if (!value || typeof value !== 'object' || Array.isArray(value) || !validEpoch(value.serverEpoch)) return null;
      if (!heartbeat && (!Array.isArray(value.domains) || value.domains.length === 0 || !value.domains.every((/** @type {unknown} */ domain) => typeof domain === 'string' && domains.includes(/** @type {LiveDomain} */ (domain))))) return null;
      return /** @type {{ serverEpoch: string, domains?: LiveDomain[] }} */ (value);
    } catch { return null; }
  }

  function connect() {
    if (!active() || source !== null) return;
    if (!factory) { enterFallback(); return; }
    setStatus(fallback ? 'fallback' : 'connecting');
    const token = ++sourceToken;
    let opened;
    try { opened = factory(options.url); }
    catch { enterFallback(); reconnectSoon(); return; }
    source = opened;
    const ownsSource = () => active() && source === opened && sourceToken === token;
    /** @param {'resync' | 'invalidated' | 'heartbeat'} kind */
    const receive = (kind) => (/** @type {Event} */ event) => {
      if (!ownsSource()) return;
      const value = parseEvent(event, kind === 'heartbeat');
      if (!value || (kind !== 'resync' && (!ready || value.serverEpoch !== epoch))) { recoverStream(); return; }
      if (kind === 'resync' && ready && value.serverEpoch !== epoch) { recoverStream(); return; }
      if (kind === 'resync') {
        observeEpoch(value.serverEpoch, 'stream');
        ready = true;
        reconnectAttempts = 0;
        handshakeTimer.clear();
        stopFallback();
        setStatus('live');
        requestSync(domains, true);
      } else if (kind === 'invalidated') {
        requestSync([...new Set(value.domains)]);
      }
      armStaleTimer(); // Heartbeats change health only, never epoch or data.
    };
    const resync = receive('resync'), invalidated = receive('invalidated'), heartbeat = receive('heartbeat');
    const error = () => { if (ownsSource()) { ready = false; enterFallback(); } };
    opened.addEventListener('resync', resync);
    opened.addEventListener('invalidated', invalidated);
    opened.addEventListener('heartbeat', heartbeat);
    opened.addEventListener('error', error);
    removeListeners = () => {
      opened.removeEventListener('resync', resync);
      opened.removeEventListener('invalidated', invalidated);
      opened.removeEventListener('heartbeat', heartbeat);
      opened.removeEventListener('error', error);
    };
    handshakeTimer.set(() => { if (ownsSource() && !ready) enterFallback(); }, handshakeDelay);
    armStaleTimer();
  }

  function pauseTimers() {
    closeSource();
    stopFallback();
    dispatchTimer.clear();
    reconnectTimer.clear();
    for (const domain of domains) {
      const job = jobs[domain];
      job.retry.clear(); job.failures = 0;
      if (job.running) job.pending = true;
    }
  }

  return {
    start() {
      if (started || disposed) return;
      started = true;
      if (visible) connect();
    },
    /** @param {boolean} next */
    setVisible(next) {
      if (disposed || visible === next) return;
      visible = next;
      if (!visible) { invalidateReads(); pauseTimers(); setStatus('paused'); }
      else if (started) connect();
    },
    requestSync,
    captureRead,
    dispose() {
      if (disposed) return;
      disposed = true;
      generation++;
      reads.abort();
      pauseTimers();
      for (const domain of domains) jobs[domain].pending = false;
      status = 'closed'; // Do not notify a component which is being destroyed.
    },
    get status() { return status; },
    get serverEpoch() { return epoch; }
  };
}
