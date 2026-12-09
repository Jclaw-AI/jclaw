import assert from 'node:assert/strict';
import test from 'node:test';
import {toCssTextStyle} from './chatMarkdownStyle.ts';
test('数值 lineHeight 补上 px(否则 CSS 当成倍数,气泡撑爆)', () => {
  assert.deepEqual(toCssTextStyle({fontSize: 14.5, lineHeight: 20, color: '#000'}), {
    fontSize: 14.5,
    lineHeight: '20px',
    color: '#000',
  });
});
test('已带单位的 lineHeight 原样保留', () => {
  assert.deepEqual(toCssTextStyle({lineHeight: '1.4'}), {lineHeight: '1.4'});
  assert.deepEqual(toCssTextStyle({lineHeight: '22px'}), {lineHeight: '22px'});
});
test('其余属性不动(fontSize/padding 由 React 自动补 px,fontWeight 两边都无单位)', () => {
  assert.deepEqual(toCssTextStyle({fontSize: 13, paddingLeft: 8, fontWeight: 650, opacity: 0.8}), {
    fontSize: 13,
    paddingLeft: 8,
    fontWeight: 650,
    opacity: 0.8,
  });
});
test('空样式返回空对象', () => {
  assert.deepEqual(toCssTextStyle(null), {});
  assert.deepEqual(toCssTextStyle(undefined), {});
});
