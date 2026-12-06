import { afterEach, describe, expect, it } from 'vitest';
import {
  evaluateHole,
  interpolateHoles,
  parseHole,
  tryEvaluateHole,
  UnsafeHoleError,
} from './holes';
import { SUPPORT_JS_SOURCE } from './support';

describe('safe hole evaluation', () => {
  const context = {
    user: { name: 'Ada', profile: { title: 'Engineer' } },
    count: 3,
    active: true,
    items: ['first'],
  };

  it('resolves strictly dotted paths', () => {
    expect(evaluateHole(' user.profile.title ', context)).toBe('Engineer');
    expect(evaluateHole('missing.path', context)).toBeUndefined();
  });

  it('resolves primitive literals', () => {
    expect(evaluateHole("'hello'", context)).toBe('hello');
    expect(evaluateHole('"line\\nfeed"', context)).toBe('line\nfeed');
    expect(evaluateHole('-1.25e2', context)).toBe(-125);
    expect(evaluateHole('true', context)).toBe(true);
    expect(evaluateHole('false', context)).toBe(false);
    expect(evaluateHole('null', context)).toBeNull();
    expect(evaluateHole('undefined', context)).toBeUndefined();
  });

  it('rejects arbitrary JavaScript and property escapes', () => {
    const invalid = [
      "user.name + '!'",
      'user.name || count',
      'items[0]',
      'count++',
      '(() => 1)()',
      '1 + 2',
      'user?.name',
    ];
    for (const expression of invalid) {
      expect(() => parseHole(expression)).toThrow(UnsafeHoleError);
      expect(tryEvaluateHole(expression, context).ok).toBe(false);
    }
  });

  it('does not traverse inherited properties', () => {
    expect(evaluateHole('constructor', {})).toBeUndefined();
    expect(evaluateHole('toString', {})).toBeUndefined();
  });

  it('interpolates text safely and preserves invalid expressions by default', () => {
    expect(interpolateHoles('Hello {{ user.name }} ({{ count }})', context)).toBe('Hello Ada (3)');
    expect(interpolateHoles('Keep {{ 1 + 2 }}', context)).toBe('Keep {{ 1 + 2 }}');
    expect(() => interpolateHoles('{{ 1 + 2 }}', context, { strict: true })).toThrow(UnsafeHoleError);
  });
});

describe('support.js runtime source', () => {
  afterEach(() => {
    Reflect.deleteProperty(document, 'readyState');
    document.body.innerHTML = '';
  });

  it('contains no dynamic source execution primitives', () => {
    expect(SUPPORT_JS_SOURCE).not.toMatch(/\beval\s*\(/);
    expect(SUPPORT_JS_SOURCE).not.toMatch(/\bFunction\s*\(/);
    expect(SUPPORT_JS_SOURCE).toContain("dc:text-edit");
    expect(SUPPORT_JS_SOURCE).toContain("dc:select");
    expect(SUPPORT_JS_SOURCE).toContain("dc:goto");
  });

  it('is valid standalone JavaScript', async () => {
    const url = `data:text/javascript;charset=utf-8,${encodeURIComponent(SUPPORT_JS_SOURCE)}`;
    await expect(import(/* @vite-ignore */ url)).resolves.toBeDefined();
  });

  it('waits for DOMContentLoaded before collecting late props', () => {
    Object.defineProperty(document, 'readyState', { configurable: true, value: 'loading' });
    document.body.innerHTML = '<x-dc><h1>{{ title }}</h1></x-dc>';
    window.eval(SUPPORT_JS_SOURCE);

    const lateProps = document.createElement('script');
    lateProps.type = 'text/x-dc';
    lateProps.setAttribute('data-dc-script', '');
    lateProps.dataset.props = JSON.stringify({ title: 'Late Props' });
    document.body.appendChild(lateProps);
    expect(document.querySelector('h1')?.textContent).toBe('{{ title }}');

    Object.defineProperty(document, 'readyState', { configurable: true, value: 'interactive' });
    document.dispatchEvent(new Event('DOMContentLoaded'));
    expect(document.querySelector('h1')?.textContent).toBe('Late Props');
  });

  it('toggles the nearest x-dc artboards from data-goto in play mode', () => {
    Object.defineProperty(document, 'readyState', { configurable: true, value: 'complete' });
    document.body.innerHTML = `
      <x-dc id="first">
        <button type="button" data-goto="details">Details</button>
        <section data-artboard="home">Home</section>
        <section data-artboard="details">Details</section>
      </x-dc>
      <x-dc id="second">
        <section data-artboard="home">Other home</section>
      </x-dc>`;
    window.eval(SUPPORT_JS_SOURCE);

    document.querySelector<HTMLButtonElement>('#first button')?.click();
    expect(document.querySelector<HTMLElement>('#first [data-artboard="home"]')?.hidden).toBe(true);
    expect(document.querySelector<HTMLElement>('#first [data-artboard="details"]')?.hidden).toBe(false);
    expect(document.querySelector<HTMLElement>('#second [data-artboard="home"]')?.hidden).toBe(false);
  });
});
