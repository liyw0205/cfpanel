import { test } from 'node:test';
import assert from 'node:assert/strict';
import { createTaskFeedbackTracker, taskCategory } from '../src/taskFeedback.ts';

const feedback = (kind, result, state = 'succeeded') => createTaskFeedbackTracker().accept({ taskId: 'fixture', kind, state, result });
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
