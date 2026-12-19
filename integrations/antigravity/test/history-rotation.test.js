import assert from 'node:assert/strict'
import { randomUUID } from 'node:crypto'
import { appendFileSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import { DatabaseSync } from 'node:sqlite'
import { setTimeout as delay } from 'node:timers/promises'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { test } from 'node:test'
import { fileURLToPath } from 'node:url'
import { startFakeNode, until as untilWithDefault } from '../../runtime-sdk/testing/fake-node.js'
import { createAgyRuntime } from '../lib/runtime.js'

const until = (description, fn) => untilWithDefault(description, fn, 15_000)
const FAKE = fileURLToPath(new URL('./fake-acp-stream.mjs', import.meta.url))
const RAW = '11111111-2222-4333-8444-555555555555'
const SESSION = `agy-${RAW}`

function transcriptPath(directory) {
  return join(directory, 'config/brain', RAW, '.system_generated/logs/transcript_full.jsonl')
}

function writeTranscript(directory, steps) {
  const file = transcriptPath(directory)
  mkdirSync(join(file, '..'), { recursive: true })
  writeFileSync(file, `${steps.map((step) => JSON.stringify(step)).join('\n')}\n`)
}

async function fixture(t, opts = {}) {
  const directory = mkdtempSync(join(tmpdir(), 'agy-history-rotation-'))
  const logs = []
  writeFileSync(join(directory, 'updates.jsonl'), '')
  writeFileSync(join(directory, 'calls.jsonl'), '')
  mkdirSync(join(directory, 'config/brain', RAW), { recursive: true })
  const socketPath = process.platform === 'win32'
    ? String.raw`\\.\pipe\agy-history-rotation-${randomUUID()}`
    : undefined
  const node = await startFakeNode(t, socketPath ? { path: socketPath } : {})
  const runtime = createAgyRuntime({
    agyBin: process.execPath,
    agyArgs: [FAKE, directory],
    agyDir: join(directory, 'config'),
    home: directory,
    socketPath: node.path,
    exportPollMs: 40,
    watchPollMs: 40,
    log: (line) => logs.push(String(line)),
    ...opts,
  })
  t.after(async () => {
    await runtime.stop()
    rmSync(directory, { recursive: true, force: true })
  })
  runtime.start()
  await node.ready
  await node.peer.call('session.start', { cwd: directory, assistant: true })
  await node.peer.call('session.watch', { session_id: SESSION })
  await until('session listed', () => node.last('runtime.sessions')?.sessions.some((row) => row.session_id === SESSION))
  const calls = () => readFileSync(join(directory, 'calls.jsonl'), 'utf8').split('\n').filter(Boolean).map(JSON.parse)
  const update = (value) => appendFileSync(join(directory, 'updates.jsonl'), `${JSON.stringify(value)}\n`)
  const rotations = () => logs.filter((line) => line.startsWith('agy history rotate'))
  return { directory, node, runtime, calls, update, logs, rotations }
}

const userStep = (index, text, createdAt) => ({
  step_index: index,
  source: 'USER_EXPLICIT',
  type: 'USER_INPUT',
  status: 'DONE',
  content: text,
  ...createdAt ? { created_at: createdAt } : {},
})
const replyStep = (index, text, createdAt, extra = {}) => ({
  step_index: index,
  source: 'MODEL',
  type: 'PLANNER_RESPONSE',
  status: 'DONE',
  content: text,
  ...createdAt ? { created_at: createdAt } : {},
  ...extra,
})

async function settleLive(node, calls, update, text, clientMsgId) {
  await node.peer.call('session.send', { session_id: SESSION, text: 'Hello', assistant: true, ...clientMsgId ? { client_msg_id: clientMsgId } : {} })
  await until('prompt started', () => calls().filter((call) => call.method === 'session/prompt').length === 1)
  update({ sessionUpdate: 'agent_message_chunk', content: { type: 'text', text } })
  update({ end: true })
  return until('settled live reply', async () => {
    const page = await node.peer.call('session.items', { session_id: SESSION })
    return page.items.some((item) => item.text === text) ? page : null
  })
}

test('an equivalent projection handoff with volatile response metadata keeps history with zero rotations', async (t) => {
  const { directory, node, calls, update, rotations } = await fixture(t)
  const live = await settleLive(node, calls, update, 'Final answer', 'msg-handoff')
  const liveUser = live.items.find((item) => item.role === 'user' && item.kind === 'text')
  const liveReply = live.items.find((item) => item.role === 'assistant' && item.kind === 'text')
  const batchCount = node.all('session.items').length

  // Response usage/model are volatile display metadata: the exported step renders the same
  // logical message with the same identity, so the projection handoff must not rotate history.
  writeTranscript(directory, [
    userStep(0, 'Hello', liveUser.ts),
    replyStep(1, 'Final answer', liveReply.ts, { model: 'test-model', usage: { input_tokens: 25, output_tokens: 7 } }),
  ])
  const handoff = await until('equivalent handoff with response metadata', () => node.all('session.items').slice(batchCount)
    .find((candidate) => candidate.history === live.history && candidate.update === true && candidate.items?.some((item) => item.id === liveReply.id)))
  assert.notEqual(handoff, undefined)
  const page = await node.peer.call('session.items', { session_id: SESSION })
  assert.equal(page.history, live.history)
  assert.equal(page.items.find((item) => item.id === liveReply.id)?.text, 'Final answer')
  assert.deepEqual(rotations(), [])
})

test('a trailing non-structural metadata update keeps history with zero rotations', async (t) => {
  const { directory, node, rotations } = await fixture(t)
  const created = '2026-01-01T00:00:00Z'
  writeTranscript(directory, [userStep(0, 'Question', created), replyStep(1, 'Answer', created)])
  const before = await node.peer.call('session.items', { session_id: SESSION })
  assert.deepEqual(before.items.map((item) => item.text), ['Question', 'Answer'])

  appendFileSync(transcriptPath(directory), `${JSON.stringify(replyStep(1, 'Answer', created, {
    model: 'test-model', usage: { input_tokens: 9, output_tokens: 3 },
  }))}\n`)
  const page = await until('trailing metadata update rendered', async () => {
    const candidate = await node.peer.call('session.items', { session_id: SESSION })
    return candidate.items.some((item) => item.role === 'assistant' && item.usage) ? candidate : null
  })
  assert.equal(page.history, before.history)
  assert.deepEqual(page.items.map((item) => item.text), ['Question', 'Answer'])
  assert.deepEqual(rotations(), [])
})

test('a normal append keeps history with zero rotations', async (t) => {
  const { directory, node, rotations } = await fixture(t)
  const created = '2026-01-01T00:00:00Z'
  writeTranscript(directory, [userStep(0, 'Question', created), replyStep(1, 'Answer', created)])
  const before = await node.peer.call('session.items', { session_id: SESSION })

  appendFileSync(transcriptPath(directory), `${JSON.stringify(userStep(2, 'Follow-up', '2026-01-01T00:00:01Z'))}\n${JSON.stringify(replyStep(3, 'Second answer', '2026-01-01T00:00:02Z'))}\n`)
  const page = await until('normal append visible', async () => {
    const candidate = await node.peer.call('session.items', { session_id: SESSION })
    return candidate.items.some((item) => item.text === 'Second answer') ? candidate : null
  })
  assert.equal(page.history, before.history)
  assert.deepEqual(page.items.filter((item) => item.kind === 'text').map((item) => item.text), ['Question', 'Answer', 'Follow-up', 'Second answer'])
  assert.deepEqual(rotations(), [])
})

test('a real branch rewrite rotates history once and logs the triggering branch field', async (t) => {
  const { directory, node, rotations } = await fixture(t)
  const created = '2026-01-01T00:00:00Z'
  writeTranscript(directory, [userStep(0, 'Question', created), replyStep(1, 'First answer', created)])
  const before = await node.peer.call('session.items', { session_id: SESSION })

  appendFileSync(transcriptPath(directory), `${JSON.stringify(replyStep(1, 'Replacement answer', '2026-01-01T00:00:05Z'))}\n`)
  const page = await until('branch rewrite visible', async () => {
    const candidate = await node.peer.call('session.items', { session_id: SESSION })
    return candidate.history !== before.history && candidate.items.some((item) => item.text === 'Replacement answer') ? candidate : null
  })
  assert.notEqual(page.history, before.history)
  const lines = rotations()
  assert.equal(lines.length, 1)
  assert.match(lines[0], /^agy history rotate /)
  assert.match(lines[0], /reason=structural-change/)
  assert.match(lines[0], /field=branch/)
})

test('whole-second shifted CLI timestamps on a branched session hand off with zero rotations and survive restart', async (t) => {
  const f = await fixture(t)
  const { directory, node, calls, update, rotations } = f
  // Seed a branched transcript (previous step replacement set state.branch != "").
  writeTranscript(directory, [
    userStep(0, 'Seed', '2026-01-01T00:00:00Z'),
    replyStep(1, 'Old reply', '2026-01-01T00:00:01Z'),
    replyStep(1, 'Branched reply', '2026-01-01T00:00:02Z'),
  ])
  const seed = await node.peer.call('session.items', { session_id: SESSION })
  assert.match(seed.history, /:branch:/)
  const seedRotations = rotations().length

  // Run a live turn: startedIso has millisecond precision and live chunks run at wall-clock ms.
  await node.peer.call('session.send', { session_id: SESSION, text: 'Hello real CLI', client_msg_id: 'msg-real-cli' })
  await until('prompt started', () => calls().some((r) => r.method === 'session/prompt'))
  update({ sessionUpdate: 'agent_thought_chunk', content: { type: 'text', text: 'Thinking first' } })
  update({ sessionUpdate: 'agent_message_chunk', content: { type: 'text', text: 'Answer after shift' } })
  update({ end: true })
  const live = await until('live thought + reply visible', async () => {
    const page = await node.peer.call('session.items', { session_id: SESSION })
    return page.items.some((item) => item.kind === 'thinking' && item.text === 'Thinking first') &&
      page.items.some((item) => item.kind === 'text' && item.text === 'Answer after shift')
      ? page : null
  })
  const liveUser = live.items.find((item) => item.role === 'user' && item.text === 'Hello real CLI')
  const liveThought = live.items.find((item) => item.kind === 'thinking' && item.text === 'Thinking first')
  const liveReply = live.items.find((item) => item.kind === 'text' && item.text === 'Answer after shift')
  assert.ok(liveUser && liveThought && liveReply)
  assert.equal(liveThought.seq, liveReply.seq, 'thinking and reply share one PLANNER_RESPONSE step')

  // Simulate agy CLI exporting whole-second timestamps several seconds later than live creation.
  const shiftWholeSec = (iso, plusSec) => {
    const d = new Date(Date.parse(iso) + plusSec * 1000)
    return d.toISOString().replace(/\.\d{3}Z$/, 'Z')
  }
  const exportedSteps = [
    userStep(0, 'Seed', '2026-01-01T00:00:00Z'),
    replyStep(1, 'Old reply', '2026-01-01T00:00:01Z'),
    replyStep(1, 'Branched reply', '2026-01-01T00:00:02Z'),
    userStep(2, 'Hello real CLI', shiftWholeSec(liveUser.ts, 1)),
    replyStep(3, 'Answer after shift', shiftWholeSec(liveReply.ts, 9), {
      thinking: 'Thinking first',
      model: 'test-model',
      usage: { input_tokens: 18, output_tokens: 6 },
    }),
  ]
  const batchCount = node.all('session.items').length
  writeTranscript(directory, exportedSteps)

  const handoff = await until('semantic handoff update without rotating history', () => node.all('session.items').slice(batchCount)
    .find((candidate) => candidate.history === live.history && candidate.update === true &&
      candidate.items?.some((item) => item.id === liveReply.id)))
  assert.notEqual(handoff, undefined)
  const settled = await node.peer.call('session.items', { session_id: SESSION })
  assert.equal(settled.history, live.history)
  assert.equal(settled.items.find((item) => item.id === liveUser.id)?.text, 'Hello real CLI')
  assert.equal(settled.items.find((item) => item.id === liveThought.id)?.text, 'Thinking first')
  assert.equal(settled.items.find((item) => item.id === liveReply.id)?.text, 'Answer after shift')
  assert.equal(settled.items.filter((item) => item.kind === 'text').length, 4)
  assert.deepEqual(rotations().slice(seedRotations), [])

  // Restart runtime against the same brain directory: adopted IDs & history must persist cleanly.
  await f.runtime.stop()
  const logs2 = []
  const node2 = await startFakeNode(t)
  const runtime2 = createAgyRuntime({
    agyBin: join(directory, 'agy'),
    agyDir: join(directory, 'config'),
    home: directory,
    socketPath: node2.path,
    exportPollMs: 40,
    log: (line) => logs2.push(line),
  })
  t.after(() => runtime2.stop())
  runtime2.start()
  await node2.ready
  const restarted = await node2.peer.call('session.items', { session_id: SESSION })
  assert.equal(restarted.history, live.history)
  assert.equal(restarted.items.find((item) => item.id === liveUser.id)?.text, 'Hello real CLI')
  assert.equal(restarted.items.find((item) => item.id === liveThought.id)?.text, 'Thinking first')
  assert.equal(restarted.items.find((item) => item.id === liveReply.id)?.text, 'Answer after shift')

  // Subsequent branch rewrite at reused index must STILL rotate history and mint distinct IDs.
  writeTranscript(directory, [
    ...exportedSteps,
    replyStep(3, 'Rewritten reply', shiftWholeSec(liveReply.ts, 20)),
  ])
  const rewound = await until('branch rewrite after handoff rotates once', async () => {
    const candidate = await node2.peer.call('session.items', { session_id: SESSION })
    return candidate.history !== live.history && candidate.items.some((item) => item.text === 'Rewritten reply') ? candidate : null
  })
  const rewrittenReply = rewound.items.find((item) => item.text === 'Rewritten reply')
  assert.ok(rewrittenReply && rewrittenReply.id !== liveReply.id)
})

// A live tool turn (#35542): the companion names each live call live_call_<turn>_<n>, the export call_<line>_<n>.
const toolStep = (index, createdAt, calls, extra = {}) => ({ ...replyStep(index, '', createdAt), tool_calls: calls, ...extra })
const resultStep = (index, text, createdAt) => ({ step_index: index, source: 'MODEL', type: 'GENERIC', status: 'DONE', content: text, created_at: createdAt })
const viewFile = (path) => ({ name: 'view_file', args: { AbsolutePath: path } })
const wholeSecondLater = (iso) => new Date((Math.floor(Date.parse(iso) / 1000) + 1) * 1000).toISOString().replace(/\.\d{3}Z$/, 'Z')
const seedSteps = [userStep(0, 'Seed', '2026-01-01T00:00:00Z'), replyStep(1, 'Seed reply', '2026-01-01T00:00:01Z')]

async function liveToolTurn(t, updates) {
  const f = await fixture(t)
  writeTranscript(f.directory, seedSteps)
  await f.node.peer.call('session.items', { session_id: SESSION })
  await f.node.peer.call('session.send', { session_id: SESSION, text: 'Check the files', client_msg_id: 'msg-tools' })
  await until('prompt started', () => f.calls().some((call) => call.method === 'session/prompt'))
  for (const value of updates) f.update(value)
  f.update({ sessionUpdate: 'agent_message_chunk', content: { type: 'text', text: 'Files checked' } })
  f.update({ end: true })
  const live = await until('live tool turn visible', async () => {
    const page = await f.node.peer.call('session.items', { session_id: SESSION })
    return page.items.some((item) => item.text === 'Files checked') && page.items.filter((item) => item.kind === 'tool_result').length === updates.filter((value) => value.status === 'completed').length ? page : null
  })
  // Whole-second export timestamps of each live step, keyed by the live item's sequence number.
  const at = (seq) => wholeSecondLater(live.items.find((item) => item.seq === seq).ts)
  const first = live.items.find((item) => item.text === 'Check the files').seq
  return { ...f, live, at, first, batchCount: f.node.all('session.items').length, seedRotations: f.rotations().length }
}

test('an aligned live tool turn with thinking and tool call hands off with zero rotations', async (t) => {
  const f = await liveToolTurn(t, [
    { sessionUpdate: 'agent_thought_chunk', content: { type: 'text', text: 'Plan the check' } },
    { sessionUpdate: 'tool_call', toolCallId: 'tc1', title: 'view_file', rawInput: { AbsolutePath: '/tmp/a' } },
    { sessionUpdate: 'tool_call_update', toolCallId: 'tc1', status: 'completed', rawOutput: 'contents of a' },
  ])
  const { live, at, first } = f
  const liveThought = live.items.find((item) => item.kind === 'thinking')
  const liveUse = live.items.find((item) => item.kind === 'tool_use')
  const liveResult = live.items.find((item) => item.kind === 'tool_result')
  assert.equal(liveThought.seq, liveUse.seq, 'thinking and tool_use share one PLANNER_RESPONSE step')
  assert.match(liveUse.tool_use_id, /^live_call_/)
  assert.equal(liveResult.tool_use_id, liveUse.tool_use_id)

  writeTranscript(f.directory, [
    ...seedSteps,
    userStep(first - 1, 'Check the files', at(first)),
    toolStep(first, at(first + 1), [viewFile('/tmp/a')], { thinking: 'Plan the check' }),
    resultStep(first + 1, 'contents of a', at(first + 2)),
    replyStep(first + 2, 'Files checked', at(first + 3)),
  ])
  await until('tool turn handed off under the same history', () => f.node.all('session.items').slice(f.batchCount)
    .find((batch) => batch.history === live.history && batch.update === true && batch.items?.some((item) => item.id === liveResult.id)))
  const settled = await f.node.peer.call('session.items', { session_id: SESSION })
  assert.equal(settled.history, live.history)
  const thought = settled.items.find((item) => item.id === liveThought.id)
  const use = settled.items.find((item) => item.id === liveUse.id)
  const result = settled.items.find((item) => item.id === liveResult.id)
  assert.equal(thought?.text, 'Plan the check')
  assert.equal(use?.kind, 'tool_use')
  assert.equal(result?.text, 'contents of a')
  assert.match(use.tool_use_id, /^call_/)
  assert.equal(result.tool_use_id, use.tool_use_id)
  assert.deepEqual(f.rotations().slice(f.seedRotations), [])
})

test('multi-round turn with text+tool, thinking+text+parallel out-of-order tools, and thinking+reply hands off with zero rotations', async (t) => {
  const f = await liveToolTurn(t, [
    // Round 1: text + tool_call (no thinking)
    { sessionUpdate: 'agent_message_chunk', content: { type: 'text', text: 'Inspecting file a.' } },
    { sessionUpdate: 'tool_call', toolCallId: 'tc1', title: 'view_file', rawInput: { AbsolutePath: '/tmp/a' } },
    { sessionUpdate: 'tool_call_update', toolCallId: 'tc1', status: 'completed', rawOutput: 'contents of a' },
    // Round 2: thinking + text + two parallel tool calls completing out of order
    { sessionUpdate: 'agent_thought_chunk', content: { type: 'text', text: 'Read b and c together' } },
    { sessionUpdate: 'agent_message_chunk', content: { type: 'text', text: 'Inspecting b and c.' } },
    { sessionUpdate: 'tool_call', toolCallId: 'tc2', title: 'view_file', rawInput: { AbsolutePath: '/tmp/b' } },
    { sessionUpdate: 'tool_call', toolCallId: 'tc3', title: 'view_file', rawInput: { AbsolutePath: '/tmp/c' } },
    { sessionUpdate: 'tool_call_update', toolCallId: 'tc3', status: 'completed', rawOutput: 'contents of c' },
    { sessionUpdate: 'tool_call_update', toolCallId: 'tc2', status: 'completed', rawOutput: 'contents of b' },
    // Round 3: thinking before final reply
    { sessionUpdate: 'agent_thought_chunk', content: { type: 'text', text: 'Ready to summarize' } },
  ])
  const { live, at, first } = f
  const uses = live.items.filter((item) => item.kind === 'tool_use')
  const results = live.items.filter((item) => item.kind === 'tool_result')
  assert.equal(uses.length, 3)
  assert.equal(results.length, 3)
  assert.equal(uses[1].seq, uses[2].seq, 'parallel tool calls share one PLANNER_RESPONSE step')
  assert.equal(results[0].seq, first + 2)
  assert.equal(results[1].seq, first + 4)
  assert.equal(results[1].text, 'contents of b')
  assert.equal(results[2].seq, first + 5)
  assert.equal(results[2].text, 'contents of c')

  writeTranscript(f.directory, [
    ...seedSteps,
    userStep(first - 1, 'Check the files', at(first)),
    toolStep(first, at(first + 1), [viewFile('/tmp/a')], { content: 'Inspecting file a.' }),
    resultStep(first + 1, 'contents of a', at(first + 2)),
    toolStep(first + 2, at(first + 3), [viewFile('/tmp/b'), viewFile('/tmp/c')], {
      thinking: 'Read b and c together',
      content: 'Inspecting b and c.',
    }),
    resultStep(first + 3, 'contents of b', at(first + 4)),
    resultStep(first + 4, 'contents of c', at(first + 5)),
    replyStep(first + 5, 'Files checked', at(first + 6), { thinking: 'Ready to summarize' }),
  ])
  const liveFinal = live.items.find((item) => item.text === 'Files checked')
  await until('multi-round tool turn handed off under the same history', () => f.node.all('session.items').slice(f.batchCount)
    .find((batch) => batch.history === live.history && batch.update === true && batch.items?.some((item) => item.id === liveFinal.id)))
  const settled = await f.node.peer.call('session.items', { session_id: SESSION })
  assert.equal(settled.history, live.history)
  for (const liveUse of uses) {
    const settledUse = settled.items.find((item) => item.id === liveUse.id)
    const liveRes = results.find((item) => item.tool_use_id === liveUse.tool_use_id)
    const settledRes = settled.items.find((item) => item.id === liveRes.id)
    assert.match(settledUse?.tool_use_id ?? '', /^call_/)
    assert.equal(settledRes?.tool_use_id, settledUse.tool_use_id)
    assert.equal(settledRes?.text, liveRes.text)
  }
  assert.deepEqual(f.rotations().slice(f.seedRotations), [])
})

test('interleaved post-tool text and early parallel tool completion stay in one PLANNER_RESPONSE step with zero rotations', async (t) => {
  // 1. Response text arriving after the first tool_call stays attached to the same PLANNER_RESPONSE (no tool_use/text divergence).
  const f1 = await liveToolTurn(t, [
    { sessionUpdate: 'agent_thought_chunk', content: { type: 'text', text: 'Plan interleaved check' } },
    { sessionUpdate: 'tool_call', toolCallId: 'tc1', title: 'view_file', rawInput: { AbsolutePath: '/tmp/a' } },
    { sessionUpdate: 'agent_message_chunk', content: { type: 'text', text: 'Checking a and b.' } },
    { sessionUpdate: 'tool_call', toolCallId: 'tc2', title: 'view_file', rawInput: { AbsolutePath: '/tmp/b' } },
    { sessionUpdate: 'tool_call_update', toolCallId: 'tc1', status: 'completed', rawOutput: 'contents of a' },
    { sessionUpdate: 'tool_call_update', toolCallId: 'tc2', status: 'completed', rawOutput: 'contents of b' },
  ])
  const uses1 = f1.live.items.filter((item) => item.kind === 'tool_use')
  const text1 = f1.live.items.find((item) => item.text === 'Checking a and b.')
  const thought1 = f1.live.items.find((item) => item.kind === 'thinking')
  assert.ok(thought1 && text1 && uses1.length === 2)
  assert.equal(thought1.seq, text1.seq)
  assert.equal(uses1[0].seq, text1.seq)
  assert.equal(uses1[1].seq, text1.seq)
  writeTranscript(f1.directory, [
    ...seedSteps,
    userStep(f1.first - 1, 'Check the files', f1.at(f1.first)),
    toolStep(f1.first, f1.at(f1.first + 1), [viewFile('/tmp/a'), viewFile('/tmp/b')], {
      thinking: 'Plan interleaved check',
      content: 'Checking a and b.',
    }),
    resultStep(f1.first + 1, 'contents of a', f1.at(f1.first + 2)),
    resultStep(f1.first + 2, 'contents of b', f1.at(f1.first + 3)),
    replyStep(f1.first + 3, 'Files checked', f1.at(f1.first + 4)),
  ])
  const final1 = f1.live.items.find((item) => item.text === 'Files checked')
  await until('post-tool-text response handed off cleanly', () => f1.node.all('session.items').slice(f1.batchCount)
    .find((batch) => batch.history === f1.live.history && batch.update === true && batch.items?.some((item) => item.id === final1.id)))
  assert.deepEqual(f1.rotations().slice(f1.seedRotations), [])

  // 2. A parallel tool completing while a sibling is still running before another parallel tool_call arrives keeps one PLANNER_RESPONSE step,
  //    while a subsequent tool round after all prior tools finished (with no thinking or text) starts a fresh PLANNER_RESPONSE step.
  const f2 = await liveToolTurn(t, [
    { sessionUpdate: 'agent_thought_chunk', content: { type: 'text', text: 'Read interleaved parallel calls' } },
    { sessionUpdate: 'agent_message_chunk', content: { type: 'text', text: 'Inspecting all three.' } },
    { sessionUpdate: 'tool_call', toolCallId: 'tc1', title: 'view_file', rawInput: { AbsolutePath: '/tmp/a' } },
    { sessionUpdate: 'tool_call', toolCallId: 'tc2', title: 'view_file', rawInput: { AbsolutePath: '/tmp/b' } },
    { sessionUpdate: 'tool_call_update', toolCallId: 'tc1', status: 'completed', rawOutput: 'contents of a' },
    { sessionUpdate: 'tool_call', toolCallId: 'tc3', title: 'view_file', rawInput: { AbsolutePath: '/tmp/c' } },
    { sessionUpdate: 'tool_call_update', toolCallId: 'tc3', status: 'completed', rawOutput: 'contents of c' },
    { sessionUpdate: 'tool_call_update', toolCallId: 'tc2', status: 'completed', rawOutput: 'contents of b' },
    // Next round starts directly with a tool call (no thinking, no narration) after all parallel calls on round 1 finished.
    { sessionUpdate: 'tool_call', toolCallId: 'tc4', title: 'view_file', rawInput: { AbsolutePath: '/tmp/d' } },
    { sessionUpdate: 'tool_call_update', toolCallId: 'tc4', status: 'completed', rawOutput: 'contents of d' },
  ])
  const uses2 = f2.live.items.filter((item) => item.kind === 'tool_use')
  const results2 = f2.live.items.filter((item) => item.kind === 'tool_result')
  assert.equal(uses2.length, 4)
  assert.equal(uses2[0].seq, uses2[1].seq)
  assert.equal(uses2[1].seq, uses2[2].seq)
  assert.notEqual(uses2[3].seq, uses2[0].seq)
  assert.deepEqual(results2.map((item) => [item.seq, item.text]), [
    [f2.first + 2, 'contents of a'],
    [f2.first + 3, 'contents of b'],
    [f2.first + 4, 'contents of c'],
    [f2.first + 6, 'contents of d'],
  ])
  writeTranscript(f2.directory, [
    ...seedSteps,
    userStep(f2.first - 1, 'Check the files', f2.at(f2.first)),
    toolStep(f2.first, f2.at(f2.first + 1), [viewFile('/tmp/a'), viewFile('/tmp/b'), viewFile('/tmp/c')], {
      thinking: 'Read interleaved parallel calls',
      content: 'Inspecting all three.',
    }),
    resultStep(f2.first + 1, 'contents of a', f2.at(f2.first + 2)),
    resultStep(f2.first + 2, 'contents of b', f2.at(f2.first + 3)),
    resultStep(f2.first + 3, 'contents of c', f2.at(f2.first + 4)),
    toolStep(f2.first + 4, f2.at(f2.first + 5), [viewFile('/tmp/d')]),
    resultStep(f2.first + 5, 'contents of d', f2.at(f2.first + 6)),
    replyStep(f2.first + 6, 'Files checked', f2.at(f2.first + 7)),
  ])
  const final2 = f2.live.items.find((item) => item.text === 'Files checked')
  await until('early-completing parallel calls handed off cleanly', () => f2.node.all('session.items').slice(f2.batchCount)
    .find((batch) => batch.history === f2.live.history && batch.update === true && batch.items?.some((item) => item.id === final2.id)))
  assert.deepEqual(f2.rotations().slice(f2.seedRotations), [])

  // 3. Single tool call where text arrives while the tool is still running attaches text before the tool result.
  const f3 = await liveToolTurn(t, [
    { sessionUpdate: 'tool_call', toolCallId: 'tc1', title: 'view_file', rawInput: { AbsolutePath: '/tmp/a' } },
    { sessionUpdate: 'agent_message_chunk', content: { type: 'text', text: 'Reading a now.' } },
    { sessionUpdate: 'tool_call_update', toolCallId: 'tc1', status: 'completed', rawOutput: 'contents of a' },
  ])
  const use3 = f3.live.items.find((item) => item.kind === 'tool_use')
  const text3 = f3.live.items.find((item) => item.text === 'Reading a now.')
  assert.equal(use3.seq, text3.seq)
  writeTranscript(f3.directory, [
    ...seedSteps,
    userStep(f3.first - 1, 'Check the files', f3.at(f3.first)),
    toolStep(f3.first, f3.at(f3.first + 1), [viewFile('/tmp/a')], { content: 'Reading a now.' }),
    resultStep(f3.first + 1, 'contents of a', f3.at(f3.first + 2)),
    replyStep(f3.first + 2, 'Files checked', f3.at(f3.first + 3)),
  ])
  const final3 = f3.live.items.find((item) => item.text === 'Files checked')
  await until('single-tool post-call text handed off cleanly', () => f3.node.all('session.items').slice(f3.batchCount)
    .find((batch) => batch.history === f3.live.history && batch.update === true && batch.items?.some((item) => item.id === final3.id)))
  assert.deepEqual(f3.rotations().slice(f3.seedRotations), [])
})

test('a real kind mismatch between live and export still rotates and names both kinds', async (t) => {
  const f = await liveToolTurn(t, [
    { sessionUpdate: 'agent_thought_chunk', content: { type: 'text', text: 'Plan the check' } },
    { sessionUpdate: 'tool_call', toolCallId: 'tc1', title: 'view_file', rawInput: { AbsolutePath: '/tmp/a' } },
    { sessionUpdate: 'tool_call_update', toolCallId: 'tc1', status: 'completed', rawOutput: 'contents of a' },
  ])
  const { live, at, first } = f
  // Export omits the thinking block from the merged step, shifting tool_use into #0 where live showed thinking.
  writeTranscript(f.directory, [
    ...seedSteps,
    userStep(first - 1, 'Check the files', at(first)),
    toolStep(first, at(first + 1), [viewFile('/tmp/a')]),
    resultStep(first + 1, 'contents of a', at(first + 2)),
    replyStep(first + 2, 'Files checked', at(first + 3)),
  ])
  const page = await until('missing thinking rotates history', async () => {
    const candidate = await f.node.peer.call('session.items', { session_id: SESSION })
    return candidate.history !== live.history && candidate.committed_to_seq === undefined ? candidate : null
  })
  assert.equal(page.items.filter((item) => item.kind === 'tool_use').length, 1)
  const lines = f.rotations().slice(f.seedRotations)
  assert.equal(lines.length, 1)
  assert.match(lines[0], new RegExp(`reason=projected-handoff-divergence field=kind kinds=thinking/tool_use item=${first + 1}@`))
})

test('a result the export pairs with another call still rotates', async (t) => {
  const f = await liveToolTurn(t, [
    { sessionUpdate: 'tool_call', toolCallId: 'tc1', title: 'view_file', rawInput: { AbsolutePath: '/tmp/a' } },
    { sessionUpdate: 'tool_call', toolCallId: 'tc2', title: 'view_file', rawInput: { AbsolutePath: '/tmp/b' } },
    { sessionUpdate: 'tool_call_update', toolCallId: 'tc2', status: 'completed', rawOutput: 'contents of b' },
  ])
  const { live, at, first } = f
  // Live paired result at first+2 with tc2 (second call). An intervening silent step in export clears step-index
  // matching so map.js pairs first+2 with tc1 instead: the same exported call id cannot pair with both live calls.
  writeTranscript(f.directory, [
    ...seedSteps,
    userStep(first - 1, 'Check the files', at(first)),
    toolStep(first, at(first + 1), [viewFile('/tmp/a'), viewFile('/tmp/b')]),
    { step_index: first + 1, source: 'MODEL', type: 'EPHEMERAL_MESSAGE', status: 'DONE', created_at: at(first + 1) },
    resultStep(first + 2, 'contents of b', at(first + 3)),
    replyStep(first + 3, 'Files checked', at(first + 4)),
  ])
  await until('re-paired result rotates history', async () => {
    const candidate = await f.node.peer.call('session.items', { session_id: SESSION })
    return candidate.history !== live.history && candidate.committed_to_seq === undefined ? candidate : null
  })
  const lines = f.rotations().slice(f.seedRotations)
  assert.equal(lines.length, 1)
  assert.match(lines[0], new RegExp(`reason=projected-handoff-divergence field=tool_use_id item=${first + 3}@`))
})

test('mid-turn steer with thinking and streamed reply hands off with zero rotations', async (t) => {
  const f = await fixture(t)
  writeTranscript(f.directory, seedSteps)
  await f.node.peer.call('session.items', { session_id: SESSION })
  const seedRotations = f.rotations().length

  await f.node.peer.call('session.send', { session_id: SESSION, text: 'Check part one', client_msg_id: 'msg-init' })
  await until('initial prompt started', () => f.calls().filter((c) => c.method === 'session/prompt').length === 1)
  f.update({ sessionUpdate: 'agent_thought_chunk', content: { type: 'text', text: 'Inspecting part one' } })
  f.update({ sessionUpdate: 'agent_message_chunk', content: { type: 'text', text: 'Part one ' } })
  await until('initial text streaming', () => f.node.last('session.delta')?.text === 'Part one ')

  const ack = await f.node.peer.call('session.send', {
    session_id: SESSION, text: 'Also check part two', steer: true, client_msg_id: 'msg-steer',
  })
  assert.deepEqual(ack, { ok: true })
  await until('steer prompt started', () => f.calls().filter((c) => c.method === 'session/prompt').length === 2)
  f.update({ sessionUpdate: 'agent_message_chunk', content: { type: 'text', text: 'done.' } })
  await until('part one completed in stream', () => f.node.last('session.delta')?.text === 'Part one done.')

  const preSteer = await f.node.peer.call('session.items', { session_id: SESSION })
  const atPre = (seq) => wholeSecondLater(preSteer.items.find((item) => item.seq === seq).ts)
  const first = preSteer.items.find((item) => item.text === 'Check part one').seq
  const midSteps = [
    ...seedSteps,
    userStep(first - 1, 'Check part one', atPre(first)),
    replyStep(first, 'Part one done.', atPre(first + 1), { thinking: 'Inspecting part one' }),
    userStep(first + 1, 'Also check part two', wholeSecondLater(new Date().toISOString())),
  ]
  writeTranscript(f.directory, midSteps)
  await until('steered input published live', async () => {
    const page = await f.node.peer.call('session.items', { session_id: SESSION })
    return page.items.some((item) => item.text === 'Also check part two')
  })

  f.update({ sessionUpdate: 'agent_thought_chunk', content: { type: 'text', text: 'Inspecting part two' } })
  f.update({ sessionUpdate: 'agent_message_chunk', content: { type: 'text', text: 'Part two done.' } })
  f.update({ end: true })
  const live = await until('steered reply visible live', async () => {
    const page = await f.node.peer.call('session.items', { session_id: SESSION })
    return page.items.some((item) => item.text === 'Part two done.') ? page : null
  })
  const livePart1 = live.items.find((item) => item.text === 'Part one done.')
  const livePart2 = live.items.find((item) => item.text === 'Part two done.')
  const liveThought2 = live.items.find((item) => item.text === 'Inspecting part two')
  assert.equal(liveThought2.seq, livePart2.seq)
  const batchCount = f.node.all('session.items').length

  writeTranscript(f.directory, [
    ...midSteps,
    replyStep(first + 2, 'Part two done.', wholeSecondLater(livePart2.ts), { thinking: 'Inspecting part two' }),
  ])
  await until('steered turn handed off without rotation', () => f.node.all('session.items').slice(batchCount)
    .find((batch) => batch.history === live.history && batch.update === true && batch.items?.some((item) => item.id === livePart2.id)))
  const settled = await f.node.peer.call('session.items', { session_id: SESSION })
  assert.equal(settled.history, live.history)
  assert.equal(settled.items.find((item) => item.id === livePart1.id)?.text, 'Part one done.')
  assert.equal(settled.items.find((item) => item.id === livePart2.id)?.text, 'Part two done.')
  assert.equal(settled.items.find((item) => item.text === 'Also check part two')?.queued, true)
  assert.deepEqual(f.rotations().slice(seedRotations), [])
})

test('delayed steer export keeps steered input ahead of the next round thinking and hands off with zero rotations', async (t) => {
  const f = await fixture(t)
  writeTranscript(f.directory, seedSteps)
  await f.node.peer.call('session.items', { session_id: SESSION })
  const seedRotations = f.rotations().length

  await f.node.peer.call('session.send', { session_id: SESSION, text: 'Check part one', client_msg_id: 'msg-dsteer-1' })
  await until('initial prompt started', () => f.calls().filter((c) => c.method === 'session/prompt').length === 1)
  f.update({ sessionUpdate: 'agent_thought_chunk', content: { type: 'text', text: 'Inspecting part one' } })
  f.update({ sessionUpdate: 'agent_message_chunk', content: { type: 'text', text: 'Part one ' } })
  await until('initial text streaming', () => f.node.last('session.delta')?.text === 'Part one ')

  const ack = await f.node.peer.call('session.send', {
    session_id: SESSION, text: 'Also check part two', steer: true, client_msg_id: 'msg-dsteer-2',
  })
  assert.deepEqual(ack, { ok: true })
  await until('steer prompt started', () => f.calls().filter((c) => c.method === 'session/prompt').length === 2)
  f.update({ sessionUpdate: 'agent_message_chunk', content: { type: 'text', text: 'done.' } })
  await until('part one completed in stream', () => f.node.last('session.delta')?.text === 'Part one done.')

  // Next-round thinking arrives BEFORE the steered input is flushed to disk.
  f.update({ sessionUpdate: 'agent_thought_chunk', content: { type: 'text', text: 'Inspecting part two' } })
  f.update({ sessionUpdate: 'agent_message_chunk', content: { type: 'text', text: 'Part two done.' } })
  f.update({ end: true })

  const live = await until('delayed steer reply settled live', async () => {
    const page = await f.node.peer.call('session.items', { session_id: SESSION })
    return page.items.some((item) => item.text === 'Part two done.') ? page : null
  })
  const livePart1 = live.items.find((item) => item.text === 'Part one done.')
  const liveSteer = live.items.find((item) => item.text === 'Also check part two')
  const liveThought2 = live.items.find((item) => item.text === 'Inspecting part two')
  const livePart2 = live.items.find((item) => item.text === 'Part two done.')
  assert.ok(livePart1 && liveSteer && liveThought2 && livePart2)
  assert.equal(liveSteer.seq, livePart1.seq + 1, 'steered input must follow prior reply before next-round thinking')
  assert.equal(liveThought2.seq, liveSteer.seq + 1, 'next-round thinking must follow steered input')
  assert.equal(liveThought2.seq, livePart2.seq, 'next-round thinking and reply must share one PLANNER_RESPONSE step')

  const at = (seq) => wholeSecondLater(live.items.find((item) => item.seq === seq).ts)
  const first = live.items.find((item) => item.text === 'Check part one').seq
  const batchCount = f.node.all('session.items').length
  writeTranscript(f.directory, [
    ...seedSteps,
    userStep(first - 1, 'Check part one', at(first)),
    replyStep(first, 'Part one done.', at(first + 1), { thinking: 'Inspecting part one' }),
    userStep(first + 1, 'Also check part two', at(first + 2)),
    replyStep(first + 2, 'Part two done.', at(first + 3), { thinking: 'Inspecting part two' }),
  ])
  await until('delayed steer turn handed off without rotation', () => f.node.all('session.items').slice(batchCount)
    .find((batch) => batch.history === live.history && batch.update === true && batch.items?.some((item) => item.id === livePart2.id)))
  const settled = await f.node.peer.call('session.items', { session_id: SESSION })
  assert.equal(settled.history, live.history)
  assert.equal(settled.items.find((item) => item.id === liveSteer.id)?.queued, true)
  assert.equal(settled.items.find((item) => item.id === livePart2.id)?.text, 'Part two done.')
  assert.deepEqual(f.rotations().slice(seedRotations), [])
})

test('ACP-confirmed interrupted turn hands off when export matches and rotates on real interrupted error divergence', async (t) => {
  // 1. ACP-confirmed cancel with aligned partial export keeps history without rotating.
  const f1 = await fixture(t)
  writeTranscript(f1.directory, seedSteps)
  await f1.node.peer.call('session.items', { session_id: SESSION })
  const seedRot1 = f1.rotations().length
  await f1.node.peer.call('session.send', { session_id: SESSION, text: 'Long answer', client_msg_id: 'msg-int-1' })
  await until('prompt 1 started', () => f1.calls().some((c) => c.method === 'session/prompt'))
  f1.update({ sessionUpdate: 'agent_thought_chunk', content: { type: 'text', text: 'Drafting reply' } })
  f1.update({ sessionUpdate: 'agent_message_chunk', content: { type: 'text', text: 'Partial text' } })
  await until('partial text streaming', () => f1.node.last('session.delta')?.text === 'Partial text')
  const stop1 = f1.node.peer.call('session.interrupt', { session_id: SESSION })
  await until('cancel received', () => f1.calls().some((c) => c.method === 'session/cancel'))
  f1.update({ end: true, stopReason: 'cancelled' })
  const stopRes1 = await stop1
  assert.equal(stopRes1?.settled, true)
  const live1 = await until('partial reply settled live', async () => {
    const page = await f1.node.peer.call('session.items', { session_id: SESSION })
    return page.items.some((item) => item.text === 'Partial text') ? page : null
  })
  const liveUser1 = live1.items.find((item) => item.text === 'Long answer')
  const liveThought1 = live1.items.find((item) => item.text === 'Drafting reply')
  const liveReply1 = live1.items.find((item) => item.text === 'Partial text')
  assert.equal(liveThought1.seq, liveReply1.seq)
  const batches1 = f1.node.all('session.items').length
  writeTranscript(f1.directory, [
    ...seedSteps,
    userStep(2, 'Long answer', wholeSecondLater(liveUser1.ts)),
    replyStep(3, 'Partial text', wholeSecondLater(liveReply1.ts), { thinking: 'Drafting reply' }),
  ])
  await until('aligned interrupted export handed off cleanly', () => f1.node.all('session.items').slice(batches1)
    .find((batch) => batch.history === live1.history && batch.update === true && batch.items?.some((item) => item.id === liveReply1.id)))
  assert.deepEqual(f1.rotations().slice(seedRot1), [])

  // 2. ACP-confirmed cancel where export replaces partial reply with a real interrupted ERROR_MESSAGE rotates.
  const f2 = await fixture(t)
  writeTranscript(f2.directory, seedSteps)
  await f2.node.peer.call('session.items', { session_id: SESSION })
  const seedRot2 = f2.rotations().length
  await f2.node.peer.call('session.send', { session_id: SESSION, text: 'Long answer 2', client_msg_id: 'msg-int-2' })
  await until('prompt 2 started', () => f2.calls().some((c) => c.method === 'session/prompt'))
  f2.update({ sessionUpdate: 'agent_thought_chunk', content: { type: 'text', text: 'Drafting reply 2' } })
  f2.update({ sessionUpdate: 'agent_message_chunk', content: { type: 'text', text: 'Partial text 2' } })
  await until('partial text 2 streaming', () => f2.node.last('session.delta')?.text === 'Partial text 2')
  const stop2 = f2.node.peer.call('session.interrupt', { session_id: SESSION })
  await until('cancel 2 received', () => f2.calls().some((c) => c.method === 'session/cancel'))
  f2.update({ end: true, stopReason: 'cancelled' })
  const stopRes2 = await stop2
  assert.equal(stopRes2?.settled, true)
  const live2 = await until('partial reply 2 settled live', async () => {
    const page = await f2.node.peer.call('session.items', { session_id: SESSION })
    return page.items.some((item) => item.text === 'Partial text 2') ? page : null
  })
  const liveUser2 = live2.items.find((item) => item.text === 'Long answer 2')
  writeTranscript(f2.directory, [
    ...seedSteps,
    userStep(2, 'Long answer 2', wholeSecondLater(liveUser2.ts)),
    { step_index: 3, source: 'MODEL', type: 'ERROR_MESSAGE', status: 'DONE', created_at: wholeSecondLater(live2.items.at(-1).ts), error: 'The stream was interrupted.' },
  ])
  const page2 = await until('divergent interrupted export rotates history', async () => {
    const page = await f2.node.peer.call('session.items', { session_id: SESSION })
    return page.history !== live2.history && page.committed_to_seq === undefined ? page : null
  })
  assert.equal(f2.rotations().slice(seedRot2).length, 1)
  assert.equal(page2.items.some((item) => item.kind === 'notice' && item.text === '已中断'), true)

  // 3. ACP-confirmed cancel without partial text attaches the interrupted prompt notice and rotates if thinking is dropped.
  const f3 = await fixture(t)
  writeTranscript(f3.directory, seedSteps)
  await f3.node.peer.call('session.items', { session_id: SESSION })
  const seedRot3 = f3.rotations().length
  await f3.node.peer.call('session.send', { session_id: SESSION, text: 'Cancel during thought', client_msg_id: 'msg-int-3' })
  await until('prompt 3 started', () => f3.calls().some((c) => c.method === 'session/prompt'))
  f3.update({ sessionUpdate: 'agent_thought_chunk', content: { type: 'text', text: 'Only thought so far' } })
  await until('thought 3 visible live', async () => {
    const page = await f3.node.peer.call('session.items', { session_id: SESSION })
    return page.items.some((item) => item.kind === 'thinking' && item.text === 'Only thought so far')
  })
  const stop3 = f3.node.peer.call('session.interrupt', { session_id: SESSION })
  await until('cancel 3 received', () => f3.calls().some((c) => c.method === 'session/cancel'))
  f3.update({ end: true, stopReason: 'cancelled' })
  assert.equal((await stop3)?.settled, true)
  const live3 = await until('cancelled notice attached live', async () => {
    const page = await f3.node.peer.call('session.items', { session_id: SESSION })
    return page.items.some((item) => item.kind === 'notice' && item.text === '已中断') ? page : null
  })
  const liveUser3 = live3.items.find((item) => item.text === 'Cancel during thought')
  writeTranscript(f3.directory, [
    ...seedSteps,
    userStep(2, 'Cancel during thought', wholeSecondLater(liveUser3.ts)),
    { step_index: 3, source: 'MODEL', type: 'ERROR_MESSAGE', status: 'DONE', created_at: wholeSecondLater(live3.items.at(-1).ts), error: 'The stream was interrupted.' },
  ])
  const page3 = await until('dropped thinking on interrupted export rotates cleanly', async () => {
    const page = await f3.node.peer.call('session.items', { session_id: SESSION })
    return page.history !== live3.history && page.committed_to_seq === undefined ? page : null
  })
  assert.equal(f3.rotations().slice(seedRot3).length, 1)
  assert.equal(page3.items.filter((item) => item.kind === 'notice' && item.text === '已中断').length, 1)
})

test('autonomous wake aligns wake notice seq on equivalent export (zero rotations) and still rotates on real divergence', async (t) => {
  async function startWarmedWake(tctx, sysContent, exportExtra) {
    const f = await fixture(tctx)
    writeTranscript(f.directory, seedSteps)
    await f.node.peer.call('session.items', { session_id: SESSION })

    await f.node.peer.call('session.send', { session_id: SESSION, text: 'Warm worker' })
    await until('warm prompt started', () => f.calls().some((c) => c.method === 'session/prompt'))
    f.update({ sessionUpdate: 'agent_message_chunk', content: { type: 'text', text: 'Warm reply' } })
    f.update({ end: true })
    const warmed = await until('warm turn visible', async () => {
      const page = await f.node.peer.call('session.items', { session_id: SESSION })
      return page.items.some((item) => item.text === 'Warm reply') ? page : null
    })
    const warmUser = warmed.items.find((item) => item.text === 'Warm worker')
    const warmReply = warmed.items.find((item) => item.text === 'Warm reply')
    const warmSteps = [
      ...seedSteps,
      userStep(2, 'Warm worker', wholeSecondLater(warmUser.ts)),
      replyStep(3, 'Warm reply', wholeSecondLater(warmReply.ts)),
    ]
    writeTranscript(f.directory, warmSteps)
    await until('warm turn settled', async () => {
      const page = await f.node.peer.call('session.items', { session_id: SESSION })
      return page.committed_to_seq === undefined && page.to_seq === 4 ? page : null
    })

    // Emit autonomous wake with thinking + tool_call + result + reply.
    f.update({ sessionUpdate: 'agent_thought_chunk', content: { type: 'text', text: 'Background task finished' } })
    f.update({ sessionUpdate: 'tool_call', toolCallId: 'wake-tc1', title: 'view_file', rawInput: { AbsolutePath: '/tmp/wake' } })
    f.update({ sessionUpdate: 'tool_call_update', toolCallId: 'wake-tc1', status: 'completed', rawOutput: 'wake data' })
    f.update({ sessionUpdate: 'agent_message_chunk', content: { type: 'text', text: 'Wake summary' } })
    const wakeLive = await until('autonomous wake steps visible live', async () => {
      const page = await f.node.peer.call('session.items', { session_id: SESSION })
      return page.items.some((item) => item.kind === 'tool_result' && item.text === 'wake data') ? page : null
    })
    const wakeNotice = wakeLive.items.find((item) => item.wake === true)
    const wakeThought = wakeLive.items.find((item) => item.kind === 'thinking' && item.text === 'Background task finished')
    const wakeUse = wakeLive.items.find((item) => item.kind === 'tool_use')
    const wakeResult = wakeLive.items.find((item) => item.kind === 'tool_result' && item.text === 'wake data')
    assert.ok(wakeNotice && wakeThought && wakeUse && wakeResult)
    assert.equal(wakeNotice.seq, wakeUse.seq, 'live wake notice seq matches the resumed model step')
    assert.equal(wakeThought.seq, wakeUse.seq, 'autonomous wake merges thinking and tool_use into one step')
    assert.equal(wakeResult.seq, wakeUse.seq + 1)

    const wakeRotBefore = f.rotations().length
    const batchCount = f.node.all('session.items').length
    const exported = [
      ...warmSteps,
      { step_index: 4, source: 'SYSTEM', type: 'SYSTEM_MESSAGE', status: 'DONE', created_at: wholeSecondLater(wakeNotice.ts), content: sysContent },
      ...exportExtra({ wakeUse, wakeResult }),
    ]
    writeTranscript(f.directory, exported)
    const db = new DatabaseSync(join(f.directory, 'config', 'conversation_summaries.db'))
    db.exec('CREATE TABLE IF NOT EXISTS conversation_summaries (conversation_id TEXT PRIMARY KEY, status TEXT, not_fully_idle INTEGER, killed INTEGER, step_count INTEGER, title TEXT, workspace_uris TEXT, last_modified_time TEXT)')
    db.prepare('INSERT OR REPLACE INTO conversation_summaries VALUES (?, ?, 0, 0, ?, ?, ?, ?)')
      .run(RAW, 'CASCADE_RUN_STATUS_IDLE', exported.length, 'Wake Test', '[]', wholeSecondLater(wakeResult.ts))
    tctx.after(() => db.close())
    return { f, wakeLive, wakeNotice, wakeThought, wakeUse, wakeResult, wakeRotBefore, batchCount }
  }

  // 1. Equivalent wake with real SYSTEM_MESSAGE task notice hands off with zero rotations and delivers the task notice.
  const aligned = await startWarmedWake(
    t,
    '<SYSTEM_MESSAGE>\n[Message] timestamp=2026-01-01T00:00:05Z sender=agy/task-1 content=Task id "agy/task-1" finished with result:\nok\n</SYSTEM_MESSAGE>',
    ({ wakeUse, wakeResult }) => [
      toolStep(5, wholeSecondLater(wakeUse.ts), [viewFile('/tmp/wake')], { thinking: 'Background task finished' }),
      resultStep(6, 'wake data', wholeSecondLater(wakeResult.ts)),
      replyStep(7, 'Wake summary', wholeSecondLater(wakeResult.ts)),
    ],
  )
  const wakeSettled = await until('equivalent wake retired without rotation', async () => {
    const page = await aligned.f.node.peer.call('session.items', { session_id: SESSION })
    return page.committed_to_seq === undefined && page.items.some((item) => item.text === 'Wake summary') ? page : null
  })
  assert.equal(wakeSettled.history, aligned.wakeLive.history)
  assert.deepEqual(aligned.f.rotations().slice(aligned.wakeRotBefore), [])
  assert.equal(wakeSettled.items.find((item) => item.wake === true)?.id, aligned.wakeNotice.id)
  assert.equal(wakeSettled.items.find((item) => item.wake === true)?.seq, aligned.wakeNotice.seq)
  assert.equal(wakeSettled.items.find((item) => item.id === aligned.wakeUse.id)?.kind, 'tool_use')
  assert.equal(wakeSettled.items.some((item) => item.kind === 'notice' && item.task?.title === 'task-1'), true)

  // 2. Real wake-step divergence (export drops the thinking block from step 5) still rotates history once.
  const diverged = await startWarmedWake(
    t,
    'Background job completed.',
    ({ wakeUse, wakeResult }) => [
      toolStep(5, wholeSecondLater(wakeUse.ts), [viewFile('/tmp/wake')]),
      resultStep(6, 'wake data', wholeSecondLater(wakeResult.ts)),
      replyStep(7, 'Wake summary', wholeSecondLater(wakeResult.ts)),
    ],
  )
  const divSettled = await until('divergent wake rotated history', async () => {
    const page = await diverged.f.node.peer.call('session.items', { session_id: SESSION })
    return page.committed_to_seq === undefined && page.history !== diverged.wakeLive.history ? page : null
  })
  assert.equal(diverged.f.rotations().slice(diverged.wakeRotBefore).length, 1)
  assert.match(diverged.f.rotations().slice(diverged.wakeRotBefore)[0], /field=kind kinds=thinking\/tool_use/)
  assert.equal(divSettled.items.filter((item) => item.kind === 'tool_use').length, 1)
})

test('pending unexported overlay does not mask rewritten text, branch rewrites, or tail truncation after settle deadline', async (t) => {
  async function settlePending(tctx, promptText, liveText) {
    const f = await fixture(tctx, { exportSettleTimeoutMs: 120, exportPollMs: 20, watchPollMs: 20 })
    writeTranscript(f.directory, seedSteps)
    await f.node.peer.call('session.items', { session_id: SESSION })
    const seedRotations = f.rotations().length
    await f.node.peer.call('session.send', { session_id: SESSION, text: promptText, client_msg_id: `msg-${promptText}` })
    await until('prompt started', () => f.calls().some((c) => c.method === 'session/prompt'))
    f.update({ sessionUpdate: 'agent_message_chunk', content: { type: 'text', text: liveText } })
    f.update({ end: true })
    const live = await until('live reply settled pending export', async () => {
      const page = await f.node.peer.call('session.items', { session_id: SESSION })
      return page.committed_to_seq === 2 && page.items.some((item) => item.text === liveText) ? page : null
    })
    const liveUser = live.items.find((item) => item.text === promptText)
    const liveReply = live.items.find((item) => item.text === liveText)
    return { f, live, liveUser, liveReply, seedRotations }
  }

  // 1. Exported reply rewritten to different text rotates once the settle deadline elapses.
  const c1 = await settlePending(t, 'Rewrite check', 'Original live answer')
  writeTranscript(c1.f.directory, [
    ...seedSteps,
    userStep(2, 'Rewrite check', wholeSecondLater(c1.liveUser.ts)),
    replyStep(3, 'Different exported answer', wholeSecondLater(c1.liveReply.ts)),
  ])
  const p1 = await until('rewritten text releases pending and rotates', async () => {
    const page = await c1.f.node.peer.call('session.items', { session_id: SESSION })
    return page.committed_to_seq === undefined && page.history !== c1.live.history ? page : null
  })
  assert.equal(p1.items.find((item) => item.role === 'assistant' && item.seq === 4)?.text, 'Different exported answer')
  assert.equal(c1.f.rotations().slice(c1.seedRotations).length, 1)
  assert.match(c1.f.rotations().slice(c1.seedRotations)[0], /reason=projected-handoff-divergence field=text/)

  // 2. Branch rewrite with different text releases pending and rotates immediately.
  const c2 = await settlePending(t, 'Branch check', 'Original live branch answer')
  writeTranscript(c2.f.directory, [
    ...seedSteps,
    userStep(2, 'Branch check', wholeSecondLater(c2.liveUser.ts)),
    replyStep(3, 'First branch text', wholeSecondLater(c2.liveReply.ts)),
    replyStep(3, 'Branched replacement text', wholeSecondLater(c2.liveReply.ts)),
  ])
  const p2 = await until('branch rewrite releases pending and rotates', async () => {
    const page = await c2.f.node.peer.call('session.items', { session_id: SESSION })
    return page.committed_to_seq === undefined && page.history !== c2.live.history ? page : null
  })
  assert.equal(p2.items.find((item) => item.role === 'assistant' && item.seq === 4)?.text, 'Branched replacement text')
  assert.equal(c2.f.rotations().slice(c2.seedRotations).length, 1)

  // 3. Export truncated to USER_INPUT (missing reply) releases pending after settle deadline and rotates.
  const c3 = await settlePending(t, 'Truncated tail check', 'Missing exported answer')
  writeTranscript(c3.f.directory, [
    ...seedSteps,
    userStep(2, 'Truncated tail check', wholeSecondLater(c3.liveUser.ts)),
  ])
  const p3 = await until('truncated tail releases pending and rotates', async () => {
    const page = await c3.f.node.peer.call('session.items', { session_id: SESSION })
    return page.committed_to_seq === undefined && page.history !== c3.live.history ? page : null
  })
  assert.equal(p3.items.some((item) => item.text === 'Missing exported answer'), false)
  assert.equal(p3.items.at(-1)?.text, 'Truncated tail check')
  assert.equal(c3.f.rotations().slice(c3.seedRotations).length, 1)
  assert.match(c3.f.rotations().slice(c3.seedRotations)[0], /reason=projected-handoff-divergence field=id/)

  // 4. Transcript file truncated back to an earlier prefix (structural rewrite) releases pending immediately and rotates.
  const c4 = await settlePending(t, 'Prefix truncate check', 'Live reply before rewind')
  writeTranscript(c4.f.directory, [seedSteps[0]])
  const p4 = await until('prefix truncation releases pending and rotates', async () => {
    const page = await c4.f.node.peer.call('session.items', { session_id: SESSION })
    return page.committed_to_seq === undefined && page.history !== c4.live.history ? page : null
  })
  assert.deepEqual(p4.items.map((item) => item.text), ['Seed'])
  assert.equal(c4.f.rotations().slice(c4.seedRotations).length, 1)
})

test('checkpoint-served pages and session.item preserve adopted handoff IDs from disk slice and cached baseSteps', async (t) => {
  const { clearPagingBrain, getCheckpointIndex, hasCachedItems, hasCachedTranscript, readTranscriptAsync, releaseColdTranscriptCaches } = await import('../lib/map.js')
  const f = await fixture(t)
  const { directory, node, calls, update, rotations } = f
  const agyDir = join(directory, 'config')
  const brainDir = join(agyDir, 'brain', RAW)
  const tFile = transcriptPath(directory)

  // Seed 512 unbranched steps so the next live turn crosses CHECKPOINT_STEP_STRIDE (512) into block 1.
  const baseMs = Date.parse('2026-01-01T00:00:00Z')
  const priorSteps = Array.from({ length: 512 }, (_, i) => {
    const iso = new Date(baseMs + i * 1000).toISOString()
    return i % 2 === 0 ? userStep(i, `Seed prompt ${i}`, iso) : replyStep(i, `Seed reply ${i}`, iso)
  })
  writeTranscript(directory, priorSteps)
  const seeded = await node.peer.call('session.items', { session_id: SESSION })
  const seedRotations = rotations().length

  // Run live turn at steps 512..513 and graduate with whole-second shifted CLI timestamps.
  await node.peer.call('session.send', { session_id: SESSION, text: 'Checkpoint prompt', client_msg_id: 'msg-cp-handoff' })
  await until('prompt started', () => calls().some((r) => r.method === 'session/prompt'))
  update({ sessionUpdate: 'agent_message_chunk', content: { type: 'text', text: 'Checkpoint reply' } })
  update({ end: true })
  const live = await until('live reply visible', async () => {
    const candidate = await node.peer.call('session.items', { session_id: SESSION })
    return candidate.items.some((item) => item.text === 'Checkpoint reply') ? candidate : null
  })
  const liveUser = live.items.find((item) => item.text === 'Checkpoint prompt')
  const liveReply = live.items.find((item) => item.text === 'Checkpoint reply')
  assert.ok(liveUser && liveReply)

  const shiftWholeSec = (iso, deltaSec = 0) => new Date((Math.floor(Date.parse(iso) / 1000) + deltaSec) * 1000).toISOString()
  writeTranscript(directory, [
    ...priorSteps,
    userStep(512, 'Checkpoint prompt', shiftWholeSec(liveUser.ts, 1)),
    replyStep(513, 'Checkpoint reply', shiftWholeSec(liveReply.ts, 2)),
  ])
  await until('handoff adopted live IDs', async () => {
    const candidate = await node.peer.call('session.items', { session_id: SESSION })
    return candidate.history === live.history && candidate.items.some((item) => item.id === liveReply.id) ? candidate : null
  })
  assert.deepEqual(rotations().slice(seedRotations), [])
  await f.runtime.stop()
  clearPagingBrain()
  releaseColdTranscriptCaches(brainDir, 0)
  await delay(1100)

  // Seed conversation_summaries.db and clear in-memory caches so a fresh runtime seeds cpIndex on first load.
  const db = new DatabaseSync(join(agyDir, 'conversation_summaries.db'))
  db.exec('CREATE TABLE conversation_summaries (conversation_id TEXT PRIMARY KEY, status TEXT, not_fully_idle INTEGER, killed INTEGER, step_count INTEGER, title TEXT, workspace_uris TEXT, last_modified_time TEXT)')
  db.prepare('INSERT INTO conversation_summaries VALUES (?, ?, 0, 0, ?, ?, ?, ?)')
    .run(RAW, 'CASCADE_RUN_STATUS_IDLE', 514, 'Checkpoint Handoff', '[]', '2026-01-01T00:10:00Z')
  t.after(() => db.close())

  const node2 = await startFakeNode(t)
  const runtime2 = createAgyRuntime({
    agyBin: join(directory, 'missing-agy'),
    agyDir,
    home: directory,
    socketPath: node2.path,
    refreshMs: 0,
    maxSessions: 0,
    log: () => {},
  })
  t.after(() => runtime2.stop())
  runtime2.start()
  await node2.ready
  await until('restarted session listed', () => node2.last('runtime.sessions')?.sessions.some((row) => row.session_id === SESSION))

  const initial = await node2.peer.call('session.items', { session_id: SESSION, turns: 1 })
  assert.equal(initial.history, live.history)
  const cpIdx = getCheckpointIndex(tFile)
  assert.ok(cpIdx && cpIdx.blocks.length >= 2, `expected >= 2 checkpoint blocks, got ${cpIdx?.blocks?.length}`)

  // 1) Evict transcriptCache + itemsCache so checkpoint queries read raw JSONL slice from disk.
  clearPagingBrain()
  releaseColdTranscriptCaches(brainDir, 0)
  assert.equal(hasCachedTranscript(tFile), false)

  const checkCheckpointQueries = async (label) => {
    const ranged = await node2.peer.call('session.items', { session_id: SESSION, from_seq: 450, through_seq: 514 })
    assert.equal(ranged.history, live.history, `${label}: from_seq/through_seq history`)
    assert.equal(ranged.items.find((item) => item.id === liveUser.id)?.text, 'Checkpoint prompt', `${label}: through_seq user ID`)
    assert.equal(ranged.items.find((item) => item.id === liveReply.id)?.text, 'Checkpoint reply', `${label}: through_seq reply ID`)

    const item = await node2.peer.call('session.item', { session_id: SESSION, item_id: liveReply.id })
    assert.equal(item?.id, liveReply.id, `${label}: session.item adopted ID`)
    assert.equal(item?.text, 'Checkpoint reply', `${label}: session.item text`)
  }
  await checkCheckpointQueries('cold disk slice')
  assert.equal(hasCachedTranscript(tFile), false, 'cold disk slice checkpoint queries must not fall back to full loadItemsSnapshot')

  // 2) Warm only transcriptCache (baseSteps without wake/handoff adoption) while fullCacheKey remains uncached.
  await readTranscriptAsync(brainDir, true)
  assert.equal(hasCachedTranscript(tFile), true)
  await checkCheckpointQueries('cached baseSteps')
  const fullCacheKey = `${brainDir}|0|1|${live.history}|m1`
  assert.equal(hasCachedItems(fullCacheKey), false, 'cached baseSteps checkpoint queries must not fall back to loadItemsSnapshot')
})
