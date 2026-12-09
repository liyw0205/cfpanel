import { test } from 'node:test';
import assert from 'node:assert/strict';
import { deniedTokenServices, partialTokenMessage, tokenScopeChecks } from '../src/tokenFeedback.ts';
import { createTaskFeedbackTracker } from '../src/taskFeedback.ts';

const task = (result, state = 'succeeded') => ({ taskId: 'token-fixture', kind: 'cloudflare.api-token.set', state, result });

test('partial Token permissions identify the saved scopes and uncheck only definite denials', () => {
  const finished = task({ saved: true, services: ['pages'], checks: [
    { service: 'dns', state: 'denied' }, { service: 'pages', state: 'verified' }, { service: 'workers', state: 'denied' },
  ] });
  assert.deepEqual(deniedTokenServices(finished), ['dns', 'workers']);
  assert.match(partialTokenMessage(finished), /已保存，可用于 Pages.*DNS、Workers.*取消勾选/);
  assert.deepEqual(createTaskFeedbackTracker().accept(finished), { kind: 'status', message: partialTokenMessage(finished) });
});

test('invalid Token and temporary errors never report saved or uncheck unverified scopes', () => {
  const invalid = task({ saved: false, invalidToken: true, services: [], checks: [{ service: 'dns', state: 'denied' }, { service: 'pages', state: 'invalid' }] }, 'failed');
  assert.deepEqual(deniedTokenServices(invalid), []);
  assert.equal(partialTokenMessage(invalid), undefined);
  const unavailable = task({ saved: false, services: ['dns'], checks: [{ service: 'dns', state: 'verified' }, { service: 'pages', state: 'unavailable' }] }, 'failed');
  assert.deepEqual(deniedTokenServices(unavailable), []);
  assert.equal(partialTokenMessage(unavailable), undefined);
});

test('all denied scopes are unchecked but failed and legacy tasks never claim partial saving', () => {
  const failed = task({ saved: false, services: [], checks: [{ service: 'dns', state: 'denied' }] }, 'failed');
  assert.deepEqual(deniedTokenServices(failed), ['dns']);
  assert.equal(partialTokenMessage(failed), undefined);
  assert.deepEqual(tokenScopeChecks(task({})), []);
  assert.deepEqual(tokenScopeChecks(task({ checks: [null, {}, { service: 'unknown', state: 'denied' }] })), []);
  assert.equal(partialTokenMessage(task({ saved: true, services: [], checks: [{ service: 'dns', state: 'denied' }] })), undefined);
});

test('independent Token configurations do not inherit global permission handling', () => {
  const independent = { ...task({ saved: true, services: ['pages'], checks: [{ service: 'dns', state: 'denied' }] }), kind: 'apps.token.set' };
  assert.deepEqual(tokenScopeChecks(independent), []);
  assert.deepEqual(deniedTokenServices(independent), []);
  assert.equal(partialTokenMessage(independent), undefined);
});

test('compatible Worker verification keeps scopes and describes the deployed-script limitation', () => {
  const checks = [{ service: 'dns', state: 'verified' }, { service: 'workers', state: 'verified', message: '已通过兼容脚本列表验证', discoveryLimited: true }];
  const finished = task({ saved: true, services: ['dns', 'workers'], checks });
  assert.deepEqual(deniedTokenServices(finished), []);
  assert.match(partialTokenMessage(finished), /可用于 DNS、Workers.*兼容接口.*仅包含已部署脚本/);
  assert.deepEqual(createTaskFeedbackTracker().accept(finished), { kind: 'status', message: partialTokenMessage(finished) });
  assert.equal(partialTokenMessage(task({ saved: false, services: [], checks }, 'failed')), undefined);
  const partial = task({ saved: true, services: ['workers'], checks: [...checks, { service: 'pages', state: 'denied' }] });
  assert.match(partialTokenMessage(partial), /Pages.*取消勾选.*Workers.*兼容接口/);
});
