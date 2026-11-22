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

export interface Overview {
  name: string;
  root: string;
  jar?: string;
  jarCandidates: string[];
  java: string;
  initialMemory: string;
  maxMemory: string;
  propertiesExists: boolean;
  eulaAccepted: boolean;
  motd?: string;
  port: number;
  maxPlayers: number;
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
}

export const fallbackOverview: Overview = {
  name: 'Minecraft Server',
  root: 'Connecting...',
  jarCandidates: [],
  java: 'java',
  initialMemory: '1G',
  maxMemory: '2G',
  propertiesExists: false,
  eulaAccepted: false,
  port: 25565,
  maxPlayers: 20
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
  overview: Writable<Overview>;
  runtime: Writable<Runtime>;
  logs: Writable<string[]>;
  loading: Writable<boolean>;
  actionPending: Writable<boolean>;
  settingsDirty: Writable<boolean>;
  refreshAll: () => Promise<void>;
  refreshOverview: () => Promise<void>;
  serverAction: (action: 'start' | 'stop') => Promise<void>;
  sendCommand: (command: string) => Promise<boolean>;
}

export const serverContextKey = Symbol('rootlet-server');
