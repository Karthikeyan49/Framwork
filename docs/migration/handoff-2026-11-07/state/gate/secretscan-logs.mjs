// secretscan-logs.mjs <env-file> <log-file>...
// Counts how often a secret VALUE of the env file occurs in each log. Prints "<count><TAB><file>" per log and
// NEVER prints a value or any matched text. Exit status 0 = no occurrence, 3 = at least one (review by hand).
// Secret values: every value whose key names a password, secret, token or key, and every URL value that carries credentials.
import fs from 'node:fs'
import { parseEnv } from 'node:util'

const [envFile, ...logs] = process.argv.slice(2)
if (!envFile || logs.length === 0) {
  console.error('usage: secretscan-logs.mjs <env-file> <log-file>...')
  process.exit(2)
}
const env = parseEnv(fs.readFileSync(envFile, 'utf8'))
const secrets = new Set()
for (const [key, value] of Object.entries(env)) {
  if (!value || value.length < 8) continue
  if (/PASSWORD|SECRET|TOKEN|KEY/i.test(key) || /^[a-z][a-z0-9+.-]*:\/\/[^/\s]*:[^/\s]*@/i.test(value)) secrets.add(value)
}
let total = 0
for (const file of logs) {
  const text = fs.readFileSync(file, 'utf8')
  let count = 0
  for (const secret of secrets) {
    let at = 0
    while ((at = text.indexOf(secret, at)) !== -1) {
      count++
      at += secret.length
    }
  }
  total += count
  console.log(`${count}\t${file}`)
}
process.exit(total > 0 ? 3 : 0)
