import assert from 'node:assert/strict';
import test from 'node:test';
import {webhookUrlError, canSubmitWebhook} from './webhookUrl.ts';
test('只收 https：共享密钥随每一帧走请求头，明文 HTTP 等于把密钥贴在网上', () => {
  assert.equal(webhookUrlError('https://hooks.example.com/jclaw'), null);
  assert.equal(webhookUrlError('http://hooks.example.com/jclaw'), 'not-https');
  assert.equal(webhookUrlError('wss://hooks.example.com'), 'not-https');
  assert.equal(webhookUrlError('ftp://x/y'), 'not-https');
});
test('URL 里不许带凭据 —— 它会被存库并回显在设置页上', () => {
  assert.equal(webhookUrlError('https://user:pass@hooks.example.com/x'), 'has-credentials'); // trufflehog:ignore (test fixture)
  assert.equal(webhookUrlError('https://user@hooks.example.com/x'), 'has-credentials');
});
test('空与畸形分开报，别让人对着一句「格式错误」猜自己是不是没填', () => {
  assert.equal(webhookUrlError(''), 'empty');
  assert.equal(webhookUrlError('   '), 'empty');
  assert.equal(webhookUrlError('not a url'), 'bad-url');
  assert.equal(webhookUrlError('https://'), 'bad-url');
});
test('canSubmit：开着必须有合法 URL；关着允许空（先存着不发）', () => {
  assert.equal(canSubmitWebhook(true, 'https://ok.example.com'), true);
  assert.equal(canSubmitWebhook(true, ''), false, '开着却没地址，不该放行');
  assert.equal(canSubmitWebhook(true, 'http://ok.example.com'), false);
  assert.equal(canSubmitWebhook(false, ''), true);
  assert.equal(canSubmitWebhook(false, 'http://bad.example.com'), false);
});
