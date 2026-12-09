export type Inline =
  | {
      t: 'text';
      v: string;
    }
  | {
      t: 'code';
      v: string;
    }
  | {
      t: 'strong';
      c: Inline[];
    }
  | {
      t: 'em';
      c: Inline[];
    }
  | {
      t: 'del';
      c: Inline[];
    }
  | {
      t: 'link';
      href: string;
      c: Inline[];
    }
  | {
      t: 'img';
      src: string;
      alt: string;
    };
export type Align = 'left' | 'center' | 'right' | null;
export type Block =
  | {
      t: 'p';
      c: Inline[];
    }
  | {
      t: 'h';
      level: number;
      c: Inline[];
    }
  | {
      t: 'hr';
    }
  | {
      t: 'pre';
      lang: string;
      v: string;
    }
  | {
      t: 'quote';
      c: Block[];
    }
  | {
      t: 'list';
      ordered: boolean;
      start: number;
      task: boolean;
      loose: boolean;
      items: ListItem[];
    }
  | {
      t: 'table';
      align: Align[];
      head: Inline[][];
      rows: Inline[][][];
    };
export type ListItem = {
  checked: boolean | null;
  c: Block[];
};
const ESC: Record<string, string> = {'&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;'};
export function esc(s: string): string {
  return s.replace(/[&<>"]/g, (ch) => ESC[ch]);
}
const AUTOLINK = /https?:\/\/[^\s<>()[\]{}"']+[^\s<>()[\]{}"'.,;:!?，。；：！？、]/;
const HTML_TAG = /^<\/?[a-zA-Z][^>]*>/;
function pushText(out: Inline[], v: string) {
  if (!v) return;
  const last = out[out.length - 1];
  if (last && last.t === 'text') last.v += v;
  else out.push({t: 'text', v});
}
const NAMED_ENTITY: Record<string, string> = {
  amp: '&',
  lt: '<',
  gt: '>',
  quot: '"',
  apos: "'",
  colon: ':',
  tab: '\t',
  newline: '\n',
  lpar: '(',
  rpar: ')',
  sol: '/',
  num: '#',
  quest: '?',
  period: '.',
  nbsp: '\u00a0',
};
function decodeEntities(s: string): string {
  return s.replace(
    /&(#[xX][0-9a-fA-F]{1,6}|#[0-9]{1,7}|[a-zA-Z][a-zA-Z0-9]{1,31});/g,
    (whole, body: string) => {
      if (body[0] === '#') {
        const code =
          body[1] === 'x' || body[1] === 'X'
            ? parseInt(body.slice(2), 16)
            : parseInt(body.slice(1), 10);
        return code > 0 && code <= 0x10ffff && !(code >= 0xd800 && code <= 0xdfff)
          ? String.fromCodePoint(code)
          : '\ufffd';
      }
      const v = NAMED_ENTITY[body.toLowerCase()];
      return v === undefined ? whole : v;
    },
  );
}
const LINK_SCHEMES = new Set(['http', 'https', 'mailto', 'tel']);
const IMG_SCHEMES = new Set(['http', 'https']);
export function safeUrl(raw: string, kind: 'link' | 'img' = 'link'): string | null {
  const v = decodeEntities(String(raw ?? ''))
    .replace(/[\t\n\r]/g, '')
    .replace(
      /^[\u0000-\u0020\u007f-\u009f\u00a0\u200b-\u200f\u2028\u2029\ufeff]+|[\u0000-\u0020\u007f-\u009f\u00a0\u200b-\u200f\u2028\u2029\ufeff]+$/g,
      '',
    );
  if (!v || /[\u0000-\u001f\u007f-\u009f]/.test(v)) return null;
  if (v[0] === '/') return v;
  if (kind === 'link' && (v[0] === '#' || v[0] === '?')) return v;
  const m = /^([a-zA-Z][a-zA-Z0-9+.-]*):/.exec(v);
  if (!m) return null;
  return (kind === 'img' ? IMG_SCHEMES : LINK_SCHEMES).has(m[1].toLowerCase()) ? v : null;
}
const ESCAPABLE = '\\`*_{}[]()#+-.!~>|';
export function parseInline(src: string): Inline[] {
  const out: Inline[] = [];
  let i = 0;
  while (i < src.length) {
    const ch = src[i];
    if (ch === '\\' && i + 1 < src.length && ESCAPABLE.includes(src[i + 1])) {
      pushText(out, src[i + 1]);
      i += 2;
      continue;
    }
    if (ch === '`') {
      let n = 0;
      while (src[i + n] === '`') n += 1;
      const fence = '`'.repeat(n);
      const end = src.indexOf(fence, i + n);
      if (end >= 0) {
        let v = src.slice(i + n, end);
        if (v.length > 1 && v.startsWith(' ') && v.endsWith(' ') && v.trim()) v = v.slice(1, -1);
        out.push({t: 'code', v});
        i = end + n;
        continue;
      }
      pushText(out, fence);
      i += n;
      continue;
    }
    if (ch === '!' && src[i + 1] === '[') {
      const m = matchLink(src, i + 1);
      if (m) {
        const url = safeUrl(m.href, 'img');
        if (url) out.push({t: 'img', src: url, alt: m.label});
        else pushText(out, m.label);
        i = m.end;
        continue;
      }
    }
    if (ch === '[') {
      const m = matchLink(src, i);
      if (m) {
        const url = safeUrl(m.href);
        if (url) out.push({t: 'link', href: url, c: parseInline(m.label)});
        else
          for (const n of parseInline(m.label)) {
            if (n.t === 'text') pushText(out, n.v);
            else out.push(n);
          }
        i = m.end;
        continue;
      }
    }
    if (ch === '~' && src[i + 1] === '~') {
      const end = src.indexOf('~~', i + 2);
      if (end > i + 1) {
        out.push({t: 'del', c: parseInline(src.slice(i + 2, end))});
        i = end + 2;
        continue;
      }
    }
    if (ch === '*' || ch === '_') {
      const m = matchEmphasis(src, i);
      if (m) {
        out.push(
          m.strong ? {t: 'strong', c: parseInline(m.inner)} : {t: 'em', c: parseInline(m.inner)},
        );
        i = m.end;
        continue;
      }
    }
    if (ch === '<' && HTML_TAG.test(src.slice(i))) {
      i += HTML_TAG.exec(src.slice(i))![0].length;
      continue;
    }
    if (ch === 'h' && (src.startsWith('http://', i) || src.startsWith('https://', i))) {
      const m = AUTOLINK.exec(src.slice(i));
      if (m && m.index === 0) {
        const url = safeUrl(m[0]);
        if (url) out.push({t: 'link', href: url, c: [{t: 'text', v: m[0]}]});
        else pushText(out, m[0]);
        i += m[0].length;
        continue;
      }
    }
    pushText(out, ch);
    i += 1;
  }
  return out;
}
function matchLink(
  src: string,
  at: number,
): {
  label: string;
  href: string;
  end: number;
} | null {
  if (src[at] !== '[') return null;
  let depth = 0;
  let close = -1;
  for (let i = at; i < src.length; i += 1) {
    if (src[i] === '\\') {
      i += 1;
      continue;
    }
    if (src[i] === '[') depth += 1;
    else if (src[i] === ']') {
      depth -= 1;
      if (!depth) {
        close = i;
        break;
      }
    }
  }
  if (close < 0 || src[close + 1] !== '(') return null;
  let end = -1;
  for (let j = close + 2, d = 0; j < src.length; j += 1) {
    const c = src[j];
    if (c === '\\') {
      j += 1;
      continue;
    }
    if (c === '\n') break;
    if (c === '(') d += 1;
    else if (c === ')') {
      if (!d) {
        end = j;
        break;
      }
      d -= 1;
    }
  }
  if (end < 0) return null;
  return {label: src.slice(at + 1, close), href: src.slice(close + 2, end).trim(), end: end + 1};
}
function matchEmphasis(
  src: string,
  at: number,
): {
  inner: string;
  strong: boolean;
  end: number;
} | null {
  const ch = src[at];
  const strong = src[at + 1] === ch;
  const mark = strong ? ch + ch : ch;
  if (ch === '_') {
    const before = at > 0 ? src[at - 1] : ' ';
    if (/[\w一-鿿]/.test(before)) return null;
  }
  let from = at + mark.length;
  if (src[from] === ' ' || src[from] === undefined) return null;
  while (from < src.length) {
    const end = src.indexOf(mark, from);
    if (end < 0) return null;
    if (src[end - 1] === ' ') {
      from = end + mark.length;
      continue;
    }
    if (!strong && src[end + 1] === ch) {
      from = end + mark.length;
      continue;
    }
    if (ch === '_') {
      const after = src[end + mark.length];
      if (after && /[\w一-鿿]/.test(after)) {
        from = end + mark.length;
        continue;
      }
    }
    return {inner: src.slice(at + mark.length, end), strong, end: end + mark.length};
  }
  return null;
}
const H = /^(#{1,6})\s+(.*)$/;
const HR = /^ {0,3}([-*_])(\s*\1){2,}\s*$/;
const FENCE = /^ {0,3}(```|~~~)\s*([^\s`]*)\s*$/;
const BULLET = /^( *)([-*+])\s+(.*)$/;
const ORDERED = /^( *)(\d{1,9})[.)]\s+(.*)$/;
const QUOTE = /^ {0,3}> ?(.*)$/;
const TASK = /^\[([ xX])\]\s+(.*)$/;
const TABLE_SEP = /^ *\|?(?: *:?-{1,}:? *\|)+ *:?-{1,}:? *\|? *$/;
function splitRow(line: string): string[] {
  let s = line.trim();
  if (s.startsWith('|')) s = s.slice(1);
  if (s.endsWith('|') && !s.endsWith('\\|')) s = s.slice(0, -1);
  const cells: string[] = [];
  let cur = '';
  for (let i = 0; i < s.length; i += 1) {
    if (s[i] === '\\' && s[i + 1] === '|') {
      cur += '|';
      i += 1;
      continue;
    }
    if (s[i] === '|') {
      cells.push(cur.trim());
      cur = '';
      continue;
    }
    cur += s[i];
  }
  cells.push(cur.trim());
  return cells;
}
export function parseBlocks(src: string): Block[] {
  const lines = String(src ?? '')
    .replace(/\r\n?/g, '\n')
    .split('\n');
  const out: Block[] = [];
  let i = 0;
  while (i < lines.length) {
    const line = lines[i];
    if (!line.trim()) {
      i += 1;
      continue;
    }
    const fence = FENCE.exec(line);
    if (fence) {
      const marker = fence[1];
      const body: string[] = [];
      i += 1;
      while (i < lines.length && !lines[i].trimEnd().startsWith(marker)) {
        body.push(lines[i]);
        i += 1;
      }
      i += 1;
      out.push({t: 'pre', lang: fence[2] || '', v: body.join('\n') + '\n'});
      continue;
    }
    if (HR.test(line)) {
      out.push({t: 'hr'});
      i += 1;
      continue;
    }
    const h = H.exec(line);
    if (h) {
      out.push({t: 'h', level: h[1].length, c: parseInline(h[2].trim())});
      i += 1;
      continue;
    }
    if (QUOTE.test(line)) {
      const body: string[] = [];
      while (i < lines.length && QUOTE.test(lines[i])) {
        body.push(QUOTE.exec(lines[i])![1]);
        i += 1;
      }
      out.push({t: 'quote', c: parseBlocks(body.join('\n'))});
      continue;
    }
    if (line.includes('|') && i + 1 < lines.length && TABLE_SEP.test(lines[i + 1])) {
      const head = splitRow(line);
      const align: Align[] = splitRow(lines[i + 1]).map((c) => {
        const l = c.startsWith(':');
        const r = c.endsWith(':');
        return l && r ? 'center' : r ? 'right' : l ? 'left' : null;
      });
      i += 2;
      const rows: Inline[][][] = [];
      while (i < lines.length && lines[i].includes('|') && lines[i].trim()) {
        rows.push(splitRow(lines[i]).map(parseInline));
        i += 1;
      }
      out.push({t: 'table', align, head: head.map(parseInline), rows});
      continue;
    }
    if (BULLET.test(line) || ORDERED.test(line)) {
      i = parseList(lines, i, out);
      continue;
    }
    const para: string[] = [];
    while (
      i < lines.length &&
      lines[i].trim() &&
      !HR.test(lines[i]) &&
      !H.test(lines[i]) &&
      !FENCE.test(lines[i]) &&
      !QUOTE.test(lines[i]) &&
      !BULLET.test(lines[i]) &&
      !ORDERED.test(lines[i])
    ) {
      para.push(lines[i]);
      i += 1;
    }
    if (para.length) out.push({t: 'p', c: parseInline(para.join('\n').trim())});
  }
  return out;
}
function parseList(lines: string[], start: number, out: Block[]): number {
  const first = BULLET.exec(lines[start]) || ORDERED.exec(lines[start])!;
  const ordered = !BULLET.test(lines[start]);
  const baseIndent = first[1].length;
  const startNo = ordered ? parseInt(first[2], 10) : 1;
  const items: ListItem[] = [];
  let task = false;
  let loose = false;
  let i = start;
  while (i < lines.length) {
    const m = BULLET.exec(lines[i]) || ORDERED.exec(lines[i]);
    if (!m || m[1].length !== baseIndent || !BULLET.test(lines[i]) !== ordered) {
      if (!lines[i].trim() && i + 1 < lines.length) {
        const next = BULLET.exec(lines[i + 1]) || ORDERED.exec(lines[i + 1]);
        if (next && next[1].length === baseIndent) {
          loose = true;
          i += 1;
          continue;
        }
      }
      break;
    }
    const body: string[] = [m[3]];
    i += 1;
    while (i < lines.length) {
      if (!lines[i].trim()) {
        const nxt = i + 1 < lines.length ? lines[i + 1] : '';
        if (/^ {2,}\S/.test(nxt)) {
          body.push('');
          loose = true;
          i += 1;
          continue;
        }
        break;
      }
      if (/^ {2,}\S/.test(lines[i])) {
        body.push(lines[i].slice(baseIndent + 2));
        i += 1;
        continue;
      }
      break;
    }
    const joined = body.join('\n');
    const tm = TASK.exec(joined);
    if (tm) {
      task = true;
      items.push({checked: tm[1].toLowerCase() === 'x', c: parseBlocks(tm[2])});
    } else {
      items.push({checked: null, c: parseBlocks(joined)});
    }
  }
  out.push({t: 'list', ordered, start: startNo, task, loose, items});
  return i;
}
function inlineHtml(nodes: Inline[]): string {
  return nodes
    .map((n) => {
      switch (n.t) {
        case 'text':
          return esc(n.v);
        case 'code':
          return `<code>${esc(n.v)}</code>`;
        case 'strong':
          return `<strong>${inlineHtml(n.c)}</strong>`;
        case 'em':
          return `<em>${inlineHtml(n.c)}</em>`;
        case 'del':
          return `<del>${inlineHtml(n.c)}</del>`;
        case 'link':
          return `<a href="${esc(n.href)}">${inlineHtml(n.c)}</a>`;
        case 'img':
          return `<img src="${esc(n.src)}" alt="${esc(n.alt)}"/>`;
      }
    })
    .join('');
}
function blockHtml(b: Block): string {
  switch (b.t) {
    case 'p':
      return `<p>${inlineHtml(b.c)}</p>`;
    case 'h':
      return `<h${b.level}>${inlineHtml(b.c)}</h${b.level}>`;
    case 'hr':
      return '<hr/>';
    case 'pre':
      return `<pre><code${b.lang ? ` class="language-${esc(b.lang)}"` : ''}>${esc(b.v)}</code></pre>`;
    case 'quote':
      return `<blockquote>${b.c.map(blockHtml).join('')}</blockquote>`;
    case 'list': {
      const tag = b.ordered ? 'ol' : 'ul';
      const attr = b.ordered && b.start !== 1 ? ` start="${b.start}"` : '';
      const cls = b.task ? ' class="contains-task-list"' : '';
      const items = b.items
        .map((it) => {
          const inner = b.loose
            ? it.c.map(blockHtml).join('')
            : it.c.map((x) => (x.t === 'p' ? inlineHtml(x.c) : blockHtml(x))).join('');
          const box =
            it.checked === null
              ? ''
              : `<input type="checkbox" disabled=""${it.checked ? ' checked=""' : ''}/> `;
          const li = it.checked === null ? '<li>' : '<li class="task-list-item">';
          return `${li}${box}${inner}</li>`;
        })
        .join('');
      return `<${tag}${cls}${attr}>${items}</${tag}>`;
    }
    case 'table': {
      const cell = (c: Inline[], j: number, th: boolean) => {
        const a = b.align[j];
        const style = a ? ` style="text-align:${a}"` : '';
        return th ? `<th${style}>${inlineHtml(c)}</th>` : `<td${style}>${inlineHtml(c)}</td>`;
      };
      const head = `<thead><tr>${b.head.map((c, j) => cell(c, j, true)).join('')}</tr></thead>`;
      const body = `<tbody>${b.rows.map((r) => `<tr>${r.map((c, j) => cell(c, j, false)).join('')}</tr>`).join('')}</tbody>`;
      return `<table>${head}${body}</table>`;
    }
  }
}
export function markdownToHtml(src: string): string {
  return parseBlocks(src).map(blockHtml).join('');
}
