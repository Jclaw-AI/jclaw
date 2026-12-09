import assert from 'node:assert/strict';
import test from 'node:test';
import {
  dedupeCallRecordPosts,
  deriveCallRecordStatus,
  hasCallAnswerEvidence,
  isUnansweredTerminalCall,
  isSummaryPipelineActive,
  isSummaryPipelineTerminal,
  callRecordRecordingNoteKey,
  isSubSecondAnsweredCall,
  mergeCallAnsweredUsernames,
} from './callRecordState.ts';
const record = (overrides = {}) => ({
  callSessionId: 'call-1',
  channelId: 'channel-1',
  status: 'ringing',
  initiatorUsername: 'alice',
  initiatorDisplayName: 'Alice',
  targetUsernames: ['bob'],
  participantUsernames: ['alice', 'bob'],
  answeredUsernames: [],
  durationSeconds: 0,
  summaryAvailable: false,
  ...overrides,
});
const post = (id, callRecord, at) => ({
  id,
  text: '',
  me: false,
  who: 'Alice',
  at,
  updatedAt: at,
  callRecord,
});
test('keeps one stable card and uses the richest duplicate for a call session', () => {
  const summary = {
    callSessionId: 'call-1',
    schemaVersion: 2,
    summaryVersion: 1,
    overview: 'Release agreed.',
    sections: [],
  };
  const result = dedupeCallRecordPosts([
    post('anchor', record(), 100),
    {id: 'normal', text: 'hello', me: false, who: 'Bob', at: 150},
    post(
      'answered',
      record({status: 'completed', answeredUsernames: ['bob'], durationSeconds: 18}),
      200,
    ),
    post(
      'summary',
      record({
        status: 'completed',
        answeredUsernames: ['bob'],
        durationSeconds: 18,
        summaryAvailable: true,
        summary,
      }),
      300,
    ),
  ]);
  assert.deepEqual(
    result.map((item) => item.id),
    ['anchor', 'normal'],
  );
  assert.equal(result[0].callRecord.summary.overview, 'Release agreed.');
  assert.equal(result[0].at, 100);
});
test('does not merge separate calls from the same caller', () => {
  const result = dedupeCallRecordPosts([
    post('one', record({callSessionId: 'call-1'}), 100),
    post('two', record({callSessionId: 'call-2'}), 101),
  ]);
  assert.deepEqual(
    result.map((item) => item.id),
    ['one', 'two'],
  );
});
test('prefers terminal answer evidence over a newer ringing duplicate', () => {
  const result = dedupeCallRecordPosts([
    post(
      'anchor',
      record({status: 'completed', answeredUsernames: ['bob'], durationSeconds: 9}),
      100,
    ),
    post('stale-ringing', record({status: 'ringing'}), 300),
  ]);
  assert.equal(result[0].callRecord.status, 'completed');
  assert.equal(result[0].callRecord.durationSeconds, 9);
});
test('prefers an answered snapshot over a newer unanswered terminal snapshot', () => {
  const result = dedupeCallRecordPosts([
    post('connected', record({status: 'connected'}), 100),
    post('stale-missed', record({status: 'missed'}), 300),
  ]);
  assert.equal(result[0].callRecord.status, 'connected');
});
test('folds a standalone completed summary into the stable call card', () => {
  const summary = {
    callSessionId: 'call-1',
    schemaVersion: 2,
    summaryVersion: 2,
    overview: 'Summary arrived separately.',
    sections: [],
  };
  const result = dedupeCallRecordPosts([
    post(
      'call',
      record({status: 'completed', answeredUsernames: ['bob'], durationSeconds: 12}),
      100,
    ),
    {id: 'summary', text: '', me: false, who: 'JClaw', at: 200, callSummary: summary},
  ]);
  assert.equal(result[0].callRecord.summary.overview, 'Summary arrived separately.');
  assert.equal(result[0].callRecord.summaryAvailable, true);
});
test('terminal authority and answer evidence override stale ringing or missed snapshots', () => {
  assert.equal(
    deriveCallRecordStatus({
      recordStatus: 'ringing',
      authoritativeStatus: 'ringing',
      authoritativeTerminal: true,
      answered: true,
      hasSummary: false,
    }),
    'completed',
  );
  assert.equal(
    deriveCallRecordStatus({
      recordStatus: 'missed',
      authoritativeTerminal: false,
      answered: false,
      hasSummary: true,
    }),
    'completed',
  );
  assert.equal(
    deriveCallRecordStatus({
      recordStatus: 'connected',
      authoritativeStatus: 'connected',
      authoritativeTerminal: true,
      answered: true,
      hasSummary: false,
    }),
    'completed',
  );
  assert.equal(
    deriveCallRecordStatus({
      recordStatus: 'missed',
      authoritativeStatus: 'missed',
      authoritativeTerminal: false,
      answered: true,
      hasSummary: false,
    }),
    'connected',
  );
  assert.equal(
    deriveCallRecordStatus({
      recordStatus: 'connected',
      authoritativeStatus: 'missed',
      authoritativeTerminal: false,
      answered: false,
      hasSummary: false,
    }),
    'connected',
  );
  assert.equal(
    deriveCallRecordStatus({
      recordStatus: 'ringing',
      sessionStatus: 'connected',
      authoritativeStatus: 'ringing',
      authoritativeTerminal: false,
      answered: false,
      hasSummary: false,
    }),
    'connected',
  );
});
test('recognizes both active AI work and recording failures as polling boundaries', () => {
  assert.equal(isSummaryPipelineActive('summarizing', 'stopped'), true);
  assert.equal(isSummaryPipelineTerminal('', 'failed'), true);
  assert.equal(isSummaryPipelineTerminal('skipped_no_transcript', ''), true);
  assert.equal(isSummaryPipelineActive('', 'stopped'), true);
  assert.equal(isSummaryPipelineTerminal('summarizing', 'failed'), false);
  assert.equal(isSummaryPipelineTerminal('ready', 'failed'), false);
});
test('uses the newest structured summary even when an older one is embedded in the canonical card', () => {
  const oldSummary = {
    callSessionId: 'call-1',
    schemaVersion: 2,
    summaryVersion: 1,
    overview: 'Old.',
    sections: [],
  };
  const newSummary = {
    callSessionId: 'call-1',
    schemaVersion: 2,
    summaryVersion: 2,
    overview: 'New.',
    sections: [],
  };
  const result = dedupeCallRecordPosts([
    post('call', record({status: 'completed', summary: oldSummary, summaryAvailable: true}), 100),
    {id: 'summary-v2', text: '', me: false, who: 'JClaw', at: 200, callSummary: newSummary},
  ]);
  assert.equal(result[0].callRecord.summary.summaryVersion, 2);
  assert.equal(result[0].callRecord.summary.overview, 'New.');
});
test('does not downgrade an embedded summary when an older standalone post appears later', () => {
  const v2 = {
    callSessionId: 'call-1',
    schemaVersion: 2,
    summaryVersion: 2,
    overview: 'New.',
    sections: [],
  };
  const v1 = {
    callSessionId: 'call-1',
    schemaVersion: 2,
    summaryVersion: 1,
    overview: 'Old.',
    sections: [],
  };
  const result = dedupeCallRecordPosts([
    post('call-v2', record({status: 'completed', summary: v2, summaryAvailable: true}), 100),
    {id: 'summary-v1', text: '', me: false, who: 'JClaw', at: 200, callSummary: v1},
  ]);
  assert.equal(result[0].callRecord.summary.summaryVersion, 2);
});
test('merges a newer summary without losing stronger call outcome fields', () => {
  const summary = {
    callSessionId: 'call-1',
    schemaVersion: 2,
    summaryVersion: 2,
    overview: 'Done.',
    sections: [],
  };
  const result = dedupeCallRecordPosts([
    post(
      'answered',
      record({status: 'completed', answeredUsernames: ['bob'], durationSeconds: 60}),
      100,
    ),
    post('summary-card', record({status: 'missed', summary, summaryAvailable: true}), 200),
  ]);
  assert.equal(result[0].callRecord.status, 'completed');
  assert.equal(result[0].callRecord.durationSeconds, 60);
  assert.equal(result[0].callRecord.summary.summaryVersion, 2);
});
test('detail joined [] never erases the answered names carried by the card', () => {
  assert.deepEqual(mergeCallAnsweredUsernames([], ['qacall2']), ['qacall2']);
  assert.deepEqual(mergeCallAnsweredUsernames(['qacall2', 'qacall3'], ['qacall2']), [
    'qacall2',
    'qacall3',
  ]);
  assert.deepEqual(mergeCallAnsweredUsernames(undefined, []), []);
  assert.equal(
    deriveCallRecordStatus({
      recordStatus: 'cancelled',
      sessionStatus: 'ended',
      answered: true,
      hasSummary: false,
    }),
    'completed',
  );
});
test('answered sub-second calls say "under 1s", unanswered never do', () => {
  assert.equal(
    isSubSecondAnsweredCall({answered: true, durationSeconds: 0, durationMs: 365}),
    true,
  );
  assert.equal(
    isSubSecondAnsweredCall({answered: true, durationSeconds: 1, durationMs: 1570}),
    false,
  );
  assert.equal(isSubSecondAnsweredCall({answered: true, durationSeconds: 0}), true);
  assert.equal(
    isSubSecondAnsweredCall({answered: false, durationSeconds: 0, durationMs: 0}),
    false,
  );
});
test('recording note mirrors the recording outcome categories', () => {
  assert.equal(
    callRecordRecordingNoteKey('skipped', 'agent_call_not_recorded'),
    'calls.recording_note_agent',
  );
  assert.equal(
    callRecordRecordingNoteKey('skipped', 'call_too_short'),
    'calls.recording_note_too_short',
  );
  assert.equal(callRecordRecordingNoteKey('failed', 'recording_upload_failed'), null);
  assert.equal(callRecordRecordingNoteKey('ready', ''), null);
});
test('duration alone is never answer evidence', () => {
  assert.equal(
    hasCallAnswerEvidence({answeredUsernames: [], answeredAt: undefined, statuses: ['completed']}),
    false,
  );
  assert.equal(
    hasCallAnswerEvidence({answeredUsernames: [], statuses: ['ended', 'declined']}),
    false,
  );
  assert.equal(hasCallAnswerEvidence({answeredUsernames: ['bob']}), true);
  assert.equal(
    hasCallAnswerEvidence({answeredUsernames: [], answeredAt: '2026-10-31T10:00:00+09:00'}),
    true,
  );
  assert.equal(hasCallAnswerEvidence({statuses: ['connected']}), true);
  assert.equal(hasCallAnswerEvidence({hasSummary: true}), true);
});
test('unanswered terminal calls keep their own label instead of "completed"', () => {
  assert.equal(
    deriveCallRecordStatus({
      recordStatus: 'declined',
      sessionStatus: 'completed',
      answered: false,
      hasSummary: false,
    }),
    'declined',
  );
  assert.equal(
    deriveCallRecordStatus({
      recordStatus: 'cancelled',
      sessionStatus: 'completed',
      authoritativeStatus: 'ended',
      authoritativeTerminal: true,
      answered: false,
      hasSummary: false,
    }),
    'cancelled',
  );
  assert.equal(
    deriveCallRecordStatus({
      recordStatus: 'missed',
      sessionStatus: 'completed',
      authoritativeTerminal: true,
      answered: false,
      hasSummary: false,
    }),
    'missed',
  );
  assert.equal(
    deriveCallRecordStatus({
      recordStatus: 'completed',
      sessionStatus: 'completed',
      authoritativeStatus: 'declined',
      authoritativeTerminal: true,
      answered: false,
      hasSummary: false,
    }),
    'declined',
  );
  assert.equal(
    deriveCallRecordStatus({recordStatus: 'completed', answered: false, hasSummary: false}),
    'completed',
  );
});
test('unanswered terminal detection stops polling only when there is no answer evidence', () => {
  assert.equal(isUnansweredTerminalCall({status: 'declined', answered: false}), true);
  assert.equal(isUnansweredTerminalCall({status: 'completed', answered: false}), true);
  assert.equal(
    isUnansweredTerminalCall({status: 'ringing', terminal: true, answered: false}),
    true,
  );
  assert.equal(isUnansweredTerminalCall({status: 'completed', answered: true}), false);
  assert.equal(isUnansweredTerminalCall({status: 'ringing', answered: false}), false);
  assert.equal(
    isUnansweredTerminalCall({status: 'connected', terminal: false, answered: false}),
    false,
  );
});
test('backend skipped summary / recording are terminal for the summary spinner', () => {
  assert.equal(isSummaryPipelineTerminal('skipped', 'skipped'), true);
  assert.equal(isSummaryPipelineTerminal('', 'skipped'), true);
  assert.equal(isSummaryPipelineTerminal('skipped', ''), true);
});
test('a ringing-duration snapshot does not outrank a declined snapshot as "answered"', () => {
  const result = dedupeCallRecordPosts([
    post('declined', record({status: 'declined', durationSeconds: 0}), 100),
    post('old-duration', record({status: 'completed', durationSeconds: 12}), 200),
  ]);
  const chosen = result[0].callRecord;
  assert.equal(
    hasCallAnswerEvidence({
      answeredUsernames: chosen.answeredUsernames,
      answeredAt: chosen.answeredAt,
      statuses: [chosen.status],
    }),
    false,
  );
});
