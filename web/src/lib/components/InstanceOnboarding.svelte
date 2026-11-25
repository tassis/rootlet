<script lang="ts">
  import { AlertTriangle, Box, Check, Coffee, FileInput, Gamepad2, RefreshCw, Rocket, Terminal, X } from '@lucide/svelte';
  import { formatArguments, parseArguments } from '#lib/arguments.js';
  import { bootstrapInstance, getInstanceConfiguration, getJavaInventory, getMinecraftVersions, saveInstanceConfiguration, type InstanceConfigurationDocument, type JavaRuntimeDescriptor } from '#lib/api/rootlet.ts';
  import { managedMinecraftVersionOptions, managedPlatformVersionOptions, preferredManagedMinecraftVersion, preferredManagedPlatformVersion } from '#lib/managed-versions.js';
  import { externalMinecraftMetadata, minecraftVersionCatalogAllowsSave, selectMinecraftVersion } from '#lib/minecraft-versions.js';
  import { generatedOnboardingDeclaration } from '#lib/onboarding-declaration.js';
  import { onboardingEntryPhase, transitionOnboarding } from '#lib/onboarding-flow.js';
  import type { Instance, InstanceDefinition, InstanceLocalState, Runtime } from '#lib/rootlet.ts';

  type Platform = 'vanilla' | 'fabric' | 'neoforge' | 'forge';
  type LaunchMethod = 'managed' | 'existing-jar' | 'script' | 'exec';
  type StopMethod = 'stdin' | 'terminate' | 'kill';

  let { instance, runtime, loading, restart = false, onRefresh, onConfigurationSaved, onGuidedInitialized }: { instance: Instance; runtime: Runtime; loading: boolean; restart?: boolean; onRefresh: () => Promise<void>; onConfigurationSaved: () => void; onGuidedInitialized: () => void } = $props();

  let phaseOverride = $state<'hidden' | 'prompt' | 'detected' | 'guided'>();
  let configurationLoadStarted = false;
  let saving = $state(false);
  let error = $state('');
  let game = $state<'minecraft-java' | 'generic-server'>('minecraft-java');
  let method = $state<LaunchMethod>('managed');
  let name = $state('Minecraft Server');
  let version = $state('');
  let platform = $state<Platform>('vanilla');
  let platformVersion = $state('');
  let jar = $state('server.jar');
  let javaMajor = $state('');
  let scriptUnix = $state('');
  let scriptWindows = $state('');
  let execCommand = $state('');
  let processArgsText = $state('');
  let stopMethod = $state<StopMethod>('terminate');
  let stopCommand = $state('stop');
  let stopTimeout = $state('30');
  let initialHeap = $state('1G');
  let maximumHeap = $state('4G');
  let javaRuntime = $state('auto');
  let runtimes = $state<JavaRuntimeDescriptor[]>([]);
  let runtimeLoading = $state(false);
  let runtimeError = $state('');
  let versionCatalog = $state.raw<string[]>([]);
  let versionCatalogLoading = $state(false);
  let versionCatalogError = $state('');
  let versionCatalogStale = $state(false);
  let configuration = $state.raw<InstanceConfigurationDocument>();

  const entryPhase = $derived(onboardingEntryPhase({
    restart,
    loading,
    runtimeStatus: runtime.status,
    initializationState: instance.initialization.state,
    manifestExists: instance.initialization.manifestExists,
    manifestInspectError: instance.initialization.manifestInspectError
  }));
  const phase = $derived(runtime.status === 'offline' ? phaseOverride ?? entryPhase : 'hidden');
  const prompt = $derived(phase === 'prompt');
  const wizard = $derived(phase === 'guided');
  const open = $derived(phase !== 'hidden');
  const existing = $derived(Boolean(configuration?.exists && configuration.definition && configuration.local));
  const usesJava = $derived(method === 'managed' || method === 'existing-jar');
  const setupIdentityLocked = $derived(existing && instance.deployment.state === 'ready');
  const versionOptions = $derived(managedMinecraftVersionOptions(version, versionCatalog, method === 'managed' ? platform : 'vanilla'));
  const platformVersionOptions = $derived(managedPlatformVersionOptions(platform, version, platformVersion));
  const heapError = $derived.by(() => {
    if (method === 'script' || method === 'exec') return '';
    const initial = heapBytes(initialHeap);
    const maximum = heapBytes(maximumHeap);
    if (initial === null || maximum === null) return 'Use a positive whole number followed by K, M, or G.';
    if (initial > maximum) return 'Initial RAM cannot be greater than maximum RAM.';
    return '';
  });
  const javaMajorError = $derived(!setupIdentityLocked && method === 'existing-jar' && !/^[1-9]\d*$/.test(javaMajor.trim()) ? 'Enter the Java major required by this server JAR.' : '');
  const platformVersionError = $derived(!setupIdentityLocked && method === 'managed' && platform !== 'vanilla'
    ? platformVersionOptions.length === 0
      ? `No maintained ${platformLabel(platform)} version is available for Minecraft ${version}.`
      : !platformVersion.trim() ? `Choose the ${platformLabel(platform)} version.` : ''
    : '');
  const managedPlatformError = $derived(!setupIdentityLocked && method === 'managed' && platform === 'forge' ? 'Managed Forge preparation is not available yet. Choose Vanilla, Fabric, or NeoForge.' : '');
  const processArguments = $derived.by(() => {
    try {
      return { args: parseArguments(processArgsText), error: '' };
    } catch (cause) {
      return { args: undefined, error: cause instanceof Error ? cause.message : 'Arguments could not be parsed.' };
    }
  });
  const targetError = $derived.by(() => {
    if (setupIdentityLocked) return '';
    if (method === 'script' && !scriptUnix.trim() && !scriptWindows.trim()) return 'Enter at least one platform script path.';
    if (method === 'exec' && !execCommand.trim()) return 'Enter an executable command or relative path.';
    return '';
  });
  const stopError = $derived.by(() => {
    if (method !== 'script' && method !== 'exec') return '';
    if (stopMethod === 'stdin' && !stopCommand.trim()) return 'Enter the stdin stop command.';
    if (stopMethod !== 'kill' && !/^[1-9]\d*$/.test(stopTimeout.trim())) return 'Enter a positive stop timeout in seconds.';
    return '';
  });
  const setupFieldsReady = $derived(method === 'managed' ? Boolean(version.trim()) : method === 'existing-jar' ? Boolean(jar.trim()) : method === 'script' ? Boolean(scriptUnix.trim() || scriptWindows.trim()) : Boolean(execCommand.trim()));
  const canCreate = $derived(Boolean(name.trim() && (setupIdentityLocked || setupFieldsReady) && minecraftVersionCatalogAllowsSave(instance.configuration.exists, method === 'managed' ? versionCatalogError : '') && !heapError && !javaMajorError && !platformVersionError && !managedPlatformError && !targetError && !stopError && !processArguments.error));
  const validRuntimes = $derived([...runtimes]
    .filter((candidate) => candidate.valid)
    .sort((left, right) => (right.major ?? 0) - (left.major ?? 0) || Number(right.source === 'managed') - Number(left.source === 'managed')));
  const detectedManifestDetail = $derived(instance.configuration.exists
    ? instance.initialization.manifestValid ? 'The declaration is valid and was detected without replacing local authority.' : 'The declaration needs attention and was not applied to local authority.'
    : instance.initialization.manifestValid ? 'The declaration is valid and ready to import.' : 'The declaration needs attention before it can be imported.');

  function attachDialog(node: HTMLDialogElement) {
    if (!node.open) node.showModal();
    if (instance.configuration.exists && !configurationLoadStarted) {
      configurationLoadStarted = true;
      void loadExistingConfiguration();
    }
    return () => {
      if (node.open) node.close();
    };
  }

  function transition(event: 'start-guided' | 'back-to-detected' | 'dismiss' | 'complete') {
    phaseOverride = transitionOnboarding(phase, event);
  }

  async function importDetectedManifest() {
    saving = true;
    error = '';
    try {
      await bootstrapInstance({ source: 'root' });
      await onRefresh();
      transition('complete');
      onGuidedInitialized();
    } catch (cause) {
      error = cause instanceof Error ? cause.message : 'Unable to import instance.toml';
    } finally {
      saving = false;
    }
  }

  async function scanJavaRuntimes() {
    runtimeLoading = true;
    runtimeError = '';
    try {
      const inventory = await getJavaInventory();
      runtimes = inventory.runtimes;
      const reusable = inventory.runtimes
        .filter((candidate) => candidate.valid)
        .sort((left, right) => (right.major ?? 0) - (left.major ?? 0) || Number(right.source === 'managed') - Number(left.source === 'managed'));
      if (javaRuntime !== 'auto' && !reusable.some((candidate) => candidate.id === javaRuntime)) javaRuntime = 'auto';
    } catch (cause) {
      runtimeError = cause instanceof Error ? cause.message : 'Unable to scan installed Java runtimes';
    } finally {
      runtimeLoading = false;
    }
  }

  async function loadVersionCatalog(useLatest: boolean) {
    versionCatalogLoading = true;
    versionCatalogError = '';
    try {
      const catalog = await getMinecraftVersions();
      versionCatalog = catalog.versions;
      versionCatalogStale = catalog.stale;
      version = selectMinecraftVersion(version, catalog.latestRelease, useLatest);
      if (useLatest && method === 'managed' && platform !== 'vanilla') {
        version = preferredManagedMinecraftVersion(platform, version, versionCatalog);
        platformVersion = preferredManagedPlatformVersion(platform, version, platformVersion);
      }
    } catch (cause) {
      versionCatalogError = cause instanceof Error ? cause.message : 'Unable to load Minecraft releases from Mojang';
    } finally {
      versionCatalogLoading = false;
    }
  }

  function beginGuidedSetup() {
    transition('start-guided');
    if (instance.configuration.exists) {
      if (!configurationLoadStarted) {
        configurationLoadStarted = true;
        void loadExistingConfiguration();
      }
      return;
    }
    if (usesJava) void scanJavaRuntimes();
    if (method === 'managed') void loadVersionCatalog(!instance.configuration.exists);
  }

  function selectLaunchMethod(next: LaunchMethod) {
    method = next;
    game = next === 'script' || next === 'exec' ? 'generic-server' : 'minecraft-java';
    if (next === 'managed') {
      if (!versionCatalogLoading && versionCatalog.length === 0) void loadVersionCatalog(!instance.configuration.exists);
      if (!runtimeLoading && runtimes.length === 0) void scanJavaRuntimes();
    } else if (next === 'existing-jar' && !runtimeLoading && runtimes.length === 0) {
      void scanJavaRuntimes();
    }
  }

  function selectManagedPlatform(next: Platform) {
    platform = next;
    if (method !== 'managed') return;
    if (next === 'vanilla') {
      platformVersion = '';
      return;
    }
    version = preferredManagedMinecraftVersion(next, version, versionCatalog);
    platformVersion = preferredManagedPlatformVersion(next, version, platformVersion);
  }

  function selectManagedMinecraftVersion(next: string) {
    version = next;
    if (method === 'managed' && platform !== 'vanilla') {
      platformVersion = preferredManagedPlatformVersion(platform, version, platformVersion);
    }
  }

  function platformLabel(value: Platform) {
    return value === 'neoforge' ? 'NeoForge' : value[0].toUpperCase() + value.slice(1);
  }

  function heapBytes(value: string): bigint | null {
    const match = /^([1-9]\d*)([KMG])$/.exec(value.trim());
    if (!match) return null;
    const shifts = { K: 10n, M: 20n, G: 30n } as const;
    const shift = shifts[match[2] as keyof typeof shifts];
    const amount = BigInt(match[1]);
    const maximum = (1n << 64n) - 1n;
    if (amount > (maximum >> shift)) return null;
    return amount << shift;
  }

  function generatedDeclaration() {
    return generatedOnboardingDeclaration({
      method,
      name: name.trim(),
      version: version.trim(),
      platform,
      platformVersion: platformVersion.trim(),
      initialHeap: initialHeap.trim(),
      maximumHeap: maximumHeap.trim(),
      javaMajor: Number(javaMajor),
      jar: jar.trim(),
      scriptUnix: scriptUnix.trim(),
      scriptWindows: scriptWindows.trim(),
      execCommand: execCommand.trim(),
      args: processArguments.args ?? [],
      stopMethod,
      stopCommand: stopCommand.trim(),
      stopTimeoutSeconds: Number(stopTimeout)
    });
  }

  function generatedDefinition(): InstanceDefinition {
    const current = configuration?.definition;
    if (setupIdentityLocked && current) {
      const locked = structuredClone(current);
      locked.name = name.trim() || null;
      if (locked.process.family === 'java') {
        locked.process.java.initialHeap = initialHeap.trim();
        locked.process.java.maximumHeap = maximumHeap.trim();
      }
      return locked;
    }
    const currentJava = current?.process.family === 'java' ? current.process.java : undefined;
    const stop = stopMethod === 'stdin'
      ? { method: 'stdin' as const, command: stopCommand.trim(), timeoutSeconds: Number(stopTimeout) }
      : stopMethod === 'terminate'
        ? { method: 'terminate' as const, command: null, timeoutSeconds: Number(stopTimeout) }
        : { method: 'kill' as const, command: null, timeoutSeconds: null };
    const args = processArguments.args ?? [];
    if (method === 'script') {
      return {
        name: name.trim() || null,
        kind: 'generic-server',
        setup: { mode: 'external' as const, external: {} },
        process: { family: 'script', script: { unix: scriptUnix.trim() || null, windows: scriptWindows.trim() || null, args }, stop }
      };
    }
    if (method === 'exec') {
      return {
        name: name.trim() || null,
        kind: 'generic-server',
        setup: { mode: 'external' as const, external: {} },
        process: { family: 'exec', exec: { command: execCommand.trim(), args }, stop }
      };
    }
    const javaStop = current?.process.stop ?? { method: 'stdin' as const, command: 'stop', timeoutSeconds: 30 };
    const minecraft = method === 'managed'
      ? { version: version.trim(), platform, platformVersion: platform === 'vanilla' ? null : platformVersion.trim() }
      : externalMinecraftMetadata(platform, current?.setup.mode, current?.minecraft);
    const setup = method === 'managed'
      ? { mode: 'managed' as const, managed: { installer: null } }
      : { mode: 'external' as const, external: {} };
    const java = method === 'managed'
      ? { minimumVersion: null, initialHeap: initialHeap.trim(), maximumHeap: maximumHeap.trim(), jvmArgs: currentJava?.jvmArgs ?? [], args: currentJava?.args ?? ['nogui'] }
      : { mode: 'jar' as const, minimumVersion: Number(javaMajor), initialHeap: initialHeap.trim(), maximumHeap: maximumHeap.trim(), jvmArgs: currentJava?.jvmArgs ?? [], jar: jar.trim(), unixArgsFile: null, windowsArgsFile: null, args: currentJava?.args ?? ['nogui'] };
    return { name: name.trim() || null, kind: 'minecraft-java', minecraft, setup, process: { family: 'java', java, stop: javaStop } };
  }

  async function loadExistingConfiguration() {
    runtimeLoading = true;
    error = '';
    try {
      configuration = await getInstanceConfiguration();
      const definition = configuration.definition;
      const local = configuration.local;
      if (definition) {
        name = definition.name ?? 'Minecraft Server';
        game = definition.kind === 'minecraft-java' ? 'minecraft-java' : 'generic-server';
        version = definition.minecraft?.version ?? '';
        platform = (definition.minecraft?.platform as Platform | undefined) ?? 'vanilla';
        platformVersion = definition.minecraft?.platformVersion ?? '';
        if (definition.process.family === 'java') {
          method = definition.setup.mode === 'managed' ? 'managed' : 'existing-jar';
          jar = definition.process.java.jar ?? 'server.jar';
          javaMajor = definition.process.java.minimumVersion ? String(definition.process.java.minimumVersion) : '';
          initialHeap = definition.process.java.initialHeap ?? '1G';
          maximumHeap = definition.process.java.maximumHeap ?? '4G';
          processArgsText = formatArguments(definition.process.java.args);
        } else if (definition.process.family === 'script') {
          method = 'script';
          scriptUnix = definition.process.script.unix ?? '';
          scriptWindows = definition.process.script.windows ?? '';
          processArgsText = formatArguments(definition.process.script.args);
        } else {
          method = 'exec';
          execCommand = definition.process.exec.command;
          processArgsText = formatArguments(definition.process.exec.args);
        }
        stopMethod = definition.process.stop.method;
        stopCommand = definition.process.stop.command ?? 'stop';
        stopTimeout = definition.process.stop.timeoutSeconds ? String(definition.process.stop.timeoutSeconds) : '30';
      }
      javaRuntime = local?.java?.runtime ?? 'auto';
      await Promise.all([usesJava ? scanJavaRuntimes() : Promise.resolve(), method === 'managed' ? loadVersionCatalog(false) : Promise.resolve()]);
    } catch (cause) {
      error = cause instanceof Error ? cause.message : 'Unable to load the current Instance setup';
    } finally {
      runtimeLoading = false;
    }
  }

  async function createFromWizard() {
    if (!canCreate || saving || (usesJava && runtimeLoading) || (method === 'managed' && versionCatalogLoading)) return;
    saving = true;
    error = '';
    let initialized = false;
    try {
      if (configuration?.exists && configuration.revision && configuration.local) {
        const local: InstanceLocalState = structuredClone(configuration.local);
        if (local.java) local.java.runtime = javaRuntime;
        await saveInstanceConfiguration({ expectedExists: true, revision: configuration.revision, definition: generatedDefinition(), local });
      } else {
        await bootstrapInstance(usesJava ? { source: 'upload', content: generatedDeclaration(), javaRuntime } : { source: 'upload', content: generatedDeclaration() });
        initialized = true;
      }
      await onRefresh();
      onConfigurationSaved();
      transition('complete');
      if (initialized) onGuidedInitialized();
    } catch (cause) {
      error = cause instanceof Error ? cause.message : 'Unable to initialize the Instance';
    } finally {
      saving = false;
    }
  }

