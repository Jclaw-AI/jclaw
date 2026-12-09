import assert from 'node:assert/strict';
import fs from 'node:fs';
import test from 'node:test';
const source = fs.readFileSync(new URL('./ChatSearchPanel.tsx', import.meta.url), 'utf8');
test('date-only search still calls the backend instead of returning local cache', () => {
  assert.doesNotMatch(
    source,
    /if \(!cleanQuery\) \{\s*if \(sequence === requestSequence\.current\) setItems\(localItems\);\s*return;/,
  );
  const executeStart = source.indexOf('const executeSearch = useCallback');
  const executeBody = source.slice(executeStart, source.indexOf('}, [channelById', executeStart));
  assert.match(
    executeBody,
    /const hasFilter = !!sender \|\| dateRange !== 'all' \|\| mediaType !== 'all'/,
  );
  assert.match(executeBody, /if \(!cleanQuery && !hasFilter\) \{/);
  assert.match(executeBody, /await searchChatHistory\(\{\s*query: cleanQuery,/);
  assert.match(executeBody, /\.\.\.range,/);
  assert.match(executeBody, /cursor: cursor \|\| undefined,/);
});
test('calendar day maps to the JST company day, not the browser time zone', () => {
  assert.doesNotMatch(source, /new Date\(year, month - 1, day\)\.getTime\(\)/);
  assert.match(source, /return jstDayRangeMillis\(range\.slice\(5\)\) \|\| \{\};/);
  assert.match(source, /return \{from: jstStartOfTodayMillis\(\), to: Date\.now\(\)\};/);
  assert.match(source, /const todayKey = jstDayKey\(\);/);
});
test('result times use the same JST clock as chat bubbles', () => {
  const start = source.indexOf('function resultTime(');
  assert.match(source.slice(start, start + 400), /timeZone: 'Asia\/Tokyo'/);
});
