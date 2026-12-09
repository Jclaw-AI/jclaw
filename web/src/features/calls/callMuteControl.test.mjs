import assert from 'node:assert/strict';
import fs from 'node:fs';
import test from 'node:test';
const callViewSource = fs.readFileSync(new URL('./CallView.tsx', import.meta.url), 'utf8');
const iconSource = fs.readFileSync(new URL('../../components/Icon.tsx', import.meta.url), 'utf8');
const shellSource = fs.readFileSync(
  new URL('../../shell/DesktopShell.tsx', import.meta.url),
  'utf8',
);
test('Web call bar exposes microphone mute and unmute states', () => {
  assert.match(callViewSource, /name=\{micEnabled \? 'mic' : 'micOff'\}/);
  assert.match(callViewSource, /micEnabled \? t\('call\.mute'\) : t\('call\.unmute'\)/);
  assert.match(callViewSource, /!micEnabled && styles\.floatMicMuted/);
  assert.match(iconSource, /\| 'micOff'/);
});
test('microphone state is synchronized with LiveKit without forced re-enable', () => {
  assert.match(callViewSource, /const desiredMicEnabled = micEnabledRef\.current/);
  assert.match(callViewSource, /setMicrophoneEnabled\(\s*desiredMicEnabled,/);
  assert.match(callViewSource, /setMicrophoneEnabled\(\s*next,/);
  assert.match(callViewSource, /roomConnectedRef\.current/);
});
test('microphone capture keeps browser audio processing enabled', () => {
  for (const option of ['echoCancellation', 'noiseSuppression', 'autoGainControl']) {
    assert.match(callViewSource, new RegExp(`${option}: true`));
  }
});
test('all supported locales include microphone control labels', () => {
  for (const locale of ['zh-CN', 'zh-TW', 'ja-JP', 'en-US']) {
    const messages = JSON.parse(
      fs.readFileSync(new URL(`../../i18n/locales/${locale}.json`, import.meta.url), 'utf8'),
    );
    assert.equal(typeof messages['call.mute'], 'string');
    assert.equal(typeof messages['call.unmute'], 'string');
    assert.equal(typeof messages['call.microphoneFailed'], 'string');
  }
});
test('group-call roster uses participant identity and localized controls', () => {
  assert.match(callViewSource, /participant\?\.identity \|\| participant\?\.name/);
  assert.match(callViewSource, /t\('call\.viewMembers'\)/);
  for (const locale of ['zh-CN', 'zh-TW', 'ja-JP', 'en-US']) {
    const messages = JSON.parse(
      fs.readFileSync(new URL(`../../i18n/locales/${locale}.json`, import.meta.url), 'utf8'),
    );
    for (const key of [
      'call.groupStartTitle',
      'call.members',
      'call.memberConnected',
      'call.viewMembers',
      'call.liveCaptionsReady',
      'call.liveCaptionsRetrying',
      'call.liveCaptionsDegraded',
    ]) {
      assert.equal(typeof messages[key], 'string', `${locale} missing ${key}`);
    }
  }
});
