import assert from 'node:assert/strict';
import test from 'node:test';
import {readFileSync} from 'node:fs';
const src = readFileSync(new URL('./TaskPoolScreen.tsx', import.meta.url), 'utf8');
test('任务池的「背景与补充说明」用 AutoGrowInput，不是写死高度的 TextInput', () => {
  const field = src.slice(src.indexOf("pool.fieldDesc'"), src.indexOf("pool.fieldDesc'") + 900);
  assert.ok(field.includes('<AutoGrowInput'), '这个字段又变回 TextInput 了');
  assert.ok(
    /minHeight=\{\d+\}/.test(field) && /maxHeight=\{\d+\}/.test(field),
    'AutoGrowInput 必须给上下界：没有 maxHeight 时超长文会把整个表单顶开',
  );
  assert.ok(
    src.includes("import {AutoGrowInput} from '../../components/AutoGrowInput'"),
    '别在本文件里另写一套自动增高——AutoGrowInput 处理过 IME 组字回车与 textarea 默认 rows=2',
  );
});
test('textarea 样式不许再写 height —— 它会盖掉 AutoGrowInput 的 min/maxHeight', () => {
  const style = /textarea: \{[^}]*\}/.exec(src);
  assert.ok(style, '找不到 textarea 样式');
  assert.ok(
    !/\bheight:/.test(style[0]),
    'textarea 样式里有 height：web 上它优先于 minHeight/maxHeight，自动增高会静默失效 → ' +
      style[0],
  );
  assert.ok(/paddingTop:/.test(style[0]) && /textAlignVertical:/.test(style[0]), style[0]);
});
