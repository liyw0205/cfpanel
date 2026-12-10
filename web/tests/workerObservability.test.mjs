import test from 'node:test'
import assert from 'node:assert/strict'
import { workerObservabilityError, workerObservabilityHistory, workerObservabilityDraft, workerObservabilityPatch, workerObservabilityDraftError } from '../src/workerObservability.mjs'
import { createWorkerHistoryDraft, workerScriptSettingsError } from '../src/workerHistoryDraft.mjs'

const current = () => ({
  enabled: true, head_sampling_rate: null, redact_query_string: true,
  agents: { enabled: true, head_sampling_rate: 0.5, persist: true }, issues: { enabled: true },
  logs: { enabled: true, invocation_logs: false, head_sampling_rate: 0.75, persist: true, destinations: ['logs'] },
  traces: { enabled: true, head_sampling_rate: 0.25, persist: true, destinations: ['traces'], propagation_policy: 'authenticated' },
})
const history = observability => ({ compatibility_date: '2026-11-01', compatibility_flags: [], bindings: [], observability })

test('complete history preserves null, zero, false, destinations and nested known fields', () => {
  const original = current(), expected = {
    enabled: true, headSamplingRate: null, redactQueryString: true,
    agents: { enabled: true, headSamplingRate: 0.5, persist: true }, issues: { enabled: true },
    logs: { enabled: true, invocationLogs: false, headSamplingRate: 0.75, persist: true, destinations: ['logs'] },
    traces: { enabled: true, headSamplingRate: 0.25, persist: true, destinations: ['traces'], propagationPolicy: 'authenticated' },
  }
  assert.deepEqual(workerObservabilityHistory(original), { change: expected, skipped: false })
  assert.deepEqual(createWorkerHistoryDraft([], history(original)).scriptSettings, { observability: expected })
  expected.logs.destinations.push('new')
  assert.deepEqual(original.logs.destinations, ['logs'])
})

test('historical missing, root null and nested null remain distinct from defaults', () => {
  const settings = history(null)
  assert.deepEqual(createWorkerHistoryDraft([], settings).scriptSettings, { observability: null })
  delete settings.observability
  assert.deepEqual(createWorkerHistoryDraft([], settings).scriptSettings, {})
  const old = { enabled: false, head_sampling_rate: 0, agents: null, issues: null, logs: null, traces: { propagation_policy: null, head_sampling_rate: null, destinations: [] } }
  const change = workerObservabilityHistory(old).change
  assert.deepEqual(change, { enabled: false, headSamplingRate: 0, agents: null, issues: null, logs: null, traces: { propagationPolicy: null, headSamplingRate: null, destinations: [] } })
  const draft = workerObservabilityDraft(current(), change)
  assert.deepEqual(workerObservabilityPatch(current(), draft), { enabled: false, headSamplingRate: 0, agents: null, issues: null, logs: null, traces: { propagationPolicy: null, headSamplingRate: null, destinations: [] } })
})

test('untouched controls and explicit unchanged values do not submit defaults', () => {
  for (const before of [undefined, null, { enabled: false, head_sampling_rate: 0, logs: null }, current()]) {
    const draft = workerObservabilityDraft(before)
    assert.equal(workerObservabilityPatch(before, draft), undefined)
    draft.mode = 'set'
    assert.equal(workerObservabilityPatch(before, draft), undefined)
  }
  assert.equal(workerObservabilityPatch(current(), workerObservabilityDraft(current(), workerObservabilityHistory(current()).change)), undefined)
  assert.equal(workerObservabilityDraft(current()).fields.headSamplingRate.original, 'null')
  assert.equal(workerObservabilityDraft().fields.headSamplingRate.original, '未设置')
})

