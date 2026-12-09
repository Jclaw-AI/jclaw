import assert from 'node:assert/strict';
import test from 'node:test';
import {readFileSync} from 'node:fs';
import {
  FEEDBACK_DESC_MAX,
  FEEDBACK_MAX_IMAGES,
  appVersionFromUA,
  buildFeedbackContext,
  buildFeedbackPayload,
  categoryLabelKey,
  checkSubmit,
  feedbackIdFromUrl,
  feedbackListPath,
  feedbackPatch,
  feedbackTime,
  firstLine,
  osFromUA,
  parseFeedbackDetail,
  parseFeedbackList,
  statusLabelKey,
  statusTone,
} from './feedbackModel.ts';
import {notifOpenLabelKey, notifOpenTarget} from '../notifications/notifModel.ts';
const WIN_ELECTRON_UA =
  'Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) JClaw/1.0.141 Chrome/130.0.0.0 Electron/33.0.0 Safari/537.36';
const MAC_CHROME_UA =
  'Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36';
test('status / category label keys and tones follow the spec wording', () => {
  assert.equal(statusLabelKey('open'), 'feedback.status.open');
  assert.equal(statusLabelKey('in_progress'), 'feedback.status.in_progress');
  assert.equal(statusLabelKey('resolved'), 'feedback.status.resolved');
  assert.equal(statusLabelKey('closed'), 'feedback.status.closed');
  assert.equal(
    statusLabelKey('weird'),
    'feedback.status.open',
    'unknown status falls back to open',
  );
  assert.equal(categoryLabelKey('bug'), 'feedback.cat.bug');
  assert.equal(categoryLabelKey('suggestion'), 'feedback.cat.suggestion');
  assert.equal(categoryLabelKey('nope'), 'feedback.cat.other');
  assert.deepEqual(['open', 'in_progress', 'resolved', 'closed'].map(statusTone), [
    'orange',
    'blue',
    'green',
    'muted',
  ]);
});
test('every label key exists in all four locales', () => {
  const keys = [
    ...['bug', 'suggestion', 'other'].map(categoryLabelKey),
    ...['open', 'in_progress', 'resolved', 'closed'].map(statusLabelKey),
    ...['mine', 'pending', 'all'].map((s) => `feedback.scope.${s}`),
    'notif.open.feedback',
  ];
  for (const loc of ['zh-CN', 'zh-TW', 'ja-JP', 'en-US']) {
    const dict = JSON.parse(
      readFileSync(new URL(`../../i18n/locales/${loc}.json`, import.meta.url), 'utf8'),
    );
    for (const k of keys) assert.ok(dict[k], `${loc} missing ${k}`);
  }
  const zh = JSON.parse(
    readFileSync(new URL('../../i18n/locales/zh-CN.json', import.meta.url), 'utf8'),
  );
  assert.equal(zh['feedback.status.open'], '待处理');
  assert.equal(zh['feedback.status.in_progress'], '处理中');
  assert.equal(zh['feedback.submitted'], '已提交，我们会尽快处理');
});
test('submit check: description or image required, length capped, waits for uploads', () => {
  assert.deepEqual(checkSubmit('  ', 0, 0), {ok: false, reason: 'empty'});
  assert.deepEqual(checkSubmit('', 1, 0), {ok: true});
  assert.deepEqual(checkSubmit('broken', 0, 0), {ok: true});
  assert.deepEqual(checkSubmit('x'.repeat(FEEDBACK_DESC_MAX + 1), 0, 0), {
    ok: false,
    reason: 'tooLong',
  });
  assert.deepEqual(checkSubmit('broken', 1, 1), {ok: false, reason: 'uploading'});
});
test('payload trims description, keeps at most 6 attachments with only the spec fields', () => {
  const atts = Array.from({length: 8}, (_, i) => ({
    file_id: `f${i}`,
    name: `s${i}.png`,
    mime: 'image/png',
    url: `/api/resources/files/f${i}`,
    extra: 1,
  }));
  const ctx = {platform: 'web', client: 'jclaw-web'};
  const p = buildFeedbackPayload({
    category: 'suggestion',
    description: '  hello \n',
    attachments: atts,
    context: ctx,
  });
  assert.equal(p.category, 'suggestion');
  assert.equal(p.description, 'hello');
  assert.equal(p.attachments.length, FEEDBACK_MAX_IMAGES);
  assert.deepEqual(p.attachments[0], {
    file_id: 'f0',
    name: 's0.png',
    mime: 'image/png',
    url: '/api/resources/files/f0',
  });
  assert.equal(p.context, ctx);
  assert.equal(
    buildFeedbackPayload({category: 'x', description: '', attachments: [], context: ctx}).category,
    'other',
  );
});
test('context: electron vs web, version/os from UA, screen, locale, page', () => {
  const e = buildFeedbackContext({
    isDesktopShell: true,
    userAgent: WIN_ELECTRON_UA,
    page: 'chat',
    locale: 'ja-JP',
    screenWidth: 1920,
    screenHeight: 1080,
  });
  assert.equal(e.platform, 'electron-win');
  assert.equal(e.client, 'jclaw-web');
  assert.equal(e.app_version, '1.0.141');
  assert.equal(e.os_version, 'Windows NT 10.0');
  assert.equal(e.page, 'chat');
  assert.equal(e.locale, 'ja-JP');
  assert.equal(e.screen, '1920x1080');
  assert.equal(e.user_agent, WIN_ELECTRON_UA);
  const w = buildFeedbackContext({
    isDesktopShell: false,
    userAgent: MAC_CHROME_UA,
    page: 'mine',
    locale: 'zh-CN',
  });
  assert.equal(w.platform, 'web');
  assert.equal('app_version' in w, false);
  assert.equal(w.os_version, 'macOS 10.15.7');
  assert.equal('screen' in w, false);
  assert.equal(appVersionFromUA('foo'), '');
  assert.equal(osFromUA('Mozilla/5.0 (iPhone; CPU iPhone OS 18_1 like Mac OS X)'), 'iOS 18.1');
});
test('list / detail parsing tolerates partial items and reads can_handle', () => {
  const r = parseFeedbackList({
    can_handle: true,
    items: [
      {
        id: 'fb1',
        category: 'bug',
        description: 'a',
        status: 'in_progress',
        attachments: [{file_id: 'x', name: 'x.png'}],
        context: {platform: 'web', screen: null},
      },
      {id: '', description: 'dropped'},
      null,
    ],
  });
  assert.equal(r.canHandle, true);
  assert.equal(r.items.length, 1);
  assert.equal(r.items[0].status, 'in_progress');
  assert.equal(
    r.items[0].attachments[0].url,
    '/api/resources/files/x',
    'url falls back to file proxy path',
  );
  assert.deepEqual(r.items[0].context, {platform: 'web'});
  assert.deepEqual(parseFeedbackList(null), {items: [], canHandle: false});
  const d = parseFeedbackDetail({item: {id: 'fb2', status: 'resolved', reply: 'done'}});
  assert.equal(d.canHandle, false);
  assert.equal(d.item.reply, 'done');
});
test('list path per scope', () => {
  assert.equal(feedbackListPath('mine'), '/api/feedback');
  assert.equal(feedbackListPath('pending'), '/api/feedback?scope=all&status=pending');
  assert.equal(feedbackListPath('all'), '/api/feedback?scope=all');
});
test('patch body only carries changed fields', () => {
  const item = {status: 'open', reply: ''};
  assert.equal(feedbackPatch(item, {status: 'open', reply: '  '}), null);
  assert.deepEqual(feedbackPatch(item, {status: 'resolved', reply: ''}), {status: 'resolved'});
  assert.deepEqual(feedbackPatch(item, {status: 'open', reply: ' fixed '}), {reply: 'fixed'});
  assert.deepEqual(
    feedbackPatch({status: 'in_progress', reply: 'old'}, {status: 'closed', reply: 'new'}),
    {status: 'closed', reply: 'new'},
  );
});
test('first line for list rows', () => {
  assert.equal(firstLine('\n\n  title line \nsecond'), 'title line');
  assert.equal(firstLine(''), '');
  assert.equal(firstLine('x'.repeat(100), 10), `${'x'.repeat(9)}…`);
});
test('deep link: push url /feedback/<id> and ?open_feedback=<id>', () => {
  assert.equal(feedbackIdFromUrl('/feedback/fb-123'), 'fb-123');
  assert.equal(feedbackIdFromUrl('https://jclaw.example/workbench-next/feedback/fb-9'), 'fb-9');
  assert.equal(feedbackIdFromUrl('/workbench-next/?open_feedback=fb-7'), 'fb-7');
  assert.equal(feedbackIdFromUrl('/workbench-next/?tab=mine'), '');
  assert.equal(feedbackIdFromUrl('/feedback/'), '');
});
test('time display: today HH:mm, this year M/D HH:mm, older Y/M/D', () => {
  const now = new Date(2026, 11, 1, 18, 0);
  assert.equal(feedbackTime(new Date(2026, 11, 1, 9, 5).toISOString(), now), '09:05');
  assert.equal(feedbackTime(new Date(2026, 10, 30, 23, 1).toISOString(), now), '11/30 23:01');
  assert.equal(feedbackTime(new Date(2025, 0, 2, 8, 0).toISOString(), now), '2025/1/2');
  assert.equal(feedbackTime('garbage', now), 'garbage');
});
test('notification target {type:"feedback"} opens the feedback detail even though category is ops', () => {
  const submitted = {
    kind: 'feedback_submitted',
    category: 'ops',
    target: {type: 'feedback', id: 'fb-1'},
  };
  assert.deepEqual(notifOpenTarget(submitted), {kind: 'feedback', id: 'fb-1'});
  assert.equal(notifOpenLabelKey({kind: 'feedback', id: 'fb-1'}), 'notif.open.feedback');
  assert.deepEqual(
    notifOpenTarget({
      kind: 'feedback_updated',
      category: 'ops',
      ref_type: 'feedback',
      ref_id: 'fb-2',
      target: {type: 'none'},
    }),
    {kind: 'feedback', id: 'fb-2'},
  );
  assert.equal(
    notifOpenTarget({kind: 'approval_effect_stuck', category: 'ops', target: {type: 'none'}}),
    null,
  );
});
