/**
 * Standalone browser runtime embedded in every generated .dc.html artifact.
 * It intentionally duplicates the tiny safe-hole grammar instead of importing a
 * bundler module, so support.js works from disk and from the daemon unchanged.
 */
export const SUPPORT_JS_SOURCE = String.raw`(function () {
  'use strict';
  if (typeof window === 'undefined' || typeof document === 'undefined') return;

  var mode = 'play';
  var highlight = null;
  var highlightLabel = null;
  var editing = null;
  var suppressClickUntil = 0;
  var readyPosted = false;

  function post(message) {
    if (!window.parent || window.parent === window) return;
    try {
      window.parent.postMessage(message, '*');
    } catch (error) {
      /* A detached frame may disappear while a message is in flight. */
    }
  }

  function parseProps(raw) {
    if (!raw) return {};
    try {
      var value = JSON.parse(raw);
      return value && typeof value === 'object' && !Array.isArray(value) ? value : {};
    } catch (error) {
      return {};
    }
  }

  function collectProps() {
    var props = {};
    var roots = document.querySelectorAll('x-dc[data-props]');
    for (var i = 0; i < roots.length; i += 1) props = Object.assign(props, parseProps(roots[i].getAttribute('data-props')));
    var scripts = document.querySelectorAll('script[type="text/x-dc"][data-dc-script]');
    for (var j = 0; j < scripts.length; j += 1) props = Object.assign(props, parseProps(scripts[j].getAttribute('data-props')));
    window.__DC_PROPS__ = props;
    return props;
  }

  function unsafe(expression, reason) {
    var error = new Error((reason || 'Invalid expression') + ': ' + expression);
    error.name = 'UnsafeHoleError';
    return error;
  }

  function parseQuoted(input) {
    var quote = input.charAt(0);
    var result = '';
    for (var index = 1; index < input.length; index += 1) {
      var character = input.charAt(index);
      if (character === quote) {
        if (index !== input.length - 1) throw unsafe(input, 'Unexpected characters after string literal');
        return result;
      }
      if (character.charCodeAt(0) < 32) throw unsafe(input, 'Control character in string literal');
      if (character !== '\\') {
        result += character;
        continue;
      }
      index += 1;
      if (index >= input.length) throw unsafe(input, 'Unterminated escape sequence');
      var escaped = input.charAt(index);
      var escapes = { '\\': '\\', "'": "'", '"': '"', n: '\n', r: '\r', t: '\t', b: '\b', f: '\f', '0': '\0' };
      if (escaped === 'u') {
        var hexadecimal = input.slice(index + 1, index + 5);
        if (!/^[0-9A-Fa-f]{4}$/.test(hexadecimal)) throw unsafe(input, 'Invalid Unicode escape sequence');
        result += String.fromCharCode(parseInt(hexadecimal, 16));
        index += 4;
      } else if (Object.prototype.hasOwnProperty.call(escapes, escaped)) {
        result += escapes[escaped];
      } else {
        throw unsafe(input, 'Unsupported escape sequence');
      }
    }
    throw unsafe(input, 'Unterminated string literal');
  }

  function parseHole(expression) {
    var source = String(expression).trim();
    if (!source) throw unsafe(source, 'Empty expression');
    if (source === 'true') return { kind: 'literal', value: true };
    if (source === 'false') return { kind: 'literal', value: false };
    if (source === 'null') return { kind: 'literal', value: null };
    if (source === 'undefined') return { kind: 'literal', value: undefined };
    if (/^-?(?:0|[1-9][0-9]*)(?:\.[0-9]+)?(?:[eE][+-]?[0-9]+)?$/.test(source)) {
      var number = Number(source);
      if (!isFinite(number)) throw unsafe(source, 'Number literal is out of range');
      return { kind: 'literal', value: number };
    }
    if (source.charAt(0) === '"' || source.charAt(0) === "'") return { kind: 'literal', value: parseQuoted(source) };
    var segments = source.split('.');
    for (var i = 0; i < segments.length; i += 1) {
      if (!/^[A-Za-z_$][A-Za-z0-9_$]*$/.test(segments[i])) throw unsafe(source);
    }
    return { kind: 'path', path: segments };
  }

  function readPath(context, path) {
    var current = context;
    for (var i = 0; i < path.length; i += 1) {
      if (current === null || current === undefined) return undefined;
      if (typeof current !== 'object' && typeof current !== 'function') return undefined;
      if (!Object.prototype.hasOwnProperty.call(current, path[i])) return undefined;
      current = current[path[i]];
    }
    return current;
  }

  function resolveHole(expression, context) {
    var parsed = parseHole(expression);
    return parsed.kind === 'literal' ? parsed.value : readPath(context, parsed.path);
  }

  function stringify(value) {
    if (value === undefined || value === null) return '';
    if (typeof value === 'string') return value;
    if (typeof value === 'number' || typeof value === 'boolean') return String(value);
    try {
      return JSON.stringify(value) || '';
    } catch (error) {
      return '';
    }
  }

  function renderText(text, props) {
    return text.replace(/\{\{([\s\S]*?)\}\}/g, function (match, expression) {
      try {
        return stringify(resolveHole(expression, props));
      } catch (error) {
        return match;
      }
    });
  }

  function renderBindings(root, props) {
    var walker = document.createTreeWalker(root, 4, null, false);
    var nodes = [];
    var node;
    while ((node = walker.nextNode())) {
      var parent = node.parentNode;
      if (!parent || parent.nodeType !== 1) continue;
      var tag = parent.tagName.toLowerCase();
      if (tag === 'script' || tag === 'style' || tag === 'textarea') continue;
      nodes.push(node);
    }
    for (var i = 0; i < nodes.length; i += 1) nodes[i].nodeValue = renderText(nodes[i].nodeValue || '', props);
  }

  function cssEscape(value) {
    if (window.CSS && typeof window.CSS.escape === 'function') return window.CSS.escape(value);
    return String(value).replace(/[^a-zA-Z0-9_-]/g, function (character) {
      return '\\' + character;
    });
  }

  function selectorFor(element) {
    if (element.id) return '#' + cssEscape(element.id);
    var parts = [];
    var current = element;
    while (current && current.nodeType === 1 && current.tagName.toLowerCase() !== 'html') {
      var tag = current.tagName.toLowerCase();
      var parent = current.parentElement;
      if (!parent) {
        parts.unshift(tag);
        break;
      }
      var siblings = parent.children;
      var sameTag = 0;
      var index = 0;
      for (var i = 0; i < siblings.length; i += 1) {
        if (siblings[i].tagName.toLowerCase() !== tag) continue;
        sameTag += 1;
        if (siblings[i] === current) index = sameTag;
      }
      parts.unshift(tag + ':nth-of-type(' + index + ')');
      current = parent;
    }
    return parts.join(' > ');
  }

  function elementInfo(element) {
    var rect = element.getBoundingClientRect();
    return {
      selector: selectorFor(element),
      rect: { x: rect.x, y: rect.y, width: rect.width, height: rect.height },
      text: (element.textContent || '').trim().slice(0, 1000)
    };
  }

  function ensureHighlight() {
    if (highlight) return;
    highlight = document.createElement('div');
    highlight.setAttribute('data-dc-highlight', 'true');
    highlight.style.cssText = 'position:fixed;pointer-events:none;z-index:2147483646;border:2px solid #2563eb;background:rgba(37,99,235,0.08);box-sizing:border-box;border-radius:2px;';
    highlightLabel = document.createElement('div');
    highlightLabel.style.cssText = 'position:absolute;left:-2px;top:-22px;padding:2px 6px;border-radius:3px 3px 0 0;background:#2563eb;color:#fff;font:11px/18px system-ui,sans-serif;white-space:nowrap;';
    highlight.appendChild(highlightLabel);
    document.documentElement.appendChild(highlight);
  }

  function positionHighlight(element) {
    if (!highlight || !element) return;
    var rect = element.getBoundingClientRect();
    highlight.style.display = 'block';
    highlight.style.left = rect.left + 'px';
    highlight.style.top = rect.top + 'px';
    highlight.style.width = rect.width + 'px';
    highlight.style.height = rect.height + 'px';
    highlightLabel.textContent = element.tagName.toLowerCase() + '  ' + Math.round(rect.width) + ' × ' + Math.round(rect.height);
  }

  function hideHighlight() {
    if (highlight) highlight.style.display = 'none';
  }

  function editableTextTarget(target) {
    if (!(target instanceof Element)) return null;
    if (target.closest('script,style,textarea,input,select')) return null;
    var element = target.closest('h1,h2,h3,h4,h5,h6,p,span,strong,em,small,label,button,li,td,th,div');
    if (!element || !(element.textContent || '').trim()) return null;
    if (element.children.length > 0) {
      var directText = Array.prototype.some.call(element.childNodes, function (child) {
        return child.nodeType === 3 && (child.nodeValue || '').trim();
      });
      if (!directText) return null;
    }
    return element;
  }

  function finishEditing(cancel) {
    if (!editing) return;
    var current = editing;
    editing = null;
    current.element.removeAttribute('contenteditable');
    current.element.removeAttribute('data-dc-editing');
    suppressClickUntil = Date.now() + 50;
    if (cancel) {
      current.element.textContent = current.oldText;
      return;
    }
    var newText = current.element.textContent || '';
    if (newText !== current.oldText) {
      post({ type: 'dc:text-edit', selector: current.selector, oldText: current.oldText, newText: newText });
    }
  }

  function startEditing(element) {
    if (editing || mode !== 'edit') return;
    var oldText = element.textContent || '';
    var selector = selectorFor(element);
    editing = { element: element, oldText: oldText, selector: selector };
    element.contentEditable = 'true';
    element.setAttribute('data-dc-editing', 'true');
    element.focus();
    var selection = window.getSelection();
    if (selection) {
      var range = document.createRange();
      range.selectNodeContents(element);
      selection.removeAllRanges();
      selection.addRange(range);
    }
    hideHighlight();
  }

  function setMode(nextMode) {
    if (nextMode !== 'play' && nextMode !== 'edit' && nextMode !== 'inspect') return;
    finishEditing(true);
    mode = nextMode;
    document.documentElement.setAttribute('data-dc-mode', mode);
    hideHighlight();
  }

  function onMessage(event) {
    if (!event || event.source !== window.parent) return;
    var data = event.data;
    if (!data || typeof data !== 'object') return;
    if (data.type === 'dc:mode') setMode(data.mode);
  }

  function toggleArtboards(goto) {
    var scope = goto.closest('x-dc') || document;
    var slug = goto.getAttribute('data-goto') || '';
    var boards = scope.querySelectorAll('[data-artboard]');
    var found = false;
    var i;
    for (i = 0; i < boards.length; i += 1) {
      if (boards[i].getAttribute('data-artboard') === slug) {
        found = true;
        break;
      }
    }
    if (!found) return;
    for (i = 0; i < boards.length; i += 1) boards[i].hidden = boards[i].getAttribute('data-artboard') !== slug;
  }

  function onClick(event) {
    if (Date.now() < suppressClickUntil) return;
    var target = event.target;
    if (!(target instanceof Element)) return;
    var goto = target.closest('[data-goto]');
    if (mode === 'play' && goto) {
      event.preventDefault();
      post({ type: 'dc:goto', target: goto.getAttribute('data-goto') || '' });
      if (!window.parent || window.parent === window) toggleArtboards(goto);
      return;
    }
    if (mode === 'edit' || mode === 'inspect') {
      if (editing && editing.element.contains(target)) return;
      var info = elementInfo(target);
      post({ type: 'dc:select', selector: info.selector, rect: info.rect, text: info.text });
    }
  }

  function onMouseOver(event) {
    if (mode === 'play' || editing) return;
    var target = event.target;
    if (!(target instanceof Element) || !document.documentElement.contains(target)) return;
    ensureHighlight();
    positionHighlight(target);
  }

  function onMouseMove(event) {
    if (mode === 'play' || editing || !highlight) return;
    var target = event.target;
    if (target instanceof Element) positionHighlight(target);
  }

  function onMouseOut(event) {
    if (mode === 'play' || editing) return;
    var related = event.relatedTarget;
    if (!related || !(related instanceof Node) || !document.documentElement.contains(related)) hideHighlight();
  }

  function onDoubleClick(event) {
    if (mode !== 'edit') return;
    var target = editableTextTarget(event.target);
    if (!target) return;
    event.preventDefault();
    startEditing(target);
  }

  function onKeyDown(event) {
    if (!editing) return;
    if (event.key === 'Escape') {
      event.preventDefault();
      finishEditing(true);
    } else if (event.key === 'Enter' && !event.shiftKey) {
      event.preventDefault();
      finishEditing(false);
    }
  }

  function onBlur(event) {
    if (editing && event.target === editing.element) finishEditing(false);
  }

  function boot() {
    if (document.readyState === 'loading') {
      document.addEventListener('DOMContentLoaded', boot, { once: true });
      return;
    }
    var props = collectProps();
    var roots = document.querySelectorAll('x-dc');
    for (var i = 0; i < roots.length; i += 1) renderBindings(roots[i], props);
    setMode(mode);
    document.addEventListener('click', onClick, true);
    document.addEventListener('mouseover', onMouseOver, true);
    document.addEventListener('mousemove', onMouseMove, true);
    document.addEventListener('mouseout', onMouseOut, true);
    document.addEventListener('dblclick', onDoubleClick, true);
    document.addEventListener('keydown', onKeyDown, true);
    document.addEventListener('focusout', onBlur, true);
    if (!readyPosted) {
      readyPosted = true;
      post({ type: 'dc:ready' });
    }
  }

  window.addEventListener('message', onMessage, false);
  boot();
})();`;
