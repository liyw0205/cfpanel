import test from 'node:test'
import assert from 'node:assert/strict'
import { workerCompatibilityError, workerScriptSettingsError, createWorkerHistoryDraft } from '../src/workerHistoryDraft.mjs'

const current = [
  { name: 'MODE', type: 'plain_text', text: 'current' },
  { name: 'REMOVED', type: 'plain_text', text: 'new' },
  { name: 'KEY', type: 'secret_text' },
  { name: 'DATA', type: 'kv_namespace' },
]
const settings = () => ({ compatibility_date: '2025-01-01', compatibility_flags: ['nodejs_compat'], bindings: [
  { name: 'MODE', type: 'plain_text', text: '' },
  { name: 'ADDED', type: 'plain_text', text: 'historical' },
  { name: 'KEY', type: 'secret_text', text: 'must-not-copy' },
  { name: 'DATA', type: 'kv_namespace' },
] })

test('history draft explicitly stages ordinary variables and compatibility without secrets', () => {
  const draft = createWorkerHistoryDraft(current, settings())
  assert.deepEqual(draft.compatibility, { date: '2025-01-01', flags: ['nodejs_compat'] })
  assert.deepEqual(draft.bindings.map(row => [row.name, row.action, row.value]), [
    ['MODE', 'set', ''], ['REMOVED', 'delete', 'new'], ['KEY', 'keep', ''], ['ADDED', 'set', 'historical'],
  ])
  assert.deepEqual(draft.skipped, [])
  assert.ok(!JSON.stringify(draft).includes('must-not-copy'))
  assert.equal(current[0].text, 'current')
})

test('history draft preserves type conflicts, unknown and non-ordinary bindings', () => {
  const historical = settings()
  historical.bindings = [
    { name: 'MODE', type: 'secret_text' }, { name: 'KEY', type: 'plain_text', text: 'unsafe' },
    { name: 'DATA', type: 'plain_text', text: 'unsafe' }, { name: 'JSON', type: 'json', json: { token: 'private' } },
  ]
  const draft = createWorkerHistoryDraft(current, historical)
  assert.deepEqual(draft.skipped, ['MODE', 'KEY', 'DATA', 'JSON'])
  assert.equal(draft.bindings.find(row => row.name === 'MODE').action, 'keep')
  assert.equal(draft.bindings.find(row => row.name === 'KEY').action, 'keep')
  assert.equal(draft.bindings.find(row => row.name === 'REMOVED').action, 'delete')
  assert.ok(!JSON.stringify(draft).includes('private'))
})

test('missing compatibility flags clear flags while unchanged variables remain keep', () => {
  const draft = createWorkerHistoryDraft(current, { compatibility_date: '2024-02-29', bindings: [
    { name: 'MODE', type: 'plain_text', text: 'current' }, { name: 'KEY', type: 'secret_text' },
  ] })
  assert.deepEqual(draft.compatibility.flags, [])
  assert.equal(draft.bindings[0].action, 'keep')
  assert.deepEqual(draft.skipped, [])
})

test('history draft restores safe script-level settings without exposing binding secrets', () => {
  const historical = settings()
  historical.logpush = true
  historical.tags = ['api', 'team-a']
  historical.tail_consumers = [{ service: 'logger', environment: 'production' }]
  historical.observability = { enabled: true, head_sampling_rate: 0.25, logs: { enabled: true, invocation_logs: false, persist: false } }
  const draft = createWorkerHistoryDraft(current, historical)
  assert.deepEqual(draft.scriptSettings, {
    logpush: true,
    tags: ['api', 'team-a'],
    tailConsumers: [{ service: 'logger', environment: 'production' }],
    observability: { enabled: true, headSamplingRate: 0.25, logs: { enabled: true, invocationLogs: false, persist: false } },
  })
  assert.ok(!JSON.stringify(draft).includes('must-not-copy'))
})

test('script setting edits enforce supported field limits', () => {
  assert.equal(workerScriptSettingsError({ tags: ['api'], tailConsumers: [{ service: 'logger' }], observability: { headSamplingRate: 1 } }), '')
  for (const value of [
    { tags: Array(11).fill('tag') }, { tags: ['api', 'api'] },
    { tailConsumers: [{ service: 'bad name' }] }, { observability: { headSamplingRate: 1.1 } },
    { tailConsumers: [{ service: 'logger' }, { service: 'logger' }] }, { tags: ['a\nb'] },
  ]) assert.ok(workerScriptSettingsError(value))
})

