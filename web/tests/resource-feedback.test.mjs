import { test } from 'node:test';
import assert from 'node:assert/strict';
import { createTaskFeedbackTracker, taskCategory } from '../src/taskFeedback.ts';

const feedback = (kind, result, state = 'succeeded') => createTaskFeedbackTracker().accept({ taskId: 'fixture', kind, state, result });
test('R2 distinguishes verified, interrupted, continuable and accepted object operations', () => {
  for (const action of ['write', 'delete', 'import', 'resolve']) {
    const kind = `apps.resources.r2.${action}`;
    assert.equal(taskCategory(kind), 'applications');
    assert.match(feedback(kind, { r2Verified: true }).message, /对象状态已核验/);
    assert.match(feedback(kind, { canContinue: true, verifyRequired: true }).message, /明确继续未提交/);
    const pending = feedback(kind, { verifyRequired: true }, 'failed');
    assert.equal(pending.kind, 'alert');
    assert.match(pending.message, /只读核验.*不会重放/);
    assert.doesNotMatch(pending.message, /资源新建/);
    assert.match(feedback(kind, { acceptedUnchecked: true }).message, /不代表变更成功/);
  }
});
test('D1 distinguishes execution, unknown, unsubmitted and explicitly accepted results', () => {
  for (const kind of ['apps.resources.d1.execute', 'apps.resources.d1.resolve']) {
    assert.equal(taskCategory(kind), 'applications');
    assert.match(feedback(kind, { d1Outcome: 'complete' }).message, /执行成功/);
    assert.match(feedback(kind, { d1Outcome: 'not_started' }, 'failed').message, /未提交执行/);
    assert.match(feedback(kind, { d1Outcome: 'unchecked' }).message, /不代表执行成功/);
    const pending = feedback(kind, { verifyRequired: true }, 'failed');
    assert.equal(pending.kind, 'alert');
    assert.match(pending.message, /D1 SQL.*继续查询.*不会重新执行/);
    assert.doesNotMatch(pending.message, /资源新建/);
  }
});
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
