import { writable, type Writable } from 'svelte/store';
import type { BootstrapConfirmation, InstanceImportPreview } from '#lib/api/rootlet.ts';
import type { LiveReadScope } from '#lib/live-updates.js';

export type ServerStatus = 'online' | 'offline' | 'preparing' | 'starting' | 'stopping';

export interface RCONStatus {
  enabled: boolean;
  connected: boolean;
  playersKnown: boolean;
  address?: string;
  lastError?: string;
  lastCheck?: string;
  playerCount: number;
  maxPlayers: number;
}

export type ReadinessState = 'ready' | 'pending' | 'missing' | 'blocked' | 'inactive' | 'unknown';
export type SetupAction = 'initialize' | 'import' | 'configuration' | 'export' | 'prepare' | 'server' | 'eula' | 'rcon';
export type QuickSetupAction = Extract<SetupAction, 'server' | 'eula' | 'rcon'>;

export interface Diagnostic {
  severity: 'error' | 'warning';
  code: string;
  path: string;
  message: string;
}

export type StopPolicy =
  | { method: 'stdin'; command: string; timeoutSeconds: number }
  | { method: 'terminate'; command: null; timeoutSeconds: number }
  | { method: 'kill'; command: null; timeoutSeconds: null };

export interface JavaProcess {
  mode?: 'jar' | 'argfile';
  minimumVersion: number | null;
  initialHeap: string | null;
  maximumHeap: string | null;
  jvmArgs: string[];
  jar?: string | null;
  unixArgsFile?: string | null;
  windowsArgsFile?: string | null;
}

export interface ScriptProcess {
  unix: string | null;
  windows: string | null;
}

export type ProcessDefinition =
  | { family: 'java'; java: JavaProcess & { args: string[] }; stop: StopPolicy }
  | { family: 'script'; script: ScriptProcess & { args: string[] }; stop: StopPolicy }
  | { family: 'exec'; exec: { command: string; args: string[] }; stop: StopPolicy };

export type SetupDefinition =
  | { mode: 'managed'; managed: { installer: string | null }; hook?: never; external?: never }
  | { mode: 'hook'; hook: { unix: string | null; windows: string | null; args: string[]; timeoutSeconds: number }; managed?: never; external?: never }
  | { mode: 'external'; external: Record<string, never>; managed?: never; hook?: never };

export interface InstanceDefinition {
  name: string | null;
  kind: string;
  config: Record<string, unknown>;
  setup: SetupDefinition;
  process: ProcessDefinition;
}

export interface InstanceLocalState {
  java: { runtime: string } | null;
  setup:
    | { mode: 'managed'; managed: Record<string, never>; hook?: never; external?: never }
    | { mode: 'hook'; hook: Record<string, never>; managed?: never; external?: never }
    | { mode: 'external'; external: Record<string, never>; managed?: never; hook?: never };
}

export interface InstanceConfigurationStatus {
  identityLocked: boolean;
  state: 'absent' | 'valid' | 'error';
  exists: boolean;
  revision: string | null;
  path: string;
  diagnostics: Diagnostic[];
}

export interface DriverDescriptor {
  id?: string;
  label?: string;
  capabilities: string[];
}

export interface LaunchSummary {
  ready: boolean;
  type?: string;
  java?: string;
  javaRuntime?: string;
  javaRuntimeSelection?: string;
  javaSource?: string;
  javaVendor?: string;
  javaRuntimeVersion?: string;
  javaVersion?: number;
  initialMemory?: string;
  maximumMemory?: string;
  jvmArgs: string[];
  serverArgs: string[];
  target?: string;
  resolvedCommand: string[];
  error?: string;
  warnings: string[];
}

export interface ReadinessCheck {
  id: string;
  state: ReadinessState;
  label: string;
  detail?: string;
  action?: SetupAction;
  optional?: boolean;
}

export interface InstanceFact {
  key: string;
  value: string;
}

export interface PreparationPlanStep {
  id: string;
  label: string;
  detail: string;
  decision: 'run' | 'conditional' | 'skip' | 'blocked';
}