test('explicit field and object reset produce minimal patches, never false or 1 defaults', () => {
  const before = current(), draft = workerObservabilityDraft(before)
  draft.mode = 'set'
  draft.groups.agents.mode = 'set'
  draft.groups.agents.fields.enabled.mode = 'set'; draft.groups.agents.fields.enabled.value = false
  draft.groups.agents.fields.headSamplingRate.mode = 'set'; draft.groups.agents.fields.headSamplingRate.value = 0
  draft.groups.logs.mode = 'set'; draft.groups.logs.fields.headSamplingRate.mode = 'null'
  draft.groups.logs.fields.destinations.mode = 'set'; draft.groups.logs.fields.destinations.value = ''
  draft.groups.issues.mode = 'null'
  draft.groups.traces.mode = 'set'; draft.groups.traces.fields.propagationPolicy.mode = 'null'
  assert.deepEqual(workerObservabilityPatch(before, draft), { agents: { enabled: false, headSamplingRate: 0 }, issues: null, logs: { headSamplingRate: null, destinations: [] }, traces: { propagationPolicy: null } })
  assert.equal(workerObservabilityDraftError(before, draft), '')
  draft.groups.logs.mode = 'keep'
  assert.ok(!Object.hasOwn(workerObservabilityPatch(before, draft), 'logs'))
  draft.mode = 'null'
  assert.equal(workerObservabilityPatch(before, draft), null)
  assert.equal(workerObservabilityPatch(null, draft), undefined)
})

test('new objects require explicit enabled states while existing ones preserve required values', () => {
  const draft = workerObservabilityDraft()
  draft.mode = 'set'; draft.fields.headSamplingRate.mode = 'null'
  assert.ok(workerObservabilityDraftError(undefined, draft))
  draft.fields.enabled.mode = 'set'; draft.fields.enabled.value = false
  assert.equal(workerObservabilityDraftError(null, draft), '')
  draft.groups.logs.mode = 'set'; draft.groups.logs.fields.persist.mode = 'set'
  assert.ok(workerObservabilityDraftError({ enabled: true, logs: null }, draft))
  draft.groups.logs.fields.enabled.mode = 'set'; draft.groups.logs.fields.invocationLogs.mode = 'set'
  assert.equal(workerObservabilityDraftError(null, draft), '')
  const partial = workerObservabilityDraft({ enabled: true, logs: { persist: true } })
  partial.mode = 'set'; partial.fields.headSamplingRate.mode = 'null'
  assert.ok(workerObservabilityDraftError({ enabled: true, logs: { persist: true } }, partial))
  partial.groups.logs.mode = 'null'
  assert.equal(workerObservabilityDraftError({ enabled: true, logs: { persist: true } }, partial), '')
})

test('extended field validation agrees with supported nullable and scalar types', () => {
  for (const value of [null, { enabled: false }, { headSamplingRate: null }, { logs: null, agents: null, issues: null, traces: null }, { logs: { destinations: [], headSamplingRate: 0, persist: false } }, { traces: { propagationPolicy: null } }]) {
    assert.equal(workerObservabilityError(value), '')
    assert.equal(workerScriptSettingsError({ observability: value }), '')
  }
  for (const value of [undefined, {}, [], false, { enabled: null }, { enabled: 'false' }, { redactQueryString: null }, { headSamplingRate: '' }, { headSamplingRate: -0.1 }, { headSamplingRate: NaN }, { agents: {} }, { logs: { destinations: null } }, { logs: { destinations: ['bad\nname'] } }, { logs: { invocationLogs: null } }, { traces: { propagationPolicy: 'default' } }, { traces: { persist: null } }, { traces: { future: true } }]) assert.ok(workerObservabilityError(value))
})

test('unknown historical fields skip the entire object without leaking or partially replaying it', () => {
  for (const observability of [{ ...current(), future: 'fixture-private' }, { ...current(), logs: { ...current().logs, future: 'fixture-private' } }]) {
    const settings = { ...history(observability), logpush: true }
    const draft = createWorkerHistoryDraft([], settings)
    assert.deepEqual(draft.scriptSettings, { logpush: true })
    assert.deepEqual(draft.skipped, ['Observability'])
    assert.ok(!JSON.stringify(draft).includes('fixture-private'))
  }
  for (const observability of [false, [], {}, { enabled: null }, { enabled: true, logs: [] }, { enabled: true, traces: { head_sampling_rate: 2 } }]) assert.throws(() => createWorkerHistoryDraft([], history(observability)))
})

test('destination drafts clone history arrays and normalize only explicitly edited input', () => {
  const before = current(), change = { logs: { destinations: ['new-log'] } }, draft = workerObservabilityDraft(before, change)
  draft.groups.logs.fields.destinations.value = ' one\r\n two \n'
  assert.deepEqual(workerObservabilityPatch(before, draft), { logs: { destinations: ['one', 'two'] } })
  assert.deepEqual(change.logs.destinations, ['new-log'])
  assert.deepEqual(before.logs.destinations, ['logs'])
})
