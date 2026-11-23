import type { Instance, LogBatch, Runtime } from '#lib/rootlet.ts';
import { apiRequest } from '#lib/api/client.ts';

export interface SettingOption {
  value: string;
  label: string;
}

export interface SettingField {
  key: string;
  group: string;
  label: string;
  type: 'text' | 'password' | 'number' | 'boolean' | 'select';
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

export interface MinecraftLaunchSettings {
  type: 'jar' | 'argfile';
  java?: string;
  javaRuntime?: string;
  javaVersion?: number;
  jar?: string;
  unixArgsFile?: string;
  windowsArgsFile?: string;
  initialMemory: string;
  maximumMemory: string;
  jvmArgs?: string[];
  serverArgs?: string[];
}

export interface CustomLaunchSettings {
  command: string;
  args?: string[];
  workingDirectory: string;
  stopCommand: string;
}

export interface InstanceSettingsDocument {
  driver: string;
  editable: boolean;
  minecraft?: MinecraftLaunchSettings;
  custom?: CustomLaunchSettings;
  revision: string;
}

export interface InstanceSettingsUpdate {
  driver: 'minecraft-java' | 'custom';
  minecraft?: MinecraftLaunchSettings;
  custom?: CustomLaunchSettings;
  revision: string;
}

export interface RootletJavaSettings {
  managedDirectory: string;
  effectiveManagedDirectory: string;
  usesDefault: boolean;
}

export interface RootletSettingsDocument {
  java: RootletJavaSettings;
  revision: string;
  configurationPath: string;
}

export interface RootletSettingsUpdate {
  java: Pick<RootletJavaSettings, 'managedDirectory'>;
  revision: string;
}

export interface JavaRelease {
  major: number;
  releaseName: string;
  version: string;
  packageName?: string;
}

export interface JavaRuntimeDescriptor {
  id: string;
  displayName: string;
  vendor?: string;
  version?: string;
  major?: number;
  source: 'managed' | 'system';
  executable: string;
  valid: boolean;
  error?: string;
  architecture?: string;
  installedRelease?: JavaRelease;
  availableRelease?: JavaRelease;
}

export interface JavaInventory {
  runtimes: JavaRuntimeDescriptor[];
}

export interface JavaCatalog {
  availableReleases: number[];
  availableLtsReleases: number[];
  mostRecentFeatureRelease: number;
  mostRecentLts: number;
  tipVersion: number;
}

const routes = {
  instance: '/api/v1/instance',
  rootletSettings: '/api/v1/settings',
  instanceSettings: '/api/v1/instance/settings',
  javaInventory: '/api/v1/java/inventory',
  javaCatalog: '/api/v1/java/catalog',
  javaInstall: '/api/v1/java/install',
  runtime: '/api/v1/instance/runtime',
  logs: (after: number) => `/api/v1/instance/logs?${new URLSearchParams({ after: String(after) })}`,
  action: (action: 'start' | 'stop') => `/api/v1/instance/${action}`,
  command: '/api/v1/instance/command',
  serverSettings: '/api/v1/configuration',
  acceptEula: '/api/v1/setup/eula'
};

export function getInstance() {
  return apiRequest<Instance>(routes.instance, undefined, 'Instance request failed');
}

export function getInstanceSettings() {
  return apiRequest<InstanceSettingsDocument>(routes.instanceSettings, undefined, 'Unable to load instance settings');
}

export function saveInstanceSettings(update: InstanceSettingsUpdate) {
  return apiRequest<InstanceSettingsDocument>(routes.instanceSettings, {
    method: 'PUT',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(update)
  }, 'Unable to save instance settings');
}

export function getRootletSettings() {
  return apiRequest<RootletSettingsDocument>(routes.rootletSettings, undefined, 'Unable to load Rootlet settings');
}

export function saveRootletSettings(update: RootletSettingsUpdate) {
  return apiRequest<RootletSettingsDocument>(routes.rootletSettings, {
    method: 'PUT',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(update)
  }, 'Unable to save Rootlet settings');
}

export function getJavaInventory() {
  return apiRequest<JavaInventory>(routes.javaInventory, undefined, 'Unable to scan Java runtimes');
}

export function getJavaCatalog() {
  return apiRequest<JavaCatalog>(routes.javaCatalog, undefined, 'Unable to load the Temurin catalog');
}

export function installJavaRuntime(major: number) {
  return apiRequest<JavaRuntimeDescriptor>(routes.javaInstall, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ major })
  }, `Unable to install Temurin ${major}`);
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
  return apiRequest<ServerSettingsDocument>(routes.serverSettings, undefined, 'Unable to load server settings');
}

export function saveServerSettings(update: ServerSettingsUpdate) {
  return apiRequest<ServerSettingsDocument>(routes.serverSettings, {
    method: 'PUT',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(update)
  }, 'Unable to save server settings');
}

export function acceptMinecraftEULA() {
  return apiRequest<{ message: string }>(routes.acceptEula, { method: 'POST' }, 'Unable to accept the Minecraft EULA');
}