export interface PreparationStep extends PreparationPlanStep {
  state: 'pending' | 'running' | 'completed' | 'skipped' | 'failed';
  completed?: number;
  total?: number;
  unit?: 'bytes';
}

export interface PreparationProgress {
  attempt: number;
  state: 'running' | 'succeeded' | 'failed';
  currentStep?: string;
  currentAction: string;
  percent: number;
  steps: PreparationStep[];
}

export interface Instance {
  name: string;
  version?: string;
  root: string;
  configuration: InstanceConfigurationStatus;
  driver: DriverDescriptor;
  launch: LaunchSummary;
  readiness: ReadinessCheck[];
  facts: InstanceFact[];
  preparationPlan: PreparationPlanStep[];
  configured: boolean;
  deployment: {
    state: 'uninitialized' | 'pending' | 'failed' | 'ready';
    mode?: string;
    platform?: string;
    version?: string;
    artifact?: { id: string; algorithm: string; digest: string };
    generatedMode?: string;
    preparationError?: string;
  };
  initialization: {
    state: 'loading' | 'empty' | 'manifest-detected' | 'local-error' | 'ready';
    manifestExists: boolean;
    manifestValid: boolean;
    manifestInspectError?: string;
    manifestDiagnostics: Diagnostic[];
  };
}

export interface Runtime {
  status: ServerStatus;
  pid?: number;
  startedAt?: string;
  maxPlayers: number;
  players: string[];
  rcon: RCONStatus;
  preparation?: PreparationProgress;
}

export interface LogBatch {
  cursor: number;
  lines: string[];
  reset: boolean;
  hasMore: boolean;
}

export const fallbackInstance: Instance = {
  name: 'Server Instance',
  root: 'Connecting...',
  configuration: { identityLocked: false, state: 'absent', exists: false, revision: null, path: '.rootlet/instance.json', diagnostics: [] },
  driver: { capabilities: [] },
  launch: {
    ready: false,
    jvmArgs: [],
    serverArgs: [],
    resolvedCommand: [],
    warnings: []
  },
  readiness: [],
  facts: [],
  preparationPlan: [],
  configured: false,
  deployment: { state: 'uninitialized' },
  initialization: { state: 'loading', manifestExists: false, manifestValid: false, manifestDiagnostics: [] }
};

export const fallbackRuntime: Runtime = {
  status: 'offline',
  maxPlayers: 20,
  players: [],
  rcon: {
    enabled: false,
    connected: false,
    playersKnown: false,
    playerCount: 0,
    maxPlayers: 0
  }
};

export interface ServerContext {
  instance: Writable<Instance>;
  runtime: Writable<Runtime>;
  preparation: Writable<PreparationProgress | null>;
  logs: Writable<string[]>;
  loading: Writable<boolean>;
  actionPending: Writable<boolean>;
  settingsDirty: Writable<boolean>;
  configurationVersion: Writable<number>;
  refreshAll: () => Promise<void>;
  refreshInstance: () => Promise<void>;
  initializeInstance: () => Promise<void>;
  reviewInstanceImport: (preview: InstanceImportPreview) => Promise<void>;
  confirmInitialization: (confirmation: BootstrapConfirmation) => void;
  getServerEpoch: () => string | null;
  captureLiveRead: () => LiveReadScope;
  prepareInstance: () => Promise<boolean>;
  serverAction: (action: 'start' | 'stop') => Promise<boolean>;
  sendCommand: (command: string) => Promise<boolean>;
}

export const serverContextKey = Symbol('rootlet-server');

// Construct per layout instance: existing context consumers require Writable
// stores, and no request/user state is shared through module-level singletons.
export function createServerStores() {
  return {
    instance: writable<Instance>(fallbackInstance),
    runtime: writable<Runtime>(fallbackRuntime),
    preparation: writable<PreparationProgress | null>(null),
    logs: writable<string[]>([]),
    loading: writable(true),
    actionPending: writable(false),
    settingsDirty: writable(false),
    configurationVersion: writable(0)
  };
}
