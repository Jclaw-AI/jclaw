import test from 'node:test';
import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
import {markdownToHtml, parseInline, parseBlocks, safeUrl} from './markdownLite.ts';
const EXPECTED = JSON.parse(
  readFileSync(new URL('./__fixtures__/markdownExpected.json', import.meta.url), 'utf8'),
);
function norm(s) {
  return s
    .replace(/<link[^>]*rel="preload"[^>]*>/g, '')
    .replace(/\s+/g, ' ')
    .replace(/<(\w+)([^>]*?)\s*\/>/g, '<$1$2>')
    .replace(/ (disabled|checked)=""/g, ' $1')
    .replace(/>\s+</g, '><')
    .replace(
      /\s+<(\/?)(p|div|ul|ol|li|blockquote|pre|table|thead|tbody|tr|th|td|hr|h[1-6])\b/g,
      '<$1$2',
    )
    .trim();
}
const INTENTIONAL = {
  'HTML 不许执行':
    '现行(skipHtml)把块级 HTML **整段丢掉** —— `<script>alert(1)</script> 后面` 连「后面」' +
    '两个字都没了,是静默吞字。本端改为剥标签、保留文字(显示 `alert(1) 后面`),' +
    '**永不执行**。只多不少,不构成退化。行内 HTML(`<b>x</b>` → `x`)与现行完全一致。',
  '刻意:tel':
    '本端放行 tel:(任务书白名单含 tel;公告/资料里写电话号码是正常用法)。react-markdown 的 safeProtocol ' +
    '只有 http/https/irc/ircs/mailto/xmpp,把 tel 清空。tel: 不执行脚本,放行不引入风险。',
  '刻意:irc':
    '本端拒 irc/ircs/xmpp(任务书白名单只有 http/https/mailto/tel)。react-markdown 放行。' +
    '拒绝 = 降级成纯文本、文字保留,只少一个本端用不上的协议链接。',
  '刻意:裸相对路径':
    '本端只放以 / # ? 开头的相对地址;`files/a.pdf` 这种裸相对路径 react-markdown 放行(没有冒号就当相对),' +
    '本端降级成纯文本。理由:裸路径相对的是**当前页面地址**,在工作台里本来就点不到正确位置;' +
    '且「没有冒号就放行」要靠规范化后的冒号判定,少一类就少一类绕过面。',
};
function rmBlockedAsText(html) {
  assert.ok(/<a href="">|<img alt="[^"]*"\s*\/?>/.test(html), '原实现没挡这条 —— 语料或基准有问题');
  return html
    .replace(/<a href="">([\s\S]*?)<\/a>/g, '$1')
    .replace(/<img alt="([^"]*)"\s*\/?>/g, '$1');
}
test('★与 react-markdown 逐条一致(刻意差异需在 INTENTIONAL 里写明理由)', () => {
  const names = Object.keys(EXPECTED);
  assert.ok(names.length >= 40, `语料只有 ${names.length} 条,太少了,差分没有意义`);
  const unexpected = [];
  for (const name of names) {
    const {src} = EXPECTED[name];
    const html = name.startsWith('危险:')
      ? rmBlockedAsText(EXPECTED[name].html)
      : EXPECTED[name].html;
    const mine = markdownToHtml(src);
    if (name.startsWith('危险:'))
      assert.ok(!/<a |<img /.test(mine), `「${name}」本端仍生成了链接/图片`);
    if (norm(mine) === norm(html)) {
      assert.ok(!INTENTIONAL[name], `「${name}」已与原实现一致,请从 INTENTIONAL 里删掉`);
      continue;
    }
    if (INTENTIONAL[name]) continue;
    unexpected.push(
      `${name}\n    src  ${JSON.stringify(src)}\n    期望 ${norm(html)}\n    实际 ${norm(mine)}`,
    );
  }
  assert.deepEqual(
    unexpected,
    [],
    '这些语法与 react-markdown 解析结果不同,且没有写明是刻意的:\n  ' + unexpected.join('\n  '),
  );
});
test('刻意差异本身也要钉住:块级 HTML 保留文字而不是整段丢掉', () => {
  assert.equal(markdownToHtml('<script>alert(1)</script> 后面'), '<p>alert(1) 后面</p>');
  assert.equal(markdownToHtml('<b>不该加粗</b>'), '<p>不该加粗</p>');
  assert.ok(!markdownToHtml('<script>alert(1)</script>').includes('<script'));
  assert.ok(!markdownToHtml('<img src=x onerror=alert(1)>').includes('onerror'));
});
test('转义:尖括号与 & 一律转义,不可能注入', () => {
  assert.equal(markdownToHtml('a < b && c > d'), '<p>a &lt; b &amp;&amp; c &gt; d</p>');
  assert.ok(markdownToHtml('a < b').includes('&lt;'));
  assert.equal(markdownToHtml('[x](javascript:alert(1))'), '<p>x</p>');
});
test('行内解析的结构(不经 HTML 序列化也要对)', () => {
  assert.deepEqual(parseInline('**粗**'), [{t: 'strong', c: [{t: 'text', v: '粗'}]}]);
  assert.deepEqual(parseInline('`码`'), [{t: 'code', v: '码'}]);
  assert.deepEqual(parseInline('snake_case_x'), [{t: 'text', v: 'snake_case_x'}]);
});
test('块解析:空输入与纯空白返回空数组', () => {
  assert.deepEqual(parseBlocks(''), []);
  assert.deepEqual(parseBlocks('   \n  '), []);
  assert.deepEqual(parseBlocks(null), []);
  assert.deepEqual(parseBlocks(undefined), []);
});
test('白名单:放行的只有 http/https/mailto/tel 与 / # ? 开头的相对地址', () => {
  for (const ok of [
    'https://a.com/x',
    'http://a.com',
    'HTTPS://A.COM',
    'mailto:a@b.c',
    'tel:+15550100',
    '/library/1',
    '//cdn.example.com/a.png',
    '#sec',
    '?tab=1',
    '/a:b',
    '  https://a.com  ',
  ]) {
    assert.ok(safeUrl(ok), `应放行 ${JSON.stringify(ok)}`);
  }
  assert.equal(safeUrl('https://a.com/?a=1&amp;b=2'), 'https://a.com/?a=1&b=2', '实体解码后输出');
  assert.equal(safeUrl('  https://a.com  '), 'https://a.com', '去首尾空白');
});
test('白名单:各种绕过写法规范化后都拒', () => {
  const bad = [
    'javascript:alert(1)',
    'JAVASCRIPT:alert(1)',
    ' javascript:alert(1)',
    '\u0001javascript:alert(1)',
    'java\tscript:alert(1)',
    'java\nscript:alert(1)',
    'java\r\nscript:alert(1)',
    'javascript\t:alert(1)',
    '&#106;avascript:alert(1)',
    '&#x6A;avascript:alert(1)',
    '&#X6a;avascript:alert(1)',
    '&#0000106;avascript:alert(1)',
    'javascript&colon;alert(1)',
    'java&Tab;script:alert(1)',
    'java&NewLine;script:alert(1)',
    'java&#9;script:alert(1)',
    '​javascript:alert(1)',
    '﻿javascript:alert(1)',
    ' javascript:alert(1)',
    'vbscript:msgbox(1)',
    'VBScript:x',
    'data:text/html,<script>alert(1)</script>',
    'file:///etc/passwd',
    'foo:bar',
    'irc://x',
    'files/a.pdf',
    'a.com',
    '',
    '   ',
    '&amp;#106;avascript:alert(1)',
    'https://a.com/\u0000x',
  ];
  for (const b of bad) assert.equal(safeUrl(b), null, `应拒 ${JSON.stringify(b)}`);
});
test('白名单:图片更严 —— 只放 http/https 与 / 开头,data: / mailto / # 都拒', () => {
  assert.ok(safeUrl('https://a.com/x.png', 'img'));
  assert.ok(safeUrl('/files/x.png', 'img'));
  for (const b of [
    'data:image/png;base64,AAAA',
    'mailto:a@b.c',
    'tel:1',
    '#x',
    '?x',
    'javascript:alert(1)',
  ]) {
    assert.equal(safeUrl(b, 'img'), null, `图片应拒 ${b}`);
  }
});
test('降级:不安全的链接不生成节点,可见文字(含粗体)一字不丢', () => {
  assert.deepEqual(parseInline('前 [**粗** 字](javascript:alert(1)) 后'), [
    {t: 'text', v: '前 '},
    {t: 'strong', c: [{t: 'text', v: '粗'}]},
    {t: 'text', v: ' 字 后'},
  ]);
  assert.deepEqual(parseInline('![示意图](data:image/png;base64,AAAA)'), [
    {t: 'text', v: '示意图'},
  ]);
  const walk = (ns) => ns.flatMap((n) => [n, ...(n.c ? walk(n.c) : [])]);
  const all = walk(
    parseBlocks(
      '- [a](javascript:x)\n  > [b](JaVaScRiPt:y) ![c](data:z)\n\n| [d](vbscript:q) |\n|--|\n| x |',
    ).flatMap(function flat(b) {
      if (b.c && Array.isArray(b.c) && b.t !== 'quote') return b.c;
      if (b.t === 'quote') return b.c.flatMap(flat);
      if (b.t === 'list') return b.items.flatMap((it) => it.c.flatMap(flat));
      if (b.t === 'table') return [...b.head.flat(), ...b.rows.flat(2)];
      return [];
    }),
  );
  assert.equal(all.filter((n) => n.t === 'link' || n.t === 'img').length, 0);
  assert.ok(all.some((n) => n.t === 'text' && n.v.includes('a')));
});
