export type HoleLiteral = string | number | boolean | null | undefined;

export interface PathHole {
  kind: 'path';
  path: string[];
  source: string;
}

export interface LiteralHole {
  kind: 'literal';
  value: HoleLiteral;
  source: string;
}

export type ParsedHole = PathHole | LiteralHole;

export interface HoleEvaluationResult {
  ok: boolean;
  value?: unknown;
  error?: string;
}

export interface InterpolateOptions {
  /** Throw on the first invalid expression instead of preserving its source. */
  strict?: boolean;
  onInvalid?: (expression: string, error: string) => void;
}

const IDENTIFIER = /^[A-Za-z_$][A-Za-z0-9_$]*$/;
const NUMBER = /^-?(?:0|[1-9][0-9]*)(?:\.[0-9]+)?(?:[eE][+-]?[0-9]+)?$/;

export class UnsafeHoleError extends Error {
  readonly expression: string;

  constructor(expression: string, reason = 'Expression is not a dotted path or literal') {
    super(`${reason}: ${expression}`);
    this.name = 'UnsafeHoleError';
    this.expression = expression;
  }
}

function parseQuotedString(input: string): string {
  const quote = input[0];
  let result = '';
  for (let index = 1; index < input.length; index += 1) {
    const character = input[index];
    if (character === quote) {
      if (index !== input.length - 1) {
        throw new UnsafeHoleError(input, 'Unexpected characters after string literal');
      }
      return result;
    }
    if (character.charCodeAt(0) < 0x20) {
      throw new UnsafeHoleError(input, 'Control characters are not valid in string literals');
    }
    if (character !== '\\') {
      result += character;
      continue;
    }
    index += 1;
    if (index >= input.length) throw new UnsafeHoleError(input, 'Unterminated escape sequence');
    const escaped = input[index];
    const escapes: Record<string, string> = {
      '\\': '\\',
      "'": "'",
      '"': '"',
      n: '\n',
      r: '\r',
      t: '\t',
      b: '\b',
      f: '\f',
      '0': '\0',
    };
    if (escaped === 'u') {
      const hexadecimal = input.slice(index + 1, index + 5);
      if (!/^[0-9A-Fa-f]{4}$/.test(hexadecimal)) {
        throw new UnsafeHoleError(input, 'Invalid Unicode escape sequence');
      }
      result += String.fromCharCode(Number.parseInt(hexadecimal, 16));
      index += 4;
    } else if (Object.prototype.hasOwnProperty.call(escapes, escaped)) {
      result += escapes[escaped];
    } else {
      throw new UnsafeHoleError(input, `Unsupported escape sequence \\${escaped}`);
    }
  }
  throw new UnsafeHoleError(input, 'Unterminated string literal');
}

/** Parses only a dotted identifier path or a primitive literal. */
export function parseHole(expression: string): ParsedHole {
  const source = String(expression).trim();
  if (!source) throw new UnsafeHoleError(source, 'Empty expression');
  if (source === 'true') return { kind: 'literal', value: true, source };
  if (source === 'false') return { kind: 'literal', value: false, source };
  if (source === 'null') return { kind: 'literal', value: null, source };
  if (source === 'undefined') return { kind: 'literal', value: undefined, source };
  if (NUMBER.test(source)) {
    const value = Number(source);
    if (!Number.isFinite(value)) throw new UnsafeHoleError(source, 'Number literal is out of range');
    return { kind: 'literal', value, source };
  }
  if (source.startsWith('"') || source.startsWith("'")) {
    return { kind: 'literal', value: parseQuotedString(source), source };
  }
  const segments = source.split('.');
  if (segments.every((segment) => IDENTIFIER.test(segment))) {
    return { kind: 'path', path: segments, source };
  }
  throw new UnsafeHoleError(source);
}

function readPath(context: unknown, path: readonly string[]): unknown {
  let current = context;
  for (const segment of path) {
    if (current === null || current === undefined) return undefined;
    if (typeof current !== 'object' && typeof current !== 'function') return undefined;
    if (!Object.prototype.hasOwnProperty.call(current, segment)) return undefined;
    current = (current as Record<string, unknown>)[segment];
  }
  return current;
}

/** Resolves a validated hole without executing source code. */
export function evaluateHole(expression: string, context: unknown = {}): unknown {
  const parsed = parseHole(expression);
  return parsed.kind === 'literal' ? parsed.value : readPath(context, parsed.path);
}

export function tryEvaluateHole(expression: string, context: unknown = {}): HoleEvaluationResult {
  try {
    return { ok: true, value: evaluateHole(expression, context) };
  } catch (error) {
    return {
      ok: false,
      error: error instanceof Error ? error.message : String(error),
    };
  }
}

function stringifyHoleValue(value: unknown): string {
  if (value === undefined || value === null) return '';
  if (typeof value === 'string') return value;
  if (typeof value === 'number' || typeof value === 'boolean') return String(value);
  try {
    return JSON.stringify(value) ?? '';
  } catch {
    return '';
  }
}

/**
 * Replaces `{{ path }}` / `{{ literal }}` occurrences using text semantics.
 * Invalid expressions are preserved verbatim unless strict mode is requested.
 */
export function interpolateHoles(
  template: string,
  context: unknown = {},
  options: InterpolateOptions = {},
): string {
  return template.replace(/\{\{([\s\S]*?)\}\}/g, (match, expression: string) => {
    try {
      return stringifyHoleValue(evaluateHole(expression, context));
    } catch (error) {
      const message = error instanceof Error ? error.message : String(error);
      options.onInvalid?.(expression.trim(), message);
      if (options.strict) throw error;
      return match;
    }
  });
}
