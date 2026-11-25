// @ts-nocheck
import assert from 'node:assert/strict';
import test from 'node:test';
import { preserveManifestInspection } from '../src/lib/instance-refresh.js';

const snapshot = (configurationExists, manifestExists, manifestInspectError = '') => ({
  configuration: { exists: configurationExists },
  initialization: { state: 'ready', manifestExists, manifestValid: manifestExists, manifestDiagnostics: [], manifestInspectError }
});

test('ordinary polling preserves the latest explicit manifest detection', () => {
  const current = snapshot(true, true);
  const refreshed = snapshot(true, false);
  refreshed.initialization.state = 'local-error';
  assert.equal(preserveManifestInspection(current, refreshed, false).initialization.manifestExists, true);
  assert.equal(refreshed.initialization.state, 'local-error');
});

test('a later explicit inspection replaces prior detection state', () => {
  const current = snapshot(true, true);
  const refreshed = snapshot(true, false);
  assert.equal(preserveManifestInspection(current, refreshed, true).initialization.manifestExists, false);
});

test('polling does not preserve inspection state after local authority is removed', () => {
  const current = snapshot(true, false, 'inspection failed');
  const refreshed = snapshot(false, false);
  assert.equal(preserveManifestInspection(current, refreshed, false).initialization.manifestInspectError, '');
});
