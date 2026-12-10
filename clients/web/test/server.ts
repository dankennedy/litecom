// Vitest global setup: builds litecomd from this repository, starts it on a free port with a
// temporary data directory, and creates two users. Core tests run against this real server.
import { execFileSync, spawn } from 'node:child_process'
import { mkdtempSync, rmSync } from 'node:fs'
import { createServer } from 'node:net'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { createInterface } from 'node:readline'
import type { TestProject } from 'vitest/node'

function freePort(): Promise<number> {
  return new Promise((ok, fail) => {
    const s = createServer()
    s.listen(0, '127.0.0.1', () => {
      const port = (s.address() as { port: number }).port
      s.close(() => ok(port))
    })
    s.on('error', fail)
  })
}

async function post<T>(url: string, body: unknown, token?: string): Promise<T> {
  const res = await fetch(url, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json', ...(token ? { Authorization: `Bearer ${token}` } : {}) },
    body: JSON.stringify(body),
  })
  if (!res.ok) throw new Error(`${url}: ${res.status} ${await res.text()}`)
  return (await res.json()) as T
}

type Auth = { sessionToken: string }

export default async function setup(project: TestProject) {
  const dir = mkdtempSync(join(tmpdir(), 'litecom-web-'))
  const bin = join(dir, process.platform === 'win32' ? 'litecomd.exe' : 'litecomd')
  execFileSync('go', ['build', '-o', bin, './cmd/litecomd'], { cwd: resolve(__dirname, '../../..'), stdio: 'inherit' })
  const port = await freePort()
  const proc = spawn(bin, [], { stdio: ['ignore', 'pipe', 'inherit'], env: { ...process.env, LITECOM_ADDR: `127.0.0.1:${port}`, LITECOM_DATA_DIR: join(dir, 'data') } })
  const setupToken = await new Promise<string>((ok, fail) => {
    const timer = setTimeout(() => fail(new Error('litecomd did not log a setup token')), 15_000)
    const lines = createInterface({ input: proc.stdout })
    lines.on('line', (line) => {
      const m = /"setup_token":"([^"]+)"/.exec(line)
      if (m) {
        clearTimeout(timer)
        lines.close()
        proc.stdout.resume() // keep draining so the server never blocks on a full pipe
        ok(m[1])
      }
    })
    proc.once('exit', (code) => {
      clearTimeout(timer)
      fail(new Error(`litecomd exited with ${code}`))
    })
  })
  const httpURL = `http://127.0.0.1:${port}`
  // The setup token is logged before the listener opens, so wait until the server answers.
  for (let i = 0; ; i++) {
    const up = await fetch(`${httpURL}/healthz`).then((r) => r.ok, () => false)
    if (up) break
    if (i >= 150) throw new Error('litecomd did not start listening')
    await new Promise((r) => setTimeout(r, 100))
  }
  const root = await post<Auth>(`${httpURL}/v1/auth/setup`, { setupToken, username: 'root', password: 'long enough' })
  const invite = await post<{ inviteToken: string }>(`${httpURL}/v1/invites`, { email: 'bob@example.com' }, root.sessionToken)
  const bob = await post<Auth>(`${httpURL}/v1/auth/register`, { inviteToken: invite.inviteToken, username: 'bob', password: 'long enough' })

  project.provide('httpURL', httpURL)
  project.provide('wsURL', `ws://127.0.0.1:${port}/v1/ws`)
  project.provide('tokens', { root: root.sessionToken, bob: bob.sessionToken })
  return async () => {
    // Windows keeps the database files locked until the process has really exited.
    await new Promise<void>((ok) => {
      if (proc.exitCode !== null) return ok()
      proc.once('exit', () => ok())
      proc.kill()
    })
    rmSync(dir, { recursive: true, force: true, maxRetries: 10, retryDelay: 200 })
  }
}
