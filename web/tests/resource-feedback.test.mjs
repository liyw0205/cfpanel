import { test } from 'node:test';
import assert from 'node:assert/strict';
import { createTaskFeedbackTracker, taskCategory } from '../src/taskFeedback.ts';

const feedback = (kind, result, state = 'succeeded') => createTaskFeedbackTracker().accept({ taskId: 'fixture', kind, state, result });
test('KV unknown and accepted results never claim resource creation or verified success', () => {
  for (const action of ['write', 'delete', 'import', 'resolve']) {
    const kind = `apps.resources.kv.${action}`;
    assert.equal(taskCategory(kind), 'applications');
    assert.match(feedback(kind, { kvVerified: true }).message, /当前键状态已核验/);
    const unknown = feedback(kind, { verifyRequired: true }, 'failed');
    assert.match(unknown.message, /KV 数据变更.*只读核验.*不会重复写入/);
    assert.doesNotMatch(unknown.message, /资源新建/);
    const accepted = feedback(kind, { acceptedUnchecked: true });
    assert.equal(accepted.kind, 'alert');
    assert.match(accepted.message, /不表示变更成功/);
  }
});
test('resource deletion distinguishes verified, unresolved and acknowledged outcomes', () => {
  for (const kind of ['apps.resources.delete', 'apps.resources.verify']) {
    assert.equal(taskCategory(kind), 'applications');
    assert.match(feedback(kind, { resourceDeleted: true }).message, /删除并核验成功/);
    assert.match(feedback(kind, { verifyRequired: true }).message, /只读核验.*不会重复删除/);
    assert.match(feedback(kind, { acceptedPresent: true }).message, /仍存在.*未重复删除/);
    assert.equal(feedback(kind, { verifyRequired: true }).kind, 'alert');
  }
});
test('resource preview blockers are not advertised as deletion success', () => {
  const result = feedback('apps.resources.preview', { preview: { blockers: ['still shared'] } });
  assert.equal(result.kind, 'alert');
  assert.match(result.message, /不满足删除条件/);
  assert.doesNotMatch(result.message, /删除成功/);
  assert.match(feedback('apps.resources.forget', { forgotten: true }).message, /云端资源与数据保留/);
  assert.match(feedback('apps.resources.register', { registered: true }).message, /未自动绑定或部署/);
});
