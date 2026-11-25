// @ts-nocheck
import assert from 'node:assert/strict';
import test from 'node:test';
import catalog from '../src/lib/managed-version-catalog.json' with { type: 'json' };
import {
  managedMinecraftVersionOptions,
  managedPlatformVersionOptions,
  preferredManagedMinecraftVersion,
  preferredManagedPlatformVersion
} from '../src/lib/managed-versions.js';

test('maintained catalog has complete unique compatibility entries', () => {
  assert.equal(catalog.schemaVersion, 1);
  assert.match(catalog.updatedAt, /^\d{4}-\d{2}-\d{2}$/);
  for (const compatibility of Object.values(catalog.platforms)) {
    for (const [minecraftVersion, platformVersions] of Object.entries(compatibility)) {
      assert.ok(catalog.minecraft.includes(minecraftVersion));
      assert.ok(platformVersions.length > 0);
      assert.equal(new Set(platformVersions).size, platformVersions.length);
    }
  }
});

test('managed modloader Minecraft choices come from the maintained catalog', () => {
  const provider = ['1.21.4', '1.21.1', '1.20.2', '1.20.1'];
  assert.deepEqual(managedMinecraftVersionOptions('', provider, 'fabric'), ['1.21.1', '1.20.2', '1.20.1']);
  assert.deepEqual(managedMinecraftVersionOptions('', provider, 'neoforge'), ['1.21.1', '1.20.2', '1.20.1']);
  assert.deepEqual(managedMinecraftVersionOptions('', provider, 'vanilla'), provider);
});

test('platform choices are exact and follow the selected Minecraft version', () => {
  assert.deepEqual(managedPlatformVersionOptions('fabric', '1.21.1'), ['0.20.1', '0.16.9']);
  assert.deepEqual(managedPlatformVersionOptions('neoforge', '1.20.2'), ['20.2.93', '20.2.92', '20.2.91']);
  assert.equal(preferredManagedPlatformVersion('neoforge', '1.21.1', 'missing'), '21.1.267');
});

test('initialized exact versions remain selectable when the catalog changes', () => {
  assert.deepEqual(managedMinecraftVersionOptions('1.19.4', ['1.21.1'], 'fabric'), ['1.19.4', '1.21.1']);
  assert.deepEqual(managedPlatformVersionOptions('fabric', '1.21.1', '0.15.0'), ['0.15.0', '0.20.1', '0.16.9']);
});

test('changing managed platform selects a maintained compatible pair', () => {
  const provider = ['1.21.4', '1.21.1', '1.20.2', '1.20.1'];
  assert.equal(preferredManagedMinecraftVersion('fabric', '1.21.4', provider), '1.21.1');
  assert.equal(preferredManagedPlatformVersion('fabric', '1.21.1', ''), '0.20.1');
});
