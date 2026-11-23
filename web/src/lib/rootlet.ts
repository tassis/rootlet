import type { Writable } from 'svelte/store';

export type ServerStatus = 'online' | 'offline' | 'starting' | 'stopping';

export interface RCONStatus {
  enabled: boolean;
  connected: boolean;
  address?: string;
  lastError?: string;
  lastCheck?: string;
  playerCount: number;
  maxPlayers: number;
}

export type ReadinessState = 'ready' | 'missing' | 'blocked' | 'inactive' | 'unknown';
export type SetupAction = 'manifest' | 'driver' | 'launch' | 'server' | 'eula' | 'rcon';

export interface DriverDescriptor {
  id?: string;
  label?: string;
  capabilities: string[];
}

export interface ManifestStatus {
  exists: boolean;
  valid: boolean;
  error?: string;
}

export interface LaunchSummary {
  ready: boolean;
  type?: string;
  java?: string;
  javaRuntime?: string;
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
}

export interface ReadinessCheck {
  id: string;
  state: ReadinessState;
  label: string;
  detail?: string;
  action?: SetupAction;
}

export interface InstanceFact {
  key: string;
  value: string;
}

export interface Instance {
  name: string;
  version?: string;
  root: string;
  manifest: ManifestStatus;
  driver: DriverDescriptor;
  launch: LaunchSummary;
  readiness: ReadinessCheck[];
  facts: InstanceFact[];
  configured: boolean;
}

export interface Runtime {
  status: ServerStatus;
  pid?: number;
  startedAt?: string;
  maxPlayers: number;
  players: string[];
  rcon: RCONStatus;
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
  manifest: { exists: false, valid: false },
  driver: { capabilities: [] },
  launch: {
    ready: false,
    jvmArgs: [],
    serverArgs: [],
    resolvedCommand: []
  },
  readiness: [],
  facts: [],
  configured: false
};

export const fallbackRuntime: Runtime = {
  status: 'offline',
  maxPlayers: 20,
  players: [],
  rcon: {
    enabled: false,
    connected: false,
    playerCount: 0,
    maxPlayers: 0
  }
};

export interface ServerContext {
  instance: Writable<Instance>;
  runtime: Writable<Runtime>;
  logs: Writable<string[]>;
  loading: Writable<boolean>;
  actionPending: Writable<boolean>;
  settingsDirty: Writable<boolean>;
  refreshAll: () => Promise<void>;
  refreshInstance: () => Promise<void>;
  serverAction: (action: 'start' | 'stop') => Promise<boolean>;
  sendCommand: (command: string) => Promise<boolean>;
}

export const serverContextKey = Symbol('rootlet-server');
