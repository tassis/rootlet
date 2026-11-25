/**
 * Parse a command-line style string into exact argv values without invoking a shell.
 * Supports whitespace separators, single/double quotes, and targeted backslash escaping.
 *
 * @param {string} source
 * @returns {string[]}
 */
export function parseArguments(source) {
  /** @type {string[]} */
  const args = [];
  let value = '';
  /** @type {'single' | 'double' | undefined} */
  let quote;
  let started = false;

  for (let index = 0; index < source.length; index += 1) {
    const character = source[index];
    if (quote === 'single') {
      if (character === "'") quote = undefined;
      else value += character;
      continue;
    }
    if (quote === 'double') {
      if (character === '"') {
        quote = undefined;
      } else if (character === '\\' && ['"', '\\'].includes(source[index + 1] ?? '')) {
        value += source[index + 1];
        index += 1;
      } else {
        value += character;
      }
      continue;
    }
    if (/\s/.test(character)) {
      if (started) {
        args.push(value);
        value = '';
        started = false;
      }
      continue;
    }
    started = true;
    if (character === "'") {
      quote = 'single';
    } else if (character === '"') {
      quote = 'double';
    } else if (character === '\\' && /[\s'"\\]/.test(source[index + 1] ?? '')) {
      value += source[index + 1];
      index += 1;
    } else {
      value += character;
    }
  }

  if (quote) throw new Error(`Unclosed ${quote} quote.`);
  if (started) args.push(value);
  return args;
}

/**
 * Format argv values as an editable command-line string that parseArguments can round-trip.
 *
 * @param {string[]} args
 */
export function formatArguments(args) {
  return args.map((argument) => {
    if (argument && !/[\s'"\\]/.test(argument)) return argument;
    return `"${argument.replaceAll('\\', '\\\\').replaceAll('"', '\\"')}"`;
  }).join(' ');
}
