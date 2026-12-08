// Flatten every canvas/*.dc.html artboard (holes + <sc-for>) into static
// preview/*.html, inlining /_blob/<id> references as data URIs of the local
// assets listed in assets/manifest.json. Usage: node tools/build-preview.mjs
import { readFileSync, writeFileSync, readdirSync, mkdirSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';

const root = join(dirname(fileURLToPath(import.meta.url)), '..');
const { blobs } = JSON.parse(readFileSync(join(root, 'assets/manifest.json'), 'utf8'));
const outDir = join(root, 'preview');
mkdirSync(outDir, { recursive: true });

class DCLogic { constructor(props) { this.props = props || {}; this.state = {}; } setState() {} forceUpdate() {} }
const esc = (s) => String(s).replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;').replace(/"/g, '&quot;');
const resolve = (path, scope) => path.trim().split('.').reduce((o, k) => (o == null ? undefined : o[k]), scope);
const holes = (s, scope) => s.replace(/\{\{(.*?)\}\}/g, (_, p) => esc(resolve(p, scope) ?? ''));

function expand(tpl, scope) {
  let out = '';
  let i = 0;
  for (;;) {
    const start = tpl.indexOf('<sc-for', i);
    if (start < 0) break;
    out += holes(tpl.slice(i, start), scope);
    const openEnd = tpl.indexOf('>', start);
    const attrs = tpl.slice(start, openEnd);
    let depth = 1;
    let j = openEnd + 1;
    while (depth) {
      const o = tpl.indexOf('<sc-for', j);
      const c = tpl.indexOf('</sc-for>', j);
      if (o >= 0 && o < c) { depth++; j = o + 7; } else { depth--; j = c + 9; }
    }
    const inner = tpl.slice(openEnd + 1, j - 9);
    const list = resolve(attrs.match(/list="\{\{(.*?)\}\}"/)[1], scope) || [];
    const as = attrs.match(/as="(.*?)"/)[1];
    list.forEach((item, idx) => { out += expand(inner, { ...scope, [as]: item, $index: idx }); });
    i = j;
  }
  return out + holes(tpl.slice(i), scope);
}

const files = readdirSync(join(root, 'canvas')).filter((f) => f.endsWith('.dc.html')).sort();
const links = [];
for (const file of files) {
  const html = readFileSync(join(root, 'canvas', file), 'utf8');
  const style = (html.match(/<helmet>\s*<style>([\s\S]*?)<\/style>\s*<\/helmet>/) || [])[1] || '';
  const body = html.match(/<x-dc>([\s\S]*?)<\/x-dc>/)[1].replace(/<helmet>[\s\S]*?<\/helmet>/, '');
  const title = (html.match(/<title>([\s\S]*?)<\/title>/) || [])[1] || file;
  const script = html.match(/<script type="text\/x-dc"[^>]*>([\s\S]*?)<\/script>/)[1];
  const Component = new Function('DCLogic', `${script}\nreturn Component;`)(DCLogic);
  const vals = new Component({}).renderVals();
  let page = `<!doctype html><html lang="zh-CN"><head><meta charset="utf-8"><title>${title}</title><style>${style}</style></head><body>${expand(body, vals)}</body></html>`;
  page = page.replace(/\/_blob\/([0-9a-f]{32})/g, (m, id) => {
    if (!blobs[id]) throw new Error(`${file}: unknown blob ${id}`);
    // Inline as a data URI: mask-image is a CORS fetch, which file:// pages fail.
    return `data:image/png;base64,${readFileSync(join(root, 'assets', blobs[id])).toString('base64')}`;
  });
  const name = file.replace(/\.dc\.html$/, '.html');
  writeFileSync(join(outDir, name), page);
  links.push(`<li><a href="${name}">${esc(title)}</a></li>`);
}
writeFileSync(join(outDir, 'index.html'), `<!doctype html><html lang="zh-CN"><head><meta charset="utf-8"><title>Artifact Studio 设计稿</title></head><body style="font:14px/1.6 -apple-system,'PingFang SC',sans-serif;margin:32px"><h1>Artifact Studio 设计稿</h1><ul>${links.join('')}</ul></body></html>`);
console.log(`wrote ${files.length} previews to ${outDir}`);
