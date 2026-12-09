import type {ChatCallRecord, ChatPostUI} from '../../data/chat';
const CALL_ANSWER_EVIDENCE_STATUSES = new Set(['answered', 'connected']);
const CALL_ENDED_STATUSES = new Set(['completed', 'ready', 'ended']);
const CALL_UNANSWERED_LABEL_STATUSES = ['missed', 'declined', 'cancelled', 'interrupted'] as const;
const CALL_UNANSWERED_TERMINAL_STATUSES = new Set([
  'missed',
  'declined',
  'cancelled',
  'interrupted',
  'ended',
]);
const SUMMARY_TERMINAL_STATUSES = new Set([
  'failed',
  'error',
  'skipped',
  'skipped_no_transcript',
  'skipped_short_transcript',
  'no_transcript',
  'unavailable',
]);
const SUMMARY_READY_STATUSES = new Set(['completed', 'complete', 'done', 'ready']);
const RECORDING_TERMINAL_STATUSES = new Set(['failed', 'error', 'skipped', 'unavailable']);
const SUMMARY_PIPELINE_STATUSES = new Set([
  'pending',
  'processing',
  'stopping',
  'queued',
  'transcribing',
  'summarizing',
  'requested',
]);
const RECORDING_HANDOFF_STATUSES = new Set([
  'pending',
  'processing',
  'stopping',
  'queued',
  'transcribing',
  'requested',
  'ready',
  'stopped',
  'completed',
  'complete',
  'done',
]);
function normalized(value: unknown) {
  return String(value || '')
    .trim()
    .toLowerCase();
}
function hasStructuredSummary(record: ChatCallRecord) {
  return (
    !!record.summary &&
    (!!record.summary.overview ||
      record.summary.sections.some((section) => section.items.length > 0))
  );
}
function postSummaryVersion(post?: ChatPostUI) {
  return post?.callSummary?.summaryVersion || post?.callRecord?.summary?.summaryVersion || 0;
}
function recordRank(post: ChatPostUI): [number, number, number, number] {
  const record = post.callRecord!;
  const answeredCount = record.answeredUsernames.length;
  const status = normalized(record.status);
  const outcomeRank = hasCallAnswerEvidence({
    answeredUsernames: record.answeredUsernames,
    answeredAt: record.answeredAt,
    statuses: [status],
  })
    ? 2
    : CALL_UNANSWERED_TERMINAL_STATUSES.has(status) || CALL_ENDED_STATUSES.has(status)
      ? 1
      : 0;
  return [outcomeRank, record.durationSeconds, answeredCount, post.updatedAt || post.at];
}
function isHigherRank(candidate: ChatPostUI, current: ChatPostUI) {
  const a = recordRank(candidate);
  const b = recordRank(current);
  for (let index = 0; index < a.length; index += 1) {
    if (a[index] !== b[index]) return a[index] > b[index];
  }
  return false;
}
export function dedupeCallRecordPosts(posts: ChatPostUI[]): ChatPostUI[] {
  const canonicalBySession = new Map<string, ChatPostUI>();
  const anchorBySession = new Map<string, ChatPostUI>();
  const summaryBySession = new Map<string, ChatPostUI>();
  for (const post of posts) {
    const summarySessionId = post.callSummary?.callSessionId;
    if (summarySessionId) {
      const currentSummary = summaryBySession.get(summarySessionId);
      const currentVersion = postSummaryVersion(currentSummary);
      const candidateVersion = post.callSummary?.summaryVersion || 0;
      if (
        !currentSummary ||
        candidateVersion > currentVersion ||
        (candidateVersion === currentVersion &&
          (post.updatedAt || post.at) > (currentSummary.updatedAt || currentSummary.at))
      ) {
        summaryBySession.set(summarySessionId, post);
      }
    }
    const sessionId = post.callRecord?.callSessionId;
    if (!sessionId) continue;
    const embeddedSummary = post.callRecord?.summary;
    if (embeddedSummary) {
      const currentSummary = summaryBySession.get(sessionId);
      const currentVersion = postSummaryVersion(currentSummary);
      const candidateVersion = embeddedSummary.summaryVersion || 0;
      if (
        !currentSummary ||
        candidateVersion > currentVersion ||
        (candidateVersion === currentVersion &&
          (post.updatedAt || post.at) > (currentSummary.updatedAt || currentSummary.at))
      ) {
        summaryBySession.set(sessionId, post);
      }
    }
    if (!anchorBySession.has(sessionId)) anchorBySession.set(sessionId, post);
    const current = canonicalBySession.get(sessionId);
    if (!current || isHigherRank(post, current)) canonicalBySession.set(sessionId, post);
  }
  const emitted = new Set<string>();
  return posts.flatMap((post) => {
    const sessionId = post.callRecord?.callSessionId;
    if (!sessionId) return [post];
    if (emitted.has(sessionId)) return [];
    emitted.add(sessionId);
    const anchor = anchorBySession.get(sessionId)!;
    const canonical = canonicalBySession.get(sessionId)!;
    const summaryPost = summaryBySession.get(sessionId);
    const bestSummary = summaryPost?.callSummary || summaryPost?.callRecord?.summary;
    const callRecord = bestSummary
      ? {...canonical.callRecord!, summary: bestSummary, summaryAvailable: true}
      : canonical.callRecord;
    return [{...anchor, callRecord}];
  });
}
export function isSummaryPipelineActive(summaryStatus: string, recordingStatus: string) {
  return (
    SUMMARY_PIPELINE_STATUSES.has(normalized(summaryStatus)) ||
    RECORDING_HANDOFF_STATUSES.has(normalized(recordingStatus))
  );
}
export function isSummaryPipelineTerminal(summaryStatus: string, recordingStatus: string) {
  const summary = normalized(summaryStatus);
  if (SUMMARY_PIPELINE_STATUSES.has(summary) || SUMMARY_READY_STATUSES.has(summary)) return false;
  return (
    SUMMARY_TERMINAL_STATUSES.has(summary) ||
    RECORDING_TERMINAL_STATUSES.has(normalized(recordingStatus))
  );
}
export function hasCallAnswerEvidence({
  hasSummary,
  answeredUsernames,
  answeredAt,
  statuses = [],
}: {
  hasSummary?: boolean;
  answeredUsernames?: readonly unknown[] | null;
  answeredAt?: unknown;
  statuses?: unknown[];
}) {
  if (hasSummary) return true;
  if (
    Array.isArray(answeredUsernames) &&
    answeredUsernames.some((name) => String(name || '').trim())
  )
    return true;
  if (String(answeredAt || '').trim()) return true;
  return statuses.some((status) => CALL_ANSWER_EVIDENCE_STATUSES.has(normalized(status)));
}
export function isUnansweredTerminalCall({
  status,
  terminal,
  answered,
}: {
  status?: string;
  terminal?: boolean;
  answered: boolean;
}) {
  if (answered) return false;
  const raw = normalized(status);
  return (
    terminal === true || CALL_UNANSWERED_TERMINAL_STATUSES.has(raw) || CALL_ENDED_STATUSES.has(raw)
  );
}
export function deriveCallRecordStatus({
  recordStatus,
  sessionStatus,
  authoritativeStatus,
  authoritativeTerminal,
  answered,
  hasSummary,
}: {
  recordStatus: ChatCallRecord['status'];
  sessionStatus?: string;
  authoritativeStatus?: string;
  authoritativeTerminal?: boolean;
  answered: boolean;
  hasSummary: boolean;
}): ChatCallRecord['status'] {
  if (hasSummary) return 'completed';
  const raw = normalized(authoritativeStatus || sessionStatus || recordStatus);
  const hasAnswered =
    answered || hasCallAnswerEvidence({statuses: [recordStatus, sessionStatus, raw]});
  const unansweredOutcome = [authoritativeStatus, sessionStatus, recordStatus]
    .map(normalized)
    .find((status) => (CALL_UNANSWERED_LABEL_STATUSES as readonly string[]).includes(status)) as
    ChatCallRecord['status'] | undefined;
  if (authoritativeTerminal === true) {
    if (hasAnswered) return 'completed';
    return unansweredOutcome || 'cancelled';
  }
  if (hasAnswered) {
    const statusImpliesTerminal = [
      'completed',
      'ready',
      'ended',
      'missed',
      'declined',
      'cancelled',
      'interrupted',
    ].includes(raw);
    return authoritativeTerminal !== false && statusImpliesTerminal ? 'completed' : 'connected';
  }
  if (raw === 'ended') return unansweredOutcome || 'cancelled';
  if (raw === 'ready' || raw === 'completed') return unansweredOutcome || 'completed';
  if (['ringing', 'connected', 'missed', 'declined', 'cancelled', 'interrupted'].includes(raw))
    return raw as ChatCallRecord['status'];
  return recordStatus;
}
export function mergeCallAnsweredUsernames(
  detailJoined: unknown,
  recordAnswered: string[],
): string[] {
  const fromDetail = Array.isArray(detailJoined) ? detailJoined.map(String) : [];
  return Array.from(
    new Set([...fromDetail, ...recordAnswered].map((value) => value.trim()).filter(Boolean)),
  );
}
export function isSubSecondAnsweredCall({
  answered,
  durationSeconds,
  durationMs,
}: {
  answered: boolean;
  durationSeconds: number;
  durationMs?: number;
}) {
  if (!answered) return false;
  if (typeof durationMs === 'number' && Number.isFinite(durationMs)) return durationMs < 1000;
  return durationSeconds < 1;
}
export function callRecordRecordingNoteKey(
  recordingStatus?: string,
  recordingStatusDetail?: string,
): 'calls.recording_note_agent' | 'calls.recording_note_too_short' | null {
  if (normalized(recordingStatus) !== 'skipped') return null;
  const detail = normalized(recordingStatusDetail);
  if (detail === 'agent_call_not_recorded') return 'calls.recording_note_agent';
  if (detail === 'call_too_short') return 'calls.recording_note_too_short';
  return null;
}
