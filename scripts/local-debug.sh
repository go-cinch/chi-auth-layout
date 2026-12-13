#!/usr/bin/env bash
# Regenerate and run local Auth and PC demos; see ../LOCAL_DEV_WORKFLOW.md.
set -euo pipefail

usage() {
  cat <<'EOF'
Usage: local-debug.sh [options]

Regenerate demos/auth and the selected PC demo from the current local templates,
then start both services in the background.

Options (all cleanup switches default to false):
  --pc-template NAME              Select a PC template and its assigned port:
                                  vben-antd-vue3 (5666, default), tail-react (5667),
                                  art-eleplus-vue3 (5668), shadcn-react (5669).
  --stop-auth                     Stop only Auth (8081), then exit; other actions are skipped.
  --pause-endpoint 'METHOD PATH'   Return HTTP 502 for this Auth API through local Vben.
  --resume-endpoint 'METHOD PATH'  Restore forwarding for this Auth API through local Vben.
  --clean-sql[=true|false]          Replace generated SQL with the latest template SQL.
  --clean-credentials[=true|false]  Replace backend authentication credentials/key files.
  --clean-auth[=true|false]         Drop/recreate ONLY the local pg container's auth database.
  --login-animation-duration-ms MS  Override Vben's login animation duration in milliseconds.
                                    Omit to use the Vben default. Use 0 to disable the animation.
  --skip-tests                     Skip the backend generation hook's Go tests.
  --dry-run                       Print the plan without stopping or changing anything.
  -h, --help                      Show this help.

Examples:
  ./local-debug.sh
  ./local-debug.sh --pc-template art-eleplus-vue3
  ./local-debug.sh --login-animation-duration-ms 0
  ./local-debug.sh --stop-auth
  ./local-debug.sh --pause-endpoint 'GET /api/auth/action/catalog'
  ./local-debug.sh --resume-endpoint 'GET /api/auth/action/catalog'
  ./local-debug.sh --clean-sql --clean-auth
  ./local-debug.sh --clean-sql --clean-credentials --clean-auth
  ./local-debug.sh --clean-sql=true --clean-credentials=false --clean-auth=true

SQL and database cleanup are independent. Replacing SQL while retaining an old
database can cause migration errors; the script never silently resets that database.
Credential cleanup affects the backend only; Vben's store key is always preserved.
Retained MFA bindings need their original encryption key. Other backend settings
use the template defaults. Redis is not cleared. No git pull/commit/push is performed.

Endpoint controls take effect on the next request in Vben started by this script.
They match the HTTP method and path. Omit the query string from PATH.
EOF
}

fail() { printf 'Error: %s\n' "$*" >&2; exit 1; }
clean_sql=false
clean_credentials=false
clean_auth=false
login_animation_duration_ms=
pc_template=vben-antd-vue3
skip_tests=false
dry_run=false
stop_auth=false
endpoint_action=
endpoint=
while [ "$#" -gt 0 ]; do
  arg=$1
  shift
  case "$arg" in
    -h|--help) usage; exit 0 ;;
    --pc-template|--pc-template=*)
      if [[ "$arg" == *=* ]]; then
        pc_template=${arg#*=}
      else
        [ "$#" -gt 0 ] || fail "$arg requires a template name"
        pc_template=$1
        shift
      fi
      ;;
    --clean-sql) clean_sql=true ;;
    --clean-credentials) clean_credentials=true ;;
    --clean-auth) clean_auth=true ;;
    --clean-sql=*) clean_sql=${arg#*=} ;;
    --clean-credentials=*) clean_credentials=${arg#*=} ;;
    --clean-auth=*) clean_auth=${arg#*=} ;;
    --login-animation-duration-ms|--login-animation-duration-ms=*)
      if [[ "$arg" == *=* ]]; then
        login_animation_duration_ms=${arg#*=}
      else
        [ "$#" -gt 0 ] || fail "$arg requires a duration in milliseconds"
        login_animation_duration_ms=$1
        shift
      fi
      if ! [[ "$login_animation_duration_ms" =~ ^(0|[1-9][0-9]{0,9})$ ]] || \
          (( login_animation_duration_ms > 2147483647 )); then
        fail '--login-animation-duration-ms must be an integer between 0 and 2147483647'
      fi
      ;;
    --stop-auth) stop_auth=true ;;
    --pause-endpoint|--resume-endpoint)
      [ -z "$endpoint_action" ] || fail 'Specify exactly one endpoint control'
      [ "$#" -gt 0 ] || fail "$arg requires a quoted 'METHOD /api/auth/path'"
      endpoint_action=${arg#--}
      endpoint=$1
      shift
      ;;
    --skip-tests) skip_tests=true ;;
    --dry-run) dry_run=true ;;
    *) fail "Unknown argument: $arg (use --help)" ;;
  esac
