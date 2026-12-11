import { test } from 'node:test';
import assert from 'node:assert/strict';
import { errorMessage, presentError } from '../src/errors.ts';

test('HTTP errors prioritize codes and keep useful fixed diagnostics', () => {
  assert.match(errorMessage('opaque failure', 'invalid_credentials'), /格式无效/);
  assert.match(errorMessage('opaque failure', 'task_conflict'), /任务冲突/);
  assert.match(errorMessage('opaque failure', 'cloudflare_not_ready'), /尚未就绪/);
  assert.match(errorMessage('a usable cloudflared binary is required', 'cloudflare_not_ready'), /可运行/);
  assert.match(errorMessage('opaque failure', 'upstream_timeout'), /尚不能确定/);
  assert.equal(errorMessage('上传目录超过大小限制', 'upload_too_large'), '上传目录超过大小限制');
  assert.equal(errorMessage('opaque failure', 'unknown_code'), '请求未完成，请核对当前状态。');
});

test('task failures translate only fixed application messages', () => {
  assert.match(errorMessage('invalid Cloudflare certificate or tunnel credentials'), /格式无效/);
  assert.match(errorMessage('cloudflared command failed; verify account permissions and CLI compatibility'), /远端操作未完成/);
  assert.match(errorMessage('context deadline exceeded'), /尚不能确定/);
  assert.match(errorMessage('unknown CLI stderr: unauthorized 403'), /核对当前状态/);
  assert.doesNotMatch(errorMessage('unknown CLI stderr: unauthorized 403'), /证书无效|授权失效/);
  assert.equal(errorMessage('证书文件不能超过 64 KiB'), '证书文件不能超过 64 KiB');
});

test('network and abort failures do not claim invalid authorization', () => {
  assert.match(presentError(new TypeError('Failed to fetch')), /检查网络/);
  assert.match(presentError(new DOMException('aborted', 'AbortError')), /超时/);
  assert.match(presentError(new Error('opaque failure')), /核对当前状态/);
});

test('cloudflared task diagnostics use concise hints without rendering raw output', () => {
  const prefix = 'cloudflared command failed; verify account permissions and CLI compatibility';
  for (const [reason, hint] of [['permission', /Token 权限/], ['network', /检查网络/], ['conflict', /资源存在冲突/], ['rate_limit', /请求过于频繁/], ['command', /远端操作未完成/]]) {
    const message = errorMessage(`${prefix} (${reason})\nraw fixture diagnostic`);
    assert.match(message, hint);
    assert.doesNotMatch(message, /raw fixture|授权失效|证书无效/);
  }
  assert.match(errorMessage(`${prefix} (permission)\nraw fixture diagnostic`, 'upstream_failed'), /远端操作未完成/);
});