test('nullable histories and future consumer fields preserve unsupported settings', () => {
  const historical = settings()
  historical.tags = null
  historical.tail_consumers = [{ service: 'logger', future_option: true }]
  historical.observability = null
  const draft = createWorkerHistoryDraft(current, historical)
  assert.deepEqual(draft.scriptSettings, { tags: [], observability: null })
  assert.deepEqual(draft.skipped, ['Tail Consumer'])
  historical.tail_consumers = null
  assert.deepEqual(createWorkerHistoryDraft(current, historical).scriptSettings, { tags: [], tailConsumers: [], observability: null })
})

test('malformed or incomplete historical settings never become a destructive draft', () => {
  for (const value of [null, {}, { ...settings(), bindings: null }, { ...settings(), bindings: [settings().bindings[0], settings().bindings[0]] },
    { ...settings(), bindings: [{ name: 'KEY', type: 'plain_text' }] },
    { ...settings(), bindings: [{ name: '__proto__', type: 'plain_text', text: 'safe' }, { name: 'bad name', type: 'plain_text', text: 'bad' }] },
    { ...settings(), compatibility_date: '2025-02-29' }, { ...settings(), compatibility_flags: null },
    { ...settings(), compatibility_flags: ['nodejs_compat', 'nodejs_compat'] },
  ]) assert.throws(() => createWorkerHistoryDraft(current, value))
})

test('compatibility validation matches dates, limits and duplicate flag constraints', () => {
  assert.equal(workerCompatibilityError({ date: '2024-02-29', flags: [] }), '')
  for (const value of [{ date: '2025-02-29', flags: [] }, { date: '2024-01-01', flags: ['bad flag'] },
    { date: '2024-01-01', flags: Array(33).fill('flag') }, { date: '2024-01-01', flags: ['x', 'x'] },
    { date: '', flags: [] }, { date: '1999-01-01', flags: [] },
  ]) assert.ok(workerCompatibilityError(value))
})

test('streaming tail history explicitly stages service-only consumers without changing input', () => {
  const historical = { ...settings(), streaming_tail_consumers: [{ service: 'stream-logger' }] }
  const draft = createWorkerHistoryDraft(current, historical)
  assert.deepEqual(draft.scriptSettings.streamingTailConsumers, [{ service: 'stream-logger' }])
  draft.scriptSettings.streamingTailConsumers[0].service = 'edited'
  assert.equal(historical.streaming_tail_consumers[0].service, 'stream-logger')
  assert.deepEqual(createWorkerHistoryDraft(current, { ...settings(), streaming_tail_consumers: null }).scriptSettings.streamingTailConsumers, [])
  assert.ok(!Object.hasOwn(createWorkerHistoryDraft(current, settings()).scriptSettings, 'streamingTailConsumers'))
})

test('streaming tail history preserves unknown fields and rejects malformed configuration', () => {
  const draft = createWorkerHistoryDraft(current, { ...settings(), streaming_tail_consumers: [{ service: 'stream-logger', future: true }] })
  assert.ok(!Object.hasOwn(draft.scriptSettings, 'streamingTailConsumers'))
  assert.deepEqual(draft.skipped, ['Streaming Tail Consumer'])
  for (const value of [false, {}, [null], [{}], [{ service: 12 }], [{ service: 'bad name' }]]) {
    assert.throws(() => createWorkerHistoryDraft(current, { ...settings(), streaming_tail_consumers: value }))
  }
})

test('streaming tail draft validation keeps the service-only protocol and explicit clear', () => {
  assert.equal(workerScriptSettingsError({ streamingTailConsumers: [] }), '')
  assert.equal(workerScriptSettingsError({ streamingTailConsumers: [{ service: 'stream-logger' }] }), '')
  for (const consumers of [null, {}, [null], [{ service: '' }], [{ service: 'bad name' }], [{ service: 'logger', environment: 'prod' }], [{ service: 'logger' }, { service: 'logger' }], Array(101).fill({ service: 'logger' })]) {
    assert.ok(workerScriptSettingsError({ streamingTailConsumers: consumers }))
  }
})
