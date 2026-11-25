// @ts-nocheck
import assert from 'node:assert/strict';
import test from 'node:test';
import { formatArguments, parseArguments } from '../src/lib/arguments.js';

test('parses spaces, quotes, and targeted escapes', () => {
  assert.deepEqual(parseArguments(`nogui --name "My server" 'literal value' escaped\\ value`), [
    'nogui', '--name', 'My server', 'literal value', 'escaped value'
  ]);
});

test('preserves ordinary Windows path backslashes', () => {
  assert.deepEqual(parseArguments(String.raw`--path C:\servers\rootlet`), ['--path', String.raw`C:\servers\rootlet`]);
});

test('reports unclosed quotes', () => {
  assert.throws(() => parseArguments(`--name "unfinished`), /Unclosed double quote/);
});

test('formats every argv value for exact round trips', () => {
  const args = [
    '', 'nogui', 'two words', `single'quote`, 'double"quote', String.raw`C:\Program Files\Java`,
    'line one\nline two', 'tab\tvalue', 'carriage\rreturn', 'backspace\bvalue', 'multiple \t\n whitespace', 'trailing\\'
  ];
  assert.deepEqual(parseArguments(formatArguments(args)), args);
});
