// @ts-nocheck
import assert from 'node:assert/strict';
import test from 'node:test';
import { externalMinecraftMetadata, minecraftVersionCatalogAllowsSave, minecraftVersionOptions, selectMinecraftVersion } from '../src/lib/minecraft-versions.js';

test('new setup selects the Mojang-declared latest release', () => {
  assert.equal(selectMinecraftVersion('', '1.21.4', true), '1.21.4');
});

test('existing setup preserves a configured version outside the current catalog', () => {
  assert.equal(selectMinecraftVersion('1.20.1', '1.21.4', false), '1.20.1');
  assert.deepEqual(minecraftVersionOptions('1.20.1', ['1.21.4', '1.21.3']), ['1.20.1', '1.21.4', '1.21.3']);
});

test('catalog failure blocks new setup but not edits to initialized setup', () => {
  assert.equal(minecraftVersionCatalogAllowsSave(false, 'provider unavailable'), false);
  assert.equal(minecraftVersionCatalogAllowsSave(true, 'provider unavailable'), true);
  assert.equal(minecraftVersionCatalogAllowsSave(false, ''), true);
});

test('new existing-JAR setup stores platform without hidden versions', () => {
  assert.deepEqual(externalMinecraftMetadata('fabric', undefined, undefined), {
    version: '',
    platform: 'fabric',
    platformVersion: null
  });
});

test('existing-JAR edits preserve compatible metadata and clear it after a platform change', () => {
  const current = { version: '1.20.1', platform: 'fabric', platformVersion: '0.16.9' };
  assert.deepEqual(externalMinecraftMetadata('fabric', 'external', current), current);
  assert.deepEqual(externalMinecraftMetadata('forge', 'external', current), {
    version: '',
    platform: 'forge',
    platformVersion: null
  });
});

test('existing-JAR edits do not preserve partial hidden version metadata', () => {
  assert.deepEqual(externalMinecraftMetadata('fabric', 'external', {
    version: '1.20.1',
    platform: 'fabric',
    platformVersion: null
  }), {
    version: '',
    platform: 'fabric',
    platformVersion: null
  });
});
