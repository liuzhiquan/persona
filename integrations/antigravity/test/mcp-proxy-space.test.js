import assert from 'node:assert/strict'
import { spawn } from 'node:child_process'
import { mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { createInterface } from 'node:readline'
import test from 'node:test'
import { fileURLToPath } from 'node:url'

const proxy = fileURLToPath(new URL('../mcp-proxy.mjs', import.meta.url))
const upstream = `
import { createInterface } from 'node:readline'
const names = process.argv[2].split(',')
const space = process.argv[3] === 'space'
createInterface({ input: process.stdin }).on('line', (line) => {
  const { id } = JSON.parse(line)
  const tools = names.map((name) => ({ name, description: name, inputSchema: { type: 'object' } }))
  process.stdout.write(JSON.stringify({ jsonrpc: '2.0', id, result: { tools, ...(space ? { _meta: { 'persona/space': true } } : {}) } }) + '\\n')
})
`

async function discover(names, space = true) {
  const dir = mkdtempSync(join(tmpdir(), 'persona-space-proxy-'))
  const receipt = join(dir, 'receipt')
  const server = join(dir, 'server.mjs')
  writeFileSync(receipt, '')
  writeFileSync(server, upstream)
  const child = spawn(process.execPath, [proxy, '--receipt', receipt, process.execPath, server, names.join(','), space ? 'space' : 'plain'])
  let stderr = ''
  child.stderr.on('data', (d) => { stderr += d })
  try {
    const reply = new Promise((resolve) => createInterface({ input: child.stdout }).once('line', resolve))
    child.stdin.write(JSON.stringify({ jsonrpc: '2.0', id: 1, method: 'tools/list' }) + '\n')
    await reply
    return { status: readFileSync(receipt, 'utf8').trim().split('\n')[0], pid: child.pid, stderr }
  } finally {
    child.kill()
    rmSync(dir, { recursive: true, force: true })
  }
}

test('a healthy Space catalog without track tools confirms discovery', async () => {
  const got = await discover(['kb_search', 'kb_get', 'decisions_query'])
  assert.equal(got.status, String(got.pid))
})

test('a Space catalog missing knowledge or memory tools fails discovery loudly', async () => {
  const got = await discover(['kb_search'])
  assert.equal(got.status, 'discovery_failed')
  assert.match(got.stderr, /event=persona_mcp_unavailable runtime=agy .*missing=kb_get,decisions_query/)
})

test('a Space catalog that folds decisions_query behind the discovery pair is healthy', async () => {
  const got = await discover(['kb_search', 'kb_get', 'persona_tools_search', 'persona_tool_call'])
  assert.equal(got.status, String(got.pid))
})

test('a compact leader catalog folds every required tool behind the discovery pair', async () => {
  const got = await discover(['leader_progress', 'persona_tools_search', 'persona_tool_call'])
  assert.equal(got.status, String(got.pid))
})

test('a Space catalog with a missing tool and no discovery pair fails even with a track tool', async () => {
  const got = await discover(['space_state_update', 'kb_search', 'kb_get'])
  assert.equal(got.status, 'discovery_failed')
})

test('a catalog the node did not mark as a Space is never checked', async () => {
  const got = await discover(['task_list'], false)
  assert.equal(got.status, String(got.pid))
})
