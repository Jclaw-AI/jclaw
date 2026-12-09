import assert from 'node:assert/strict';
import test from 'node:test';
import {shouldStartRealtimeOnConnect} from './callTranscriptionGate.ts';
test('★主叫响铃期(远端还没进房)绝不启动 —— 本工单的核心', () => {
  assert.equal(shouldStartRealtimeOnConnect({isIncoming: false, remoteCount: 0}), false);
  assert.equal(shouldStartRealtimeOnConnect({}), false, '什么都不知道时保守不启动');
  assert.equal(shouldStartRealtimeOnConnect({isIncoming: false}), false);
});
test('被叫接听即启动:能接听说明主叫早已在房', () => {
  assert.equal(shouldStartRealtimeOnConnect({isIncoming: true, remoteCount: 0}), true);
  assert.equal(shouldStartRealtimeOnConnect({isIncoming: true, remoteCount: 2}), true);
});
test('主叫侧的快速接听竞态:连接完成时远端已在房 → 立即启动', () => {
  assert.equal(shouldStartRealtimeOnConnect({isIncoming: false, remoteCount: 1}), true);
  assert.equal(shouldStartRealtimeOnConnect({remoteCount: 3}), true);
});
test('无人接听的通不启动 → 不产生 transcription token 请求(附带收益)', () => {
  for (let tick = 0; tick < 5; tick++) {
    assert.equal(shouldStartRealtimeOnConnect({isIncoming: false, remoteCount: 0}), false);
  }
});
import fs from 'node:fs';
import path from 'node:path';
const callViewSrc = fs.readFileSync(path.join(import.meta.dirname, 'CallView.tsx'), 'utf8');
test('★LocalTrackPublished 里不得启动转译(主叫响铃期就会走到那)', () => {
  const block = callViewSrc.slice(
    callViewSrc.indexOf('LocalTrackPublished'),
    callViewSrc.indexOf('LocalTrackUnpublished'),
  );
  assert.ok(block.length > 50, '没截到 LocalTrackPublished 处理块,断言会失效');
  assert.doesNotMatch(
    block,
    /startRealtimeTranscription/,
    '本地麦发布只说明「我的麦开了」,主叫响铃期同样会触发 —— 启动挂点必须在「接通」信号上',
  );
});
test('★连接完成处必须过门禁,ParticipantConnected 必须补启动', () => {
  assert.match(
    callViewSrc,
    /shouldStartRealtimeOnConnect\(\{/,
    '连接完成处要按门禁判断,不能无条件启动',
  );
  const pc = callViewSrc.slice(
    callViewSrc.indexOf('RoomEvent.ParticipantConnected'),
    callViewSrc.indexOf('RoomEvent.ParticipantDisconnected'),
  );
  assert.match(
    pc,
    /startRealtimeTranscription/,
    '远端进房才是真接通,这里必须补启动,否则主叫永远不转译',
  );
});
test('★不得残留「never wait for a remote participant」那条旧口径', () => {
  assert.doesNotMatch(callViewSrc, /never wait for a remote participant/i);
});