done
for value in "$clean_sql" "$clean_credentials" "$clean_auth"; do
  case "$value" in true|false) ;; *) fail 'Cleanup values must be true or false' ;; esac
done

SCRIPT_DIR=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd -P)
BACKEND_TEMPLATE=$(cd "$SCRIPT_DIR/.." && pwd -P)
ROOT=$(cd "$BACKEND_TEMPLATE/.." && pwd -P)
FRONTEND_TEMPLATE="$ROOT/pc-admin-fe-layout"
AUTH_DIR="$ROOT/demos/auth"
FRONTEND_DIR="$ROOT/demos/$pc_template"
LOCAL_DEBUG_DIR="$BACKEND_TEMPLATE/.local-debug"
AUTH_FAULTS_DIR="$LOCAL_DEBUG_DIR/faults"
auth_port=8081
auth_url="http://127.0.0.1:$auth_port"
auth_start=(env "SERVICE_HTTP_ADDR=:$auth_port" ./bin/auth -c ./conf)
frontend_env="$FRONTEND_DIR/.env.development.local"
frontend_build=()
frontend_start=(env "AUTH_PROXY_TARGET=$auth_url")
case "$pc_template" in
  vben-antd-vue3)
    frontend_port=5666
    frontend_log=vben
    frontend_env="$FRONTEND_DIR/apps/web-antd/.env.development.local"
    frontend_start+=("LOCAL_DEBUG_AUTH_FAULTS_DIR=$AUTH_FAULTS_DIR" pnpm dev --port "$frontend_port" --strictPort)
    ;;
  tail-react)
    frontend_port=5667
    frontend_log=tail
    frontend_start+=(pnpm dev --port "$frontend_port" --strictPort)
    ;;
  art-eleplus-vue3)
    frontend_port=5668
    frontend_log=art
    frontend_start+=(BROWSER=none pnpm dev --port "$frontend_port" --strictPort)
    ;;
  shadcn-react)
    frontend_port=5669
    frontend_log=shadcn
    frontend_build=(env "AUTH_PROXY_TARGET=$auth_url" "NEXT_PUBLIC_APP_URL=http://localhost:$frontend_port" pnpm build)
    frontend_start+=("NEXT_PUBLIC_APP_URL=http://localhost:$frontend_port" pnpm exec next start -p "$frontend_port")
    ;;
  *) fail "Unknown PC template '$pc_template' (use --help)" ;;
esac
frontend_url="http://127.0.0.1:$frontend_port"
frontend_install=(pnpm install --frozen-lockfile)

if [ -n "$endpoint_action" ]; then
  [ "$pc_template" = vben-antd-vue3 ] || fail 'Endpoint controls are available for vben-antd-vue3 only'
  if [ "$stop_auth" = true ] || [ "$clean_sql" = true ] || [ "$clean_credentials" = true ] || \
      [ "$clean_auth" = true ] || [ "$skip_tests" = true ] || [ -n "$login_animation_duration_ms" ]; then
    fail 'Endpoint controls cannot be combined with service, cleanup or generation options'
  fi
  endpoint_pattern='^[A-Z]+ /api/auth/[^[:space:]?#]+$'
  [[ "$endpoint" =~ $endpoint_pattern ]] || fail "Expected 'METHOD /api/auth/path' without a query string"

  if [ "$dry_run" = true ]; then
    printf 'Would %s %s in the local Vben proxy.\n' "${endpoint_action%-endpoint}" "$endpoint"
    exit 0
  fi
  command -v python3 >/dev/null || fail 'Missing command: python3'
  python3 - "$AUTH_FAULTS_DIR" "$endpoint_action" "$endpoint" <<'PY'
