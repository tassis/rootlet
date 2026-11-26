import type { Diagnostic, InstanceDefinition, ProcessDefinition } from '#lib/rootlet.ts';

export interface ProviderDescriptor {
  kind: string;
  label: string;
  capabilities: string[];
}

export type DraftProcess = ProcessDefinition extends infer P
  ? P extends ProcessDefinition ? Omit<P, 'stop'> & { stop?: P['stop'] } : never
  : never;

export interface OnboardingDraft {
  kind: string;
  name?: string | null;
  config?: Record<string, unknown> | null;
  setup?: InstanceDefinition['setup'] | null;
  process?: DraftProcess | null;
  runtimeId?: string;
}

export interface OnboardingField {
  key: string;
  label: string;
  type: 'text' | 'select' | 'number' | 'boolean' | 'argv';
  required: boolean;
  suggestedValue?: unknown;
  options?: { value: unknown; label: string }[];
  optionsStatus?: 'ready' | 'needs-input' | 'unavailable';
  needs?: string[];
}

export interface OnboardingDescription {
  groups: { id: string; label: string; fields: OnboardingField[] }[];
  missingParameters: string[];
  diagnostics: Diagnostic[];
  canSubmit: boolean;
  catalog?: { state: 'fresh' | 'stale' | 'unavailable'; revision?: string; message?: string };
}
