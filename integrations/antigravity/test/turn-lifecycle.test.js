import assert from 'node:assert/strict'
import { test } from 'node:test'
import { hasForegroundWork, selectForegroundCompletion } from '../lib/turn-lifecycle.js'

const NOW = 1_900_000_000_000
const REPLY = 'The foreground reply is complete.'
const TASK_ID = '11111111-2222-4333-8444-555555555555/task-1'
const iso = ms => new Date(ms).toISOString()

function runningToolFixture({ plannerStatus = 'DONE', results = [], reply = true, callCount = 1 } = {}) {
  const calls = Array.from({ length: callCount }, () => ({ name: 'run_command', args: { CommandLine: 'example-check' } }))
  const turn = {
    streamingText: REPLY,
    foregroundAt: NOW - 10_000,
    activeThoughtStep: null,
    pendingThought: '',
    liveSteps: [{ step_index: 11, type: 'PLANNER_RESPONSE', status: 'RUNNING', tool_calls: calls }],
    exportedBaseMax: 9,
    exportBranch: '',
    inputCount: 1,
  }
  const steps = [
    { step_index: 10, type: 'USER_INPUT', status: 'DONE', content: 'check', created_at: iso(NOW - 59_000) },
    { step_index: 11, type: 'PLANNER_RESPONSE', status: plannerStatus, created_at: iso(NOW - 30_000), tool_calls: calls },
    ...results,
  ]
  if (reply) steps.push({ step_index: 12 + callCount, type: 'PLANNER_RESPONSE', status: 'DONE', content: REPLY, created_at: iso(NOW - 20_000) })
  const exported = { history: 'test-history', branch: '', steps }
  const options = {
    now: NOW,
    graceMs: 5_000,
    quietMs: 0,
    since: NOW - 60_000,
    tasks: () => ({ runningAll: [{ started_at: iso(NOW - 5_000) }] }),
  }
  return { turn, exported, options }
}

function backgroundResult(stepIndex = 12) {
  return {
    step_index: stepIndex,
    type: 'GENERIC',
    status: 'RUNNING',
    created_at: iso(NOW - 25_000),
    content: `Tool is running as a background task with task id: ${TASK_ID}`,
  }
}

function completion(fx) {
  return selectForegroundCompletion(fx.turn, fx.exported, fx.options)
}

test('a backgrounded tool and later completed reply do not count as foreground work', () => {
  const fx = runningToolFixture({ results: [backgroundResult()] })
  assert.equal(hasForegroundWork(fx.turn, fx.exported), false)
  assert.equal(completion(fx)?.index, 13)
})

test('a genuine foreground tool keeps completion blocked without full export evidence', () => {
  const runningResult = { step_index: 12, type: 'GENERIC', status: 'RUNNING', content: 'Still running in the foreground' }
  for (const fx of [
    runningToolFixture({ plannerStatus: 'RUNNING', results: [backgroundResult()] }),
    runningToolFixture({ results: [] }),
    runningToolFixture({ results: [runningResult] }),
    runningToolFixture({ results: [backgroundResult()], reply: false }),
  ]) {
    assert.equal(hasForegroundWork(fx.turn, fx.exported), true)
    assert.equal(completion(fx), undefined)
  }
  const withoutExport = runningToolFixture({ results: [backgroundResult()] })
  assert.equal(hasForegroundWork(withoutExport.turn), true)
})

test('a running foreground sibling keeps a parallel tool step blocked', () => {
  const foregroundResult = { step_index: 13, type: 'GENERIC', status: 'RUNNING', content: 'Sibling still running' }
  for (const results of [[backgroundResult(12)], [backgroundResult(12), foregroundResult]]) {
    const fx = runningToolFixture({ callCount: 2, results })
    assert.equal(hasForegroundWork(fx.turn, fx.exported), true)
    assert.equal(completion(fx), undefined)
  }
})
