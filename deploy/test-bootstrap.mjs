// Usage: node deploy/test-bootstrap.mjs <local candidate image> [pre-256 image] [pre-verifier image]
// Requires local images. No exposed ports, host mounts or production credentials.
import { spawnSync } from 'node:child_process'
import { randomBytes } from 'node:crypto'
import { strict as assert } from 'node:assert'
import { mkdtempSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { setTimeout as delay } from 'node:timers/promises'

const [candidate, legacy, previous] = process.argv.slice(2)
assert(candidate, 'Specify the local candidate image')
const postgres = process.env.TEST_POSTGRES_IMAGE || 'postgres:18-alpine'
const redis = process.env.TEST_REDIS_IMAGE || 'redis:8-alpine'
const random = () => randomBytes(32).toString('hex')
const prefix = 'sub2api-test-' + random().slice(0, 12)
const pg = prefix + '-pg'
const cache = prefix + '-redis'
const app = prefix + '-app'
const admin = { email: 'bootstrap@example.test', password: 'Test!' + random().slice(0, 28) }
const password = random()
const volumes = new Set()
const containers = new Set()

function run(args, { env, input, check = true } = {}) {
  const r = spawnSync('docker', args, {
    env: { ...process.env, ...env }, encoding: 'utf8', timeout: 90000, input, maxBuffer: 32 * 1024 * 1024
  })
  if (check && r.status !== 0) {
    throw new Error('docker ' + args[0] + ' failed: ' + (r.stderr || r.stdout || r.error || r.status))
  }
  return r
}

function start(name, image, env, extra = []) {
  const vars = Object.keys(env).flatMap(k => ['-e', k])
  run(['run', '-d', '--pull=never', '--network', prefix, '--name', name, ...vars, ...extra, image], { env })
  containers.add(name)
}

function stopApp() {
  if (!containers.has(app)) return
  run(['stop', '-t', '5', app])
  run(['rm', '-v', app])
  containers.delete(app)
}

async function until(fn, label) {
  const deadline = Date.now() + 120000
  while (!fn()) {
    if (Date.now() >= deadline) throw new Error('Timed out waiting for ' + label)
    await delay(500)
  }
}

function sql(db, input) {
  return run(['exec', '-i', pg, 'psql', '-XAtq', '-v', 'ON_ERROR_STOP=1', '-U', 'postgres', '-d', db], { input }).stdout.trim()
}

async function boot(image, db, volume, env = {}, rejectKey = false) {
  const data = prefix + '-' + volume
  if (!volumes.has(data)) {
    run(['volume', 'create', data])
    volumes.add(data)
  }
  start(app, image, {
    AUTO_SETUP: 'true', ADMIN_EMAIL: admin.email, ADMIN_PASSWORD: admin.password,
    DATABASE_HOST: pg, DATABASE_USER: 'postgres', DATABASE_PASSWORD: password,
    DATABASE_DBNAME: db, REDIS_HOST: cache, SERVER_PORT: '8080', ...env
  }, ['-v', data + ':/app/data'])
  await until(() => {
    const state = run(['inspect', '-f', '{{.State.Status}}', app]).stdout.trim()
    if (state === 'exited') {
      const { stdout, stderr } = run(['logs', app])
      if (rejectKey && (stdout + stderr).includes('restore the original TOTP_ENCRYPTION_KEY')) return true
      const problem = (stdout + stderr).split('\n').filter(line => /fatal|failed to|error initializing/i.test(line))
      throw new Error('Unexpected application exit: ' + problem.slice(-2).join('\n')
        .replaceAll(admin.password, '[redacted]').replaceAll(password, '[redacted]'))
    }
    const ready = run(['exec', app, 'wget', '-q', '-T', '2', '-O', '/dev/null', 'http://127.0.0.1:8080/health'], {check: false}).status === 0
    if (ready && rejectKey) throw new Error('Unexpected startup with a missing or mismatched key')
    return ready
  }, 'application ' + db)
}

function importNode(expected) {
  const response = run(['exec', app, 'wget', '-T', '10', '-qO-', '--header=Content-Type: application/json',
    '--post-data=' + JSON.stringify(admin), 'http://127.0.0.1:8080/api/v1/auth/login'])
  assert(JSON.parse(response.stdout).data?.access_token, 'Admin login failed')
  run(['cp', binary, app + ':/tmp/bootstrap-test'])
  run(['exec', '-e', 'BOOTSTRAP_TEST_EXPECT=' + expected, app, '/tmp/bootstrap-test',
    '-test.run=^TestBootstrapXrayRoundTrip$', '-test.timeout=30s'])
}

function checkSchema(db) {
  assert.equal(sql(db, "SELECT count(*) FROM schema_migrations WHERE filename ~ '^25[6789]_'"), '4')
  assert.equal(sql(db, "SELECT count(*) FROM information_schema.columns WHERE table_name='usage_logs' AND column_name IN ('kiro_credits','kiro_credit_price') AND is_nullable='YES' AND data_type='double precision'"), '2')
  assert.equal(sql(db, "SELECT count(*) FROM security_secrets WHERE key='totp_encryption_key_sha256'"), '1')
  assert.equal(sql(db, "SELECT count(*) FROM users WHERE role='admin'"), '1')
}

for (const image of [postgres, redis, candidate, legacy, previous].filter(Boolean)) {
  run(['image', 'inspect', image])
}
const arch = run(['image', 'inspect', '-f', '{{.Architecture}}', candidate]).stdout.trim()
assert(['arm64', 'amd64'].includes(arch))
const temp = mkdtempSync(join(tmpdir(), 'sub2api-bootstrap-'))
const binary = join(temp, 'bootstrap-test')
let networkCreated = false
try {
  const build = spawnSync('go', ['test', '-mod=readonly', '-c', '-p=2', '-vet=off', '-ldflags=-s -w', '-tags=bootstraptest', '-o', binary, './internal/repository'], {
    cwd: new URL('../backend/', import.meta.url), env: {...process.env, GOOS:'linux', GOARCH:arch, CGO_ENABLED:'0'}, stdio:'inherit'
  })
  assert.equal(build.status, 0, 'compile service tests')
  run(['network', 'create', '--internal', prefix])
  networkCreated = true
  start(pg, postgres, { POSTGRES_PASSWORD: password })
  start(cache, redis, {})
  await until(() => run(['exec', pg, 'pg_isready', '-h', '127.0.0.1', '-U', 'postgres'], {check:false}).status === 0, 'PostgreSQL')
  sql('postgres', 'CREATE DATABASE fresh; CREATE DATABASE restored;')
  const seed = { KIRO_BOOTSTRAP_GROUP: 'kiro', KIRO_BOOTSTRAP_MODELS: 'claude-*,auto' }
  await boot(candidate, 'fresh', 'new', seed)
  checkSchema('fresh')
  assert.equal(sql('fresh', "SELECT count(*) FROM groups WHERE name='kiro' AND platform='anthropic' AND model_allowlist = '{\"enabled\":true,\"models\":[\"claude-*\",\"auto\"]}'::jsonb"), '1')
  assert.equal(run(['exec', app, 'stat', '-c', '%a', '/app/data/.totp-encryption.key']).stdout.trim(), '600')
  const key = run(['exec', app, 'cat', '/app/data/.totp-encryption.key']).stdout.trim()
  assert(/^[a-f0-9]{64}$/.test(key))
  importNode('created')
  stopApp()
  console.log('PASS fresh install, migrations, Kiro allowlist, admin login, encrypted node import')
  sql('fresh', "UPDATE groups SET rate_multiplier=1.5 WHERE name='kiro'")
  await boot(candidate, 'fresh', 'new', seed)
  importNode('unchanged')
  assert.equal(sql('fresh', "SELECT count(*) FROM groups WHERE name='kiro' AND rate_multiplier=1.5"), '1')
  stopApp()
  console.log('PASS restart with original volume, existing settings preserved')
  const dump = run(['exec', pg, 'pg_dump', '--no-owner', '--no-acl', '-U', 'postgres', 'fresh']).stdout
  assert(!dump.includes(key), 'Database dump contained the encryption key')
  sql('restored', dump)
  for (const env of [{}, { TOTP_ENCRYPTION_KEY: random() }]) {
    await boot(candidate, 'restored', 'restore', env, true)
    stopApp()
  }
  await boot(candidate, 'restored', 'restore', { TOTP_ENCRYPTION_KEY: key })
  checkSchema('restored')
  importNode('unchanged')
  assert.equal(sql('restored', 'SELECT count(*) FROM xray_nodes'), '1')
  stopApp()
  console.log('PASS PostgreSQL restore, rejection of missing/wrong key, recovery with original key')
  if (legacy) {
    sql('postgres', 'CREATE DATABASE legacy')
    await boot(legacy, 'legacy', 'old')
    stopApp()
    assert.equal(sql('legacy', "SELECT to_regclass('xray_nodes') IS NULL"), 't')
    sql('legacy', `
      INSERT INTO groups(id, name, platform) VALUES (9001,'legacy-kiro','kiro');
      INSERT INTO accounts(id,name,platform,type) VALUES (9002,'legacy','kiro','oauth');
      INSERT INTO account_groups(account_id,group_id) VALUES (9002,9001);
    `)
    await boot(candidate, 'legacy', 'old')
    checkSchema('legacy')
    assert.equal(sql('legacy', `SELECT a.platform,a.type,g.platform FROM accounts a
      JOIN account_groups ag ON ag.account_id=a.id JOIN groups g ON ag.group_id=g.id
      WHERE a.id=9002 AND g.id=9001`), 'anthropic|kiro|anthropic')
    assert.equal(sql('legacy', "SELECT count(*) FROM groups WHERE name='kiro'"), '0')
    stopApp()
    console.log('PASS pre-256 upgrade, Kiro account, group and relationship preserved')
  }
  if (previous) {
    sql('postgres', 'CREATE DATABASE prior')
    const configured = { TOTP_ENCRYPTION_KEY: random() }
    await boot(previous, 'prior', 'prior', configured)
    importNode('created')
    stopApp()
    await boot(candidate, 'prior', 'prior', { TOTP_ENCRYPTION_KEY: random() }, true)
    stopApp()
    await boot(candidate, 'prior', 'prior', configured)
    checkSchema('prior')
    importNode('unchanged')
    stopApp()
    console.log('PASS upgrade from existing Xray ciphertext, wrong key blocked before first pin')
  }
} finally {
  for (const name of [...containers].reverse()) run(['rm', '-fv', name], {check:false})
  for (const volume of volumes) run(['volume', 'rm', volume], {check:false})
  rmSync(temp, {recursive:true, force:true})
  if (networkCreated) run(['network', 'rm', prefix])
}
