// Fails when the built client's gzipped JavaScript and CSS exceed the budget: litecom must load
// on slow links (plan 001).
import { readdirSync, readFileSync } from 'node:fs'
import { gzipSync } from 'node:zlib'

const budgetKiB = 150
let total = 0
for (const name of readdirSync('dist/assets')) {
  if (!/\.(js|css)$/.test(name)) continue
  const size = gzipSync(readFileSync(`dist/assets/${name}`)).length
  total += size
  console.log(`${name}: ${(size / 1024).toFixed(1)} KiB gzipped`)
}
console.log(`total: ${(total / 1024).toFixed(1)} KiB of ${budgetKiB} KiB`)
if (total > budgetKiB * 1024) process.exit(1)
