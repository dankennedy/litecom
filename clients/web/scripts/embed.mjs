// Copies the built client into internal/webui/dist, where litecomd embeds it. The .gitkeep stays
// so the Go build works without Node.
import { cpSync, readdirSync, rmSync } from 'node:fs'

const target = '../../internal/webui/dist'
for (const name of readdirSync(target)) {
  if (name !== '.gitkeep') rmSync(`${target}/${name}`, { recursive: true, force: true })
}
cpSync('dist', target, { recursive: true })
console.log(`copied dist to ${target}`)