import hashlib, pathlib, sys

directory, action, endpoint = sys.argv[1:]
directory = pathlib.Path(directory)
# One marker per rule makes each toggle atomic and leaves other rules intact.
marker = directory / hashlib.sha256(endpoint.encode()).hexdigest()
if action == 'pause-endpoint':
    directory.mkdir(mode=0o700, parents=True, exist_ok=True)
    marker.touch(mode=0o600, exist_ok=True)
    print(f'Paused {endpoint} through local Vben (HTTP 502).')
else:
    marker.unlink(missing_ok=True)
    print(f'Resumed forwarding {endpoint} through local Vben.')
PY
  exit 0
fi

owned_listener_pids() {
  local port=$1 expected_dir=$2 pid process_dir
  local pids
  pids=$(lsof -tiTCP:"$port" -sTCP:LISTEN || true)
  for pid in $pids; do
    process_dir=$(lsof -a -p "$pid" -d cwd -Fn | sed -n 's/^n//p')
    case "$process_dir" in
      "$expected_dir"|"$expected_dir"/*) ;;
      *) fail "Port $port belongs to PID $pid outside $expected_dir; left untouched" ;;
    esac
  done
  printf '%s' "$pids"
}

stop_service() {
  local port=$1 expected_dir=$2 pid attempt
  local pids
  pids=$(owned_listener_pids "$port" "$expected_dir")
  for pid in $pids; do kill -TERM "$pid"; done
  for attempt in {1..30}; do
    if ! lsof -tiTCP:"$port" -sTCP:LISTEN >/dev/null; then return; fi
    sleep 1
  done
  fail "Port $port did not stop within 30 seconds"
}


# Stop-only mode takes precedence over generation and cleanup switches.
if [ "$stop_auth" = true ]; then
  if [ "$dry_run" = true ]; then
    printf 'Stop only Auth in %s (port %s), then exit.\n' "$AUTH_DIR" "$auth_port"
    exit 0
  fi
  command -v lsof >/dev/null || fail 'Missing command: lsof'
  stop_service "$auth_port" "$AUTH_DIR"
  printf 'Auth stopped (port %s).\n' "$auth_port"
  exit 0
fi

printf 'Backend template: %s\nFrontend template: %s (%s)\n' "$BACKEND_TEMPLATE" "$FRONTEND_TEMPLATE" "$pc_template"
printf 'Replace SQL: %s | Replace backend credentials: %s | Reset auth DB: %s\n' \
  "$clean_sql" "$clean_credentials" "$clean_auth"
auth_make=(env "SCAFFOLD_SKIP_TESTS=$skip_tests" make -C "$BACKEND_TEMPLATE" local
  "HTTP_PORT=$auth_port"
  "DELETE_OLD_SQL=$clean_sql" "DELETE_OLD_CREDENTIALS=$clean_credentials"
  "LOCAL_EMAIL_UNLINK_URL=${LOCAL_EMAIL_UNLINK_URL-$frontend_url/auth/unbind-email}"
  "LOCAL_EMAIL_RECOVERY_URL=${LOCAL_EMAIL_RECOVERY_URL-$frontend_url/auth/recover-email}")
frontend_make=(make -C "$FRONTEND_TEMPLATE" local "DEMO=$pc_template" "UI=$pc_template"
  "HTTP_PORT=$frontend_port" "AUTH_PROXY_TARGET=$auth_url")
if [ -n "$login_animation_duration_ms" ]; then
  frontend_make+=("LOGIN_ANIMATION_DURATION_MS=$login_animation_duration_ms")
fi
print_command() {
  printf '%s' "$1"
  shift
  printf ' %q' "$@"
  printf '\n'
}

if [ "$dry_run" = true ]; then
  printf '1. Stop only the Auth and %s demo listeners (%s/%s).\n' "$pc_template" "$auth_port" "$frontend_port"
  print_command '2.' "${auth_make[@]}"
  print_command '3.' "${frontend_make[@]}"
  print_command "4. Install dependencies in $FRONTEND_DIR:" "${frontend_install[@]}"
  if [ "${#frontend_build[@]}" -gt 0 ]; then
    print_command "   Build $pc_template in $FRONTEND_DIR:" "${frontend_build[@]}"
  fi
  if [ "$clean_auth" = true ]; then
    printf '5. Verify loopback auth DSN; docker exec pg dropdb -U root --force --if-exists auth\n'
    printf '   docker exec pg createdb -U root auth\n'
  else
    printf '5. Keep the existing auth database.\n'
  fi
  print_command "6. Start Auth on $auth_url:" "${auth_start[@]}"
  print_command "7. Start $frontend_url:" "${frontend_start[@]}"
  printf '8. Check Auth /healthz and the selected frontend root and /api/auth/pub/opt.\n'
  exit 0
fi

for command in make scaffold go pnpm python3 lsof curl git; do
  command -v "$command" >/dev/null || fail "Missing command: $command"
done
python3 -c 'import yaml' || fail 'Install PyYAML using scripts/requirements-local.txt'
test -f "$FRONTEND_TEMPLATE/Makefile" || fail "Missing frontend template: $FRONTEND_TEMPLATE"
for repo in "$BACKEND_TEMPLATE" "$FRONTEND_TEMPLATE" "$ROOT/demos"; do
  if git -C "$repo" rev-parse --git-dir >/dev/null 2>&1; then
    test -z "$(git -C "$repo" diff --name-only --diff-filter=U)" || fail "Unmerged files in $repo"
  fi
done

# Prevent simultaneous invocations from regenerating the same demos.
LOCK_DIR="$LOCAL_DEBUG_DIR/lock"
mkdir -p "$LOCAL_DEBUG_DIR"
mkdir "$LOCK_DIR" 2>/dev/null || fail "Another run is active (lock: $LOCK_DIR)"
trap 'rmdir "$LOCK_DIR" 2>/dev/null || true' EXIT
trap 'exit 130' INT
trap 'exit 143' TERM
LOG_DIR=$(mktemp -d "${TMPDIR:-/tmp}/go-cinch-local-debug.XXXXXX")
printf 'Logs: %s\n' "$LOG_DIR"

verify_database() {
  python3 - "$AUTH_DIR/conf/database.yml" <<'PY'
import os, pathlib, sys, urllib.parse, yaml
path = pathlib.Path(sys.argv[1])
if not path.exists():
    sys.exit('Missing generated database configuration')
config = yaml.safe_load(path.read_text())['database']
dsn = os.environ.get('SERVICE_DATABASE_DSN', config['dsn'])
url = urllib.parse.urlparse(dsn)
if (url.scheme not in ('postgres', 'postgresql') or url.hostname != '127.0.0.1'
        or url.port != 5432 or url.path != '/auth' or url.username != 'root'):
    sys.exit('Refusing database reset: effective DSN must target root@127.0.0.1:5432/auth')
PY
}

if [ "$clean_auth" = true ]; then
  command -v docker >/dev/null || fail 'Missing command: docker'
  docker exec pg pg_isready -U root -d postgres >/dev/null
  docker port pg 5432/tcp | grep -Eq '^(0\.0\.0\.0|127\.0\.0\.1):5432$' \
    || fail 'Container pg must publish PostgreSQL on local port 5432'
  if [ -f "$AUTH_DIR/conf/database.yml" ]; then verify_database; fi
fi


run_step() {
  local label=$1 log=$2
  shift 2
  printf '\n%s (log: %s)\n' "$label" "$log"
  if "$@" >"$log" 2>&1; then return; fi
  tail -n 40 "$log" >&2
  fail "$label failed; see $log"
}

owned_listener_pids "$frontend_port" "$FRONTEND_DIR" >/dev/null
stop_service "$auth_port" "$AUTH_DIR"
stop_service "$frontend_port" "$FRONTEND_DIR"
run_step 'Regenerating Auth' "$LOG_DIR/auth-generate.log" \
  "${auth_make[@]}"
run_step "Regenerating $pc_template" "$LOG_DIR/$frontend_log-generate.log" "${frontend_make[@]}"

# Preserve all other ignored environment settings, updating only local routing.
python3 - "$frontend_env" "$pc_template" "$frontend_port" "$auth_url" <<'PY'
import pathlib, sys
file, template, port, auth_url = sys.argv[1:]
path = pathlib.Path(file)
settings = {'AUTH_PROXY_TARGET': auth_url}
if template == 'shadcn-react':
    settings.update(PORT=port, NEXT_PUBLIC_APP_URL=f'http://localhost:{port}')
else:
    settings.update(VITE_PORT=port, __VITE_ADDITIONAL_SERVER_ALLOWED_HOSTS='preview-local.go-cinch.top')
lines = path.read_text().splitlines() if path.exists() else []
result = [line for line in lines if line.split('=', 1)[0].strip() not in settings]
result.extend(f'{key}={value}' for key, value in settings.items())
path.write_text('\n'.join(result) + '\n')
PY
(
  cd -- "$FRONTEND_DIR"
  run_step "Installing $pc_template dependencies" "$LOG_DIR/$frontend_log-install.log" "${frontend_install[@]}"
  if [ "${#frontend_build[@]}" -gt 0 ]; then
    run_step "Building $pc_template" "$LOG_DIR/$frontend_log-build.log" "${frontend_build[@]}"
  fi
)

if [ "$clean_auth" = true ]; then
  verify_database
  printf '\nRecreating local pg/auth database...\n'
  docker exec pg dropdb -U root --force --if-exists auth
  docker exec pg createdb -U root auth
fi

# A separate session and redirected streams keep services alive after this script exits.
start_service() {
  python3 - "$@" <<'PY'
import pathlib, subprocess, sys
cwd, log_path, pid_path, *command = sys.argv[1:]
with open(log_path, 'ab') as log:
    process = subprocess.Popen(command, cwd=cwd, stdin=subprocess.DEVNULL,
                               stdout=log, stderr=subprocess.STDOUT, start_new_session=True)
pathlib.Path(pid_path).write_text(str(process.pid) + '\n')
print(f'Started PID {process.pid}; log: {log_path}')
PY
}

wait_http() {
  local url=$1 pid_file=$2 log=$3 attempt pid
  pid=$(cat "$pid_file")
  for attempt in {1..90}; do
    if ! kill -0 "$pid" 2>/dev/null; then
      tail -n 40 "$log" >&2
      fail "Service exited before becoming ready; see $log"
    fi
    if curl --fail --silent --max-time 2 "$url" >/dev/null; then return; fi
    sleep 1
  done
  fail "Timed out waiting for $url; see $log (service was left running)"
}

start_service "$AUTH_DIR" "$LOG_DIR/auth.log" "$LOG_DIR/auth.pid" "${auth_start[@]}"
wait_http "$auth_url/healthz" "$LOG_DIR/auth.pid" "$LOG_DIR/auth.log"
start_service "$FRONTEND_DIR" "$LOG_DIR/$frontend_log.log" "$LOG_DIR/$frontend_log.pid" "${frontend_start[@]}"
wait_http "$frontend_url/" "$LOG_DIR/$frontend_log.pid" "$LOG_DIR/$frontend_log.log"
wait_http "$frontend_url/api/auth/pub/opt" "$LOG_DIR/$frontend_log.pid" "$LOG_DIR/$frontend_log.log"
printf '\nReady: Auth %s | %s %s\nLogs: %s\n' "$auth_url" "$pc_template" "$frontend_url" "$LOG_DIR"