</script>

{#if open}
  <dialog {@attach attachDialog} aria-labelledby="onboarding-title" oncancel={() => transition('dismiss')}>
    <div class="shell">
      <header>
        <div class="mark"><Rocket size={21} /></div>
        <div><span>INSTANCE READINESS</span><h2 id="onboarding-title">{prompt ? 'Initialize this Instance?' : wizard ? 'Set up this Instance' : 'Existing Instance detected'}</h2><p>{prompt ? 'Rootlet needs an Instance definition before it can prepare or launch a server.' : wizard ? 'Review setup from the beginning. Changes to setup identity remain available until preparation completes.' : instance.configuration.exists ? 'Rootlet found instance.toml again. Your local Instance remains authoritative.' : 'Rootlet found instance.toml, but has not imported or modified it.'}</p></div>
        <button type="button" class="close" aria-label="Continue to console without setup" onclick={() => transition('dismiss')}><X size={17} /></button>
      </header>

      <div class="body">
        {#if error}<div class="message error" role="alert"><AlertTriangle size={16} /><span>{error}</span></div>{/if}

        {#if prompt}
          <div class="consent-card"><div class="consent-mark"><Gamepad2 size={26} /></div><div><strong>Set up a game server in this managed root</strong><span>Initialization creates Rootlet's local Instance definition. You can review the Console and readiness checks first, then return here whenever you are ready.</span></div></div>
          <p class="note">Nothing will be downloaded or started during initialization. You remain in control of preparation, EULA acceptance, and Start.</p>
        {:else if !wizard}
          <div class="detected-card"><FileInput size={23} /><div><strong>instance.toml</strong><span>{instance.initialization.manifestInspectError || detectedManifestDetail}</span></div>{#if instance.initialization.manifestValid}<span class="valid"><Check size={18} /></span>{:else}<span class="invalid"><AlertTriangle size={18} /></span>{/if}</div>
          {#each instance.initialization.manifestDiagnostics as diagnostic, index (`${diagnostic.code}:${diagnostic.path}:${index}`)}<div class="diagnostic"><strong>{diagnostic.path || diagnostic.code}</strong><span>{diagnostic.message}</span></div>{/each}
          <p class="note">{instance.configuration.exists ? 'Detection is read-only. Continue setup to review the current local Instance; replacing it requires an explicit reset.' : 'Importing creates .rootlet/instance.json as local authority. The TOML remains an optional declaration source.'}</p>
        {:else}
          {#if setupIdentityLocked}<div class="message"><AlertTriangle size={16} /><span>Setup is complete, so launch identity is locked. {usesJava ? 'Name, memory, and runtime selection remain editable.' : 'The display name remains editable.'}</span></div>{/if}
          <div class="steps">
            <section><div class="step-title"><span>1</span><div><strong>Workload</strong><small>The selected launch method determines the supported workload contract.</small></div></div><label class="game-label"><Gamepad2 size={16} /> Type<select bind:value={game} disabled><option value="minecraft-java">Minecraft: Java Edition</option><option value="generic-server">Generic server process</option></select></label></section>
            <section><div class="step-title"><span>2</span><div><strong>Launch method</strong><small>Choose one explicit process contract.</small></div></div><div class="method-grid"><button type="button" disabled={setupIdentityLocked} class={{ active: method === 'managed' }} onclick={() => selectLaunchMethod('managed')}><Box size={19} /><strong>Managed server</strong><span>Prepare verified Vanilla, Fabric, or NeoForge provider output.</span></button><button type="button" disabled={setupIdentityLocked} class={{ active: method === 'existing-jar' }} onclick={() => selectLaunchMethod('existing-jar')}><Gamepad2 size={19} /><strong>Existing server JAR</strong><span>Launch a Minecraft server JAR already in the Instance root.</span></button><button type="button" disabled={setupIdentityLocked} class={{ active: method === 'script' }} onclick={() => selectLaunchMethod('script')}><FileInput size={19} /><strong>Script</strong><span>Run an explicitly selected Unix or Windows launcher.</span></button><button type="button" disabled={setupIdentityLocked} class={{ active: method === 'exec' }} onclick={() => selectLaunchMethod('exec')}><Terminal size={19} /><strong>Executable</strong><span>Run one executable directly without a shell command string.</span></button></div></section>
            <section>
              <div class="step-title"><span>3</span><div><strong>Launch details</strong><small>{usesJava ? 'Provider and Java identity stay editable until setup completes.' : 'Targets and arguments are passed as exact process values.'}</small></div></div>
              <div class="fields">
                <label>Name<input bind:value={name} /></label>
                {#if usesJava}
                  {#if method === 'managed'}<label>Minecraft version<select value={version} disabled={setupIdentityLocked || versionCatalogLoading} onchange={(event) => selectManagedMinecraftVersion(event.currentTarget.value)}>{#each versionOptions as release (release)}<option value={release}>{release}</option>{/each}</select>{#if versionCatalogLoading}<small class="version-note">Loading official Mojang releases…</small>{:else if versionCatalogError}<small class="field-error" role="alert">{versionCatalogError}</small>{:else if versionCatalogStale}<small class="version-note">Showing the last available Mojang release catalog while the provider is unavailable.</small>{/if}</label>{/if}
                  <label>Platform<select value={platform} disabled={setupIdentityLocked} onchange={(event) => selectManagedPlatform(event.currentTarget.value as Platform)}><option value="vanilla">Vanilla</option><option value="fabric">Fabric</option><option value="neoforge">NeoForge</option><option value="forge" disabled={method === 'managed'}>Forge{method === 'managed' ? ' · not managed yet' : ''}</option></select></label>
                  {#if method === 'managed' && platform !== 'vanilla'}<label>{platformLabel(platform)} version<select bind:value={platformVersion} disabled={setupIdentityLocked || platformVersionOptions.length === 0}>{#each platformVersionOptions as exactVersion (exactVersion)}<option value={exactVersion}>{exactVersion}</option>{/each}</select></label>{/if}
                  <label>Initial RAM<input bind:value={initialHeap} placeholder="1G" spellcheck="false" /></label>
                  <label>Maximum RAM<input bind:value={maximumHeap} placeholder="4G" spellcheck="false" /></label>
                  {#if heapError}<small class="field-error wide" role="alert">{heapError}</small>{/if}
                  {#if platformVersionError}<small class="field-error wide" role="alert">{platformVersionError}</small>{/if}
                  {#if managedPlatformError}<small class="field-error wide" role="alert">{managedPlatformError}</small>{/if}
                  {#if method === 'existing-jar'}<label class="wide">JAR path inside Instance root<input bind:value={jar} placeholder="server.jar" disabled={setupIdentityLocked} /></label><label>Required Java major<input inputmode="numeric" pattern="[1-9]\d*" bind:value={javaMajor} placeholder="21" disabled={setupIdentityLocked} /></label><small class="java-major-note">Confirm the required Java major with the server distribution.</small>{#if javaMajorError}<small class="field-error wide" role="alert">{javaMajorError}</small>{/if}{/if}
                {:else}
                  {#if method === 'script'}<label>Unix script<input bind:value={scriptUnix} placeholder="run.sh" disabled={setupIdentityLocked} /></label><label>Windows script<input bind:value={scriptWindows} placeholder="run.bat" disabled={setupIdentityLocked} /></label>{:else}<label class="wide">Executable command or relative path<input bind:value={execCommand} placeholder="bin/server" disabled={setupIdentityLocked} /></label>{/if}
                  <label class="wide">Arguments<input bind:value={processArgsText} placeholder='--port 25565 --name "My server"' disabled={setupIdentityLocked} /><small class="version-note">Whitespace separates values; use quotes to preserve spaces. No shell expansion is performed.</small></label>
                  {#if processArguments.error}<small class="field-error wide" role="alert">{processArguments.error}</small>{/if}
                  {#if targetError}<small class="field-error wide" role="alert">{targetError}</small>{/if}
                  <label>Stop method<select bind:value={stopMethod} disabled={setupIdentityLocked}><option value="stdin">stdin command</option><option value="terminate">Terminate</option><option value="kill">Kill immediately</option></select></label>
                  {#if stopMethod === 'stdin'}<label>Stop command<input bind:value={stopCommand} placeholder="stop" disabled={setupIdentityLocked} /></label>{/if}
                  {#if stopMethod !== 'kill'}<label>Stop timeout seconds<input inputmode="numeric" pattern="[1-9]\d*" bind:value={stopTimeout} placeholder="30" disabled={setupIdentityLocked} /></label>{/if}
                  {#if stopError}<small class="field-error wide" role="alert">{stopError}</small>{/if}
                {/if}
              </div>
            </section>
            {#if usesJava}<section><div class="step-title"><span>4</span><div><strong>Java runtime</strong><small>Rootlet rescans the managed library and system locations before creating the Instance.</small></div></div><div class="java-runtime-card"><span class="java-icon"><Coffee size={19} /></span><label>Runtime<select bind:value={javaRuntime} disabled={runtimeLoading}><option value="auto">Match the required Java version</option>{#each validRuntimes as candidate (candidate.id)}<option value={candidate.id}>{candidate.displayName} · Java {candidate.major ?? '?'}</option>{/each}</select></label><button type="button" disabled={runtimeLoading} onclick={scanJavaRuntimes}><span class:spin={runtimeLoading}><RefreshCw size={14} /></span> {runtimeLoading ? 'Scanning…' : 'Scan again'}</button><p>{#if runtimeError}<span class="field-error">{runtimeError}</span>{:else if validRuntimes.length > 0}Found {validRuntimes.length} reusable runtime{validRuntimes.length === 1 ? '' : 's'}. {method === 'managed' ? 'Auto-select waits for provider metadata, then chooses the exact declared Java major.' : 'Auto-select uses the required Java major above.'} Select a specific runtime only as an override.{:else if runtimeLoading}Checking installed Java runtimes…{:else if method === 'managed'}No reusable Java runtime was found. Managed preparation will install the exact provider-declared Java major before launch.{:else}No reusable Java runtime was found. Install the required Java major from <a href="/settings">Settings</a> before launch.{/if}</p></div></section>{/if}
          </div>
        {/if}
      </div>

      <footer>
        <button type="button" class="secondary" disabled={saving} onclick={() => transition('dismiss')}>Later</button>
        {#if prompt}
          <button type="button" class="primary" disabled={saving} onclick={beginGuidedSetup}>Initialize Instance</button>
        {:else if !wizard}
          <button type="button" disabled={saving || runtimeLoading} onclick={beginGuidedSetup}>{instance.configuration.exists ? 'Continue setup' : 'Set up another way'}</button>
          {#if !instance.configuration.exists}<button type="button" class="primary" disabled={saving || !instance.initialization.manifestValid} onclick={importDetectedManifest}>{saving ? 'Importing…' : 'Import instance.toml'}</button>{/if}
        {:else}
          {#if instance.initialization.manifestExists}<button type="button" disabled={saving} onclick={() => transition('back-to-detected')}>Back to detected file</button>{/if}
          <button type="button" class="primary" disabled={saving || (usesJava && runtimeLoading) || (method === 'managed' && versionCatalogLoading) || !canCreate} onclick={createFromWizard}>{saving ? existing ? 'Saving…' : 'Creating…' : usesJava && runtimeLoading ? 'Scanning Java…' : method === 'managed' && versionCatalogLoading ? 'Loading releases…' : existing ? 'Save and continue' : 'Create Instance'}</button>
        {/if}
      </footer>
    </div>
  </dialog>
{/if}

<style>
  dialog { width: min(760px, calc(100vw - 28px)); max-height: calc(100vh - 32px); padding: 0; overflow: hidden; border: 1px solid var(--line-strong); border-radius: 16px; background: var(--surface); color: var(--text); box-shadow: 0 24px 90px #000c; } dialog::backdrop { background: #06080ddd; backdrop-filter: blur(6px); }
  .shell { display: grid; grid-template-rows: auto minmax(0, 1fr) auto; max-height: calc(100vh - 34px); } header { display: grid; grid-template-columns: auto 1fr auto; gap: 13px; padding: 20px 22px; border-bottom: 1px solid var(--line); } .mark { display: grid; place-items: center; width: 42px; height: 42px; border-radius: 11px; background: #88a9c61a; color: var(--accent); } header span { color: var(--accent); font-size: .66rem; font-weight: 800; letter-spacing: .13em; } h2 { margin: 3px 0; font-size: 1.15rem; } header p, .note { margin: 0; color: var(--muted); font-size: .77rem; line-height: 1.5; } .close { align-self: start; padding: 5px; border: 0; background: transparent; color: var(--muted); }
  .body { min-height: 280px; padding: 20px 22px; overflow: auto; } .message, .diagnostic { display: flex; gap: 9px; padding: 10px; border-radius: 8px; } .error, .diagnostic { color: var(--danger); background: #c9827014; } .message span { flex: 1; }
  .detected-card, .consent-card { display: grid; grid-template-columns: auto 1fr auto; gap: 12px; align-items: center; padding: 16px; border: 1px solid var(--line); border-radius: 11px; background: var(--surface-raised); } .detected-card div, .consent-card > div:last-child { display: grid; gap: 4px; } .detected-card span, .consent-card span { color: var(--muted); font-size: .76rem; line-height: 1.5; } .consent-card { grid-template-columns: auto 1fr; padding: 22px; } .consent-mark { display: grid; place-items: center; width: 48px; height: 48px; border-radius: 12px; background: #88a9c614; color: var(--accent); } .valid { color: var(--accent); } .invalid { color: var(--danger); } .diagnostic { display: grid; gap: 2px; margin-top: 7px; font-size: .75rem; } .diagnostic span { color: var(--text); } .note { margin-top: 14px; }
  .steps { display: grid; gap: 18px; } section { display: grid; gap: 11px; } .step-title { display: flex; gap: 9px; align-items: center; } .step-title > span { display: grid; place-items: center; width: 24px; height: 24px; border-radius: 50%; background: var(--accent); color: #18232d; font-size: .72rem; font-weight: 900; } .step-title div { display: grid; gap: 2px; } .step-title small { color: var(--muted); font-size: .7rem; }
  label { display: grid; gap: 6px; color: var(--muted); font-size: .72rem; font-weight: 700; } .game-label { grid-template-columns: auto auto 1fr; align-items: center; } input, select { width: 100%; box-sizing: border-box; padding: 9px 10px; border: 1px solid var(--line); border-radius: 8px; background: var(--surface-soft); color: var(--text); font: inherit; } .method-grid, .fields { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 9px; } .method-grid { grid-template-rows: repeat(2, minmax(112px, 1fr)); } .method-grid button { height: 100%; display: grid; grid-template-columns: auto 1fr; align-content: start; gap: 5px 8px; text-align: left; } .method-grid button span { grid-column: 1 / -1; color: var(--muted); font-size: .7rem; font-weight: 500; line-height: 1.4; } .method-grid button.active { border-color: var(--accent); background: #88a9c612; color: var(--accent); } .wide { grid-column: 1 / -1; }
  .field-error { color: var(--danger); font-size: .7rem; }
  .version-note { align-self: end; color: var(--muted); font-size: .68rem; line-height: 1.45; }
  .java-major-note { align-self: end; color: var(--muted); font-size: .68rem; line-height: 1.45; }
  .java-runtime-card { display: grid; grid-template-columns: auto minmax(0, 1fr) auto; align-items: end; gap: 10px; padding: 13px; border: 1px solid var(--line); border-radius: 10px; background: var(--surface-raised); } .java-icon { align-self: center; color: var(--accent); } .java-runtime-card > p { grid-column: 2 / -1; margin: 0; color: var(--muted); font-size: .7rem; line-height: 1.5; } .java-runtime-card a { color: var(--accent); } .spin { display: inline-flex; animation: spin .9s linear infinite; } @keyframes spin { to { transform: rotate(360deg); } }
  button { display: inline-flex; align-items: center; justify-content: center; gap: 7px; padding: 8px 11px; border: 1px solid var(--line); border-radius: 8px; background: var(--surface-raised); color: var(--text); cursor: pointer; font-weight: 750; } button.primary { border-color: transparent; background: var(--accent); color: #18232d; } button:disabled { opacity: .4; cursor: not-allowed; }
  footer { display: flex; justify-content: flex-end; gap: 8px; padding: 15px 22px; border-top: 1px solid var(--line); } .secondary { margin-right: auto; border-color: transparent; background: transparent; color: var(--muted); }
  @media (max-width: 600px) { header { padding: 16px; } .body { padding: 16px; } .method-grid, .fields { grid-template-columns: 1fr; } .method-grid { grid-template-rows: repeat(4, minmax(112px, 1fr)); } .wide { grid-column: auto; } .java-runtime-card { grid-template-columns: auto 1fr; align-items: center; } .java-runtime-card label, .java-runtime-card > p { grid-column: 1 / -1; } .java-runtime-card button { grid-column: 1 / -1; } footer { padding: 13px 16px; flex-wrap: wrap; } footer button { flex: 1; } .secondary { flex: 0 0 100%; order: 3; } }
</style>
