import path from 'node:path'

// Use only the explicit local Compose bindings for a dedicated M18 database.
// The seed and measured API also verify the effective pgx and server identities.
export function loadDatabaseEnv(source, database) {
  if (!['development','test'].includes(source.APP_ENV) || !/^m18_load_[a-z0-9_]{1,40}$/.test(database ?? '')) {
    throw new Error('A named disposable M18 database and development/test are required')
  }
  const env = {...source}
  let endpoint
  const roles = {DATABASE_URL:'framework_app', MIGRATION_DATABASE_URL:'framework_migrator', WORKER_DATABASE_URL:'framework_worker', DISPATCHER_DATABASE_URL:'framework_dispatcher'}
  for (const [key, role] of Object.entries(roles)) {
    // URL parsing errors can echo the input, including the password.
    let binding
    try { binding = new URL(source[key]) } catch { throw new Error('Invalid local M18 database binding') }
    if (binding.protocol !== 'postgres:' || binding.username !== role || !binding.password ||
        !['127.0.0.1','[::1]'].includes(binding.hostname) || !binding.port ||
        binding.search !== '?sslmode=disable' || binding.hash || (endpoint && binding.host !== endpoint)) {
      throw new Error('M18 database bindings must share an explicit local Compose endpoint and the expected roles')
    }
    endpoint = binding.host
    binding.pathname = '/' + database
    env[key] = binding.href
  }
  // Prevent inherited libpq startup options from changing the intended role or session.
  for (const key of Object.keys(env)) if (key.startsWith('PG')) delete env[key]
  return env
}

// runtimeKindOf names the backend process that a launcher command starts, or undefined. A command is recognised by the last two
// segments of any of its arguments once dot segments, trailing slashes and a main.go are gone: cmd/<kind> is a package (./cmd/worker,
// cmd/worker/, github.com/Karthikeyan49/Framwork/cmd/worker, ./cmd/worker/main.go) and bin/<kind> is a binary (bin/api, ./bin/api,
// /abs/path/bin/api). A spelling that this does not recognise is handed the whole environment, which is why the forms a launcher
// can be given are listed in the test rather than guessed (independent review F-04). The list is a convenience, not the control: the
// API, worker and dispatcher refuse to start when an operator credential is in their environment (internal/platform/app/operator_env.go),
// so a backend started in a way that is not listed fails at start-up instead of running with the migrator's credentials (IR-07).
export function runtimeKindOf(command, args = []) {
  for (const arg of [command, ...args]) {
    const parts = path.posix.normalize(String(arg).replaceAll('\\', '/')).split('/').filter(Boolean)
    if (parts.at(-1) === 'main.go') parts.pop()
    const [dir, kind] = parts.slice(-2)
    if ((dir === 'cmd' || dir === 'bin') && ['worker', 'dispatcher', 'api'].includes(kind)) return kind
  }
  const parts = path.posix.normalize(command.replaceAll('\\', '/')).split('/')
  if (parts.at(-2) === 'bin' && parts.at(-1) === 'loadgen' && args[0] === 'serve') return 'load-api'
  return undefined
}
// Pass only runtime configuration to application children; operator credentials
// remain in the controlled migration/provisioning processes.
export function runtimeEnv(source,kind) {
  if (kind === 'load-api') {
    const env = runtimeEnv(source, 'api')
    if (source.SERVICE_TOKEN_KEY_FILE !== undefined) env.SERVICE_TOKEN_KEY_FILE = source.SERVICE_TOKEN_KEY_FILE
    return env
  }
  const shared = ['PATH','HOME','TMPDIR','LANG','LC_ALL','GOCACHE','GOMODCACHE','GOTOOLCHAIN','GOROOT','GOPATH','APP_ENV','HTTP_ADDR','LOG_LEVEL','CORS_ORIGINS','AUTH_ISSUER','AUTH_AUDIENCE','AUTH_JWKS_FILE','OTEL_EXPORTER_OTLP_ENDPOINT','DEPLOYMENT_REGION','TELEMETRY_REGION']
  const env = Object.fromEntries(shared.filter(k=>source[k]!==undefined).map(k=>[k,source[k]]))
  if(kind==='worker'){env.DATABASE_URL=source.WORKER_DATABASE_URL;env.WORKER_DATABASE_URL=source.WORKER_DATABASE_URL;env.REDIS_URL=source.EVENT_RECEIVER_REDIS_URL;env.EVENT_REDIS_URL=source.EVENT_RECEIVER_REDIS_URL;env.EVENTS_ENABLED=source.EVENTS_ENABLED;for(const key of ['TOOL_CATALOG_FILE','TOOL_SECRETS_DIR','TOOL_CA_FILE','TOOL_ALLOW_INTERNAL'])if(source[key]!==undefined)env[key]=source[key]}
  else if(kind==='dispatcher'){env.DATABASE_URL=source.DISPATCHER_DATABASE_URL;env.DISPATCHER_DATABASE_URL=source.DISPATCHER_DATABASE_URL;env.REDIS_URL=source.EVENT_SENDER_REDIS_URL;env.EVENT_REDIS_URL=source.EVENT_SENDER_REDIS_URL;env.EVENTS_ENABLED=source.EVENTS_ENABLED}
  else if(kind==='api') {env.DATABASE_URL=source.DATABASE_URL;env.REDIS_URL=source.REDIS_URL;for(const key of ['API_DB_CONCURRENCY','API_REQUESTS_PER_SECOND','API_REQUEST_BURST','API_GLOBAL_REQUESTS_PER_SECOND','API_GLOBAL_REQUEST_BURST','AUTH_CLOCK_SKEW','OIDC_CLIENT_ID','OIDC_AUTHORIZATION_URL','OIDC_TOKEN_URL','OIDC_REDIRECT_URI','OIDC_SCOPES','SIGNIN_REDIS_URL','AI_PROVIDER_FILE','TOOL_CATALOG_FILE','SHUTDOWN_TIMEOUT','HTTP_TLS_CERT_FILE','HTTP_TLS_KEY_FILE','HTTP_TLS_CLIENT_CA_FILE','HTTP_TLS_MIN_VERSION'])if(source[key]!==undefined)env[key]=source[key]}
  else {delete env.REDIS_URL; for(const k of ['VITE_API_BASE_URL','APP_ENV'])if(source[k]!==undefined)env[k]=source[k]}
  if (['api','worker','dispatcher'].includes(kind)) {
    for (const key of ['WORKFLOWS_ENABLED','HOSTED_WORKSPACES_ENABLED']) {
      if (source[key] !== undefined) env[key] = source[key]
    }
    if (source.HOSTED_WORKSPACES_ENABLED === 'true') {
      const hostedKeys = ['TOOL_ALLOW_INTERNAL']
      if (kind === 'api') hostedKeys.push('EVENTS_ENABLED','COMMAND_BATCHES_ENABLED','COMMAND_BATCH_MAX_STEPS','COMMAND_BATCH_MAX_BYTES','SERVICE_TOKEN_KEY_FILE')
      for (const key of hostedKeys) if (source[key] !== undefined) env[key] = source[key]
    }
  }
  return env
}
