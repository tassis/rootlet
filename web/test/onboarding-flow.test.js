// @ts-nocheck
import assert from 'node:assert/strict';
import test from 'node:test';
import { onboardingEntryPhase, transitionOnboarding } from '../src/lib/onboarding-flow.js';

const offline = {
  restart: false,
  loading: false,
  runtimeStatus: 'offline',
  initializationState: 'empty',
  manifestExists: false,
  manifestInspectError: ''
};

test('detected manifest advances to guided setup without hiding the dialog', () => {
  const detected = onboardingEntryPhase({
    ...offline,
    initializationState: 'manifest-detected',
    manifestExists: true
  });
  assert.equal(detected, 'detected');
  assert.equal(transitionOnboarding(detected, 'start-guided'), 'guided');
});

test('empty roots prompt before guided setup', () => {
  assert.equal(onboardingEntryPhase(offline), 'prompt');
  assert.equal(transitionOnboarding('prompt', 'start-guided'), 'guided');
});

test('restart opens detected review or guided setup directly', () => {
  assert.equal(onboardingEntryPhase({ ...offline, restart: true, manifestExists: true }), 'detected');
  assert.equal(onboardingEntryPhase({ ...offline, restart: true }), 'guided');
});

test('busy or online instances remain hidden', () => {
  assert.equal(onboardingEntryPhase({ ...offline, loading: true }), 'hidden');
  assert.equal(onboardingEntryPhase({ ...offline, runtimeStatus: 'online' }), 'hidden');
});

test('back, dismiss, and completion have explicit destinations', () => {
  assert.equal(transitionOnboarding('guided', 'back-to-detected'), 'detected');
  assert.equal(transitionOnboarding('guided', 'dismiss'), 'hidden');
  assert.equal(transitionOnboarding('detected', 'complete'), 'hidden');
});
