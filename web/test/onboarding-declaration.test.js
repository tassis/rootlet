// @ts-nocheck
import assert from 'node:assert/strict';
import test from 'node:test';
import { generatedOnboardingDeclaration } from '../src/lib/onboarding-declaration.js';

const common = {
  name: 'Server',
  platform: 'vanilla',
  platformVersion: '',
  version: '1.21.1',
  initialHeap: '1G',
  maximumHeap: '4G',
  javaMajor: 21,
  jar: 'server.jar',
  scriptUnix: '',
  scriptWindows: '',
  execCommand: '',
  args: [],
  stopMethod: 'terminate',
  stopCommand: 'stop',
  stopTimeoutSeconds: 30
};

test('managed declarations preserve exact Fabric and NeoForge versions', () => {
  const fabric = generatedOnboardingDeclaration({ ...common, method: 'managed', platform: 'fabric', platformVersion: '0.16.9' });
  const neoforge = generatedOnboardingDeclaration({ ...common, method: 'managed', platform: 'neoforge', platformVersion: '21.1.200' });
  assert.match(fabric, /platform="fabric"\nplatform_version="0\.16\.9"/);
  assert.match(neoforge, /platform="neoforge"\nplatform_version="21\.1\.200"/);
});

test('script declarations keep platform targets and exact argv', () => {
  const declaration = generatedOnboardingDeclaration({
    ...common,
    method: 'script',
    scriptUnix: 'run.sh',
    scriptWindows: 'run.bat',
    args: ['--name', 'My server']
  });
  assert.match(declaration, /kind="generic-server"/);
  assert.match(declaration, /\[process\.script\]\nunix="run\.sh"\nwindows="run\.bat"\nargs=\["--name","My server"\]/);
  assert.match(declaration, /\[process\.stop\]\nmethod="terminate"\ntimeout_seconds=30/);
});

test('exec declarations keep one command and exact argv', () => {
  const declaration = generatedOnboardingDeclaration({
    ...common,
    method: 'exec',
    execCommand: 'bin/server',
    args: ['--port', '25565'],
    stopMethod: 'kill'
  });
  assert.match(declaration, /\[process\.exec\]\ncommand="bin\/server"\nargs=\["--port","25565"\]/);
  assert.match(declaration, /\[process\.stop\]\nmethod="kill"/);
  assert.doesNotMatch(declaration, /timeout_seconds/);
});
