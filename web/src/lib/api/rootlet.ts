import type { LogBatch, Overview, Runtime } from '#lib/rootlet.ts';
import { apiRequest } from '#lib/api/client.ts';

export interface SettingOption {
  value: string;
  label: string;
}

export interface SettingField {
  key: string;
  group: string;
  label: string;
  type: 'text' | 'number' | 'boolean' | 'select';
  default: string;
  description: string;
  options?: SettingOption[];
  min?: number;
  max?: number;
}

export interface ServerSettingsDocument {
  exists: boolean;
  properties: Record<string, string>;
  fields: SettingField[];
  raw: string;
  revision: string;
  unknownKeys: string[];
  modifiedAt?: string;
}

export interface ServerSettingsUpdate {
  properties?: Record<string, string>;
  raw?: string;
  revision: string;
}

const routes = {
  overview: '/api/v1/overview',
  runtime: '/api/v1/runtime',
  logs: (after: number) => `/api/v1/server/logs?${new URLSearchParams({ after: String(after) })}`,
  action: (action: 'start' | 'stop') => `/api/v1/server/${action}`,
  command: '/api/v1/server/command',
  settings: '/api/v1/server/settings'
};

export function getOverview() {
  return apiRequest<Overview>(routes.overview, undefined, 'Overview request failed');
}

export function getRuntime() {
  return apiRequest<Runtime>(routes.runtime, undefined, 'Runtime request failed');
}

export function getServerLogs(after: number) {
  return apiRequest<LogBatch>(routes.logs(after), undefined, 'Log request failed');
}

export function runServerAction(action: 'start' | 'stop') {
  return apiRequest<{ message: string }>(routes.action(action), { method: 'POST' }, `${action} failed`);
}

export function sendServerCommand(command: string) {
  return apiRequest<{ message: string }>(routes.command, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ command })
  }, 'Command failed');
}

export function getServerSettings() {
  return apiRequest<ServerSettingsDocument>(routes.settings, undefined, 'Unable to load server settings');
}

export function saveServerSettings(update: ServerSettingsUpdate) {
  return apiRequest<ServerSettingsDocument>(routes.settings, {
    method: 'PUT',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(update)
  }, 'Unable to save server settings');
}
