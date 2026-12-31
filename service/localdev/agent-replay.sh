#!/usr/bin/env bash
# Historical, private four-floor acceptance fixture. Never load a service .env
# or accept an existing DSN. Only the disposable MySQL port is exposed locally.
set -euo pipefail
umask 077
if [[ $# != 1 || $1 != /* || -e "$1" || -L "$1" ]]; then
  echo 'Expected a new absolute output directory outside the private inputs.' >&2
  exit 2
fi
out=$1
cd "$(dirname "$0")/.."
inputs=(JDLG_REPLAY_FIXTURE JDLG_GEOMETRY_ORIGINAL JDLG_GEOMETRY_ORIGINAL_ZIP JDLG_COMPARISON_ZIP
        JDLG_COMPARISON_FONTS JDLG_REPLAY_FONTS JDLG_REPLAY_WORKFLOW)
for key in JDLG_REPLAY_CURRENT_WORKFLOW JDLG_REPLAY_WORKER_WORKFLOW JDLG_REPLAY_WORKER_PAGES; do
  if [[ -n ${!key-} ]]; then inputs+=("$key"); fi
done
if [[ -n ${JDLG_REPLAY_WORKER_WORKFLOW-} && -z ${JDLG_REPLAY_WORKER_PAGES-} ||
      -z ${JDLG_REPLAY_WORKER_WORKFLOW-} && -n ${JDLG_REPLAY_WORKER_PAGES-} ]]; then
  echo 'Provide both worker workflow and worker pages.' >&2
  exit 2
fi
args=()
for key in "${inputs[@]}"; do
  path=${!key-}
  [[ $path == /* && -e $path ]] || { echo "Invalid or missing $key" >&2; exit 2; }
  args+=("$key=$path")
done
: "${JDLG_REPLAY_SURVEY_EDGE:?Specify the archived survey long edge}"
python3 -B - "$out" "${args[@]}" <<'PY'
from pathlib import Path
import sys
out = Path(sys.argv[1]).resolve()
for item in sys.argv[2:]:
    key, value = item.split("=", 1)
    source = Path(value).resolve(strict=True)
    if source in out.parents or source == out:
        sys.exit("Refusing to write inside " + key)
if Path.cwd().parent in out.parents:
    sys.exit("Private replay output must stay outside the repository")
PY
endpoint=${DOCKER_HOST:-$(docker context inspect --format '{{.Endpoints.docker.Host}}')}
[[ "$endpoint" == unix:///* ]] || { echo 'Use a local Unix Docker socket.' >&2; exit 2; }
export DOCKER_HOST="$endpoint"
unset DOCKER_CONTEXT
mkdir "$out"
mkdir "$out/replay" "$out/archive"
# A loopback host port alone does not isolate other containers on the
# default bridge. Use a private bridge and a new database password per run.
db=
network=$(docker network create --driver bridge "jdlg-replay-$$-$RANDOM")
cleanup() {
  if [[ -n "$db" ]]; then docker stop -t 8 "$db" >/dev/null || echo 'Test DB cleanup failed' >&2; fi
  docker network rm "$network" >/dev/null || echo 'Test network cleanup failed' >&2
}
trap cleanup EXIT
password=$(python3 -B -c 'import secrets; print(secrets.token_hex(24))')
db=$(MYSQL_ROOT_PASSWORD="$password" docker run -d --rm --pull=never --network "$network" \
    -e MYSQL_ROOT_PASSWORD -p 127.0.0.1::3306 mysql:8.4.7)
ready() {
  docker exec "$db" sh -ec 'MYSQL_PWD="$MYSQL_ROOT_PASSWORD" mysql -h127.0.0.1 -uroot -e "SELECT 1"' >/dev/null
}
for i in {1..75}; do
  if ready 2>/dev/null; then break; fi
  sleep 1
done
ready
addr=$(docker port "$db" 3306/tcp)
[[ "$addr" == 127.0.0.1:* && ${addr#*:} =~ ^[0-9]+$ ]] || exit 1
env -i HOME="$HOME" PATH="$PATH" GOTOOLCHAIN=local GOPROXY=off GOCACHE="$(go env GOCACHE)" \
    PYTHONDONTWRITEBYTECODE=1 JDLG_GEOMETRY_REPLAY=1 JDLG_ROOM_REPLAY=1 JDLG_REPLAY_PAGE_BOOK=1 \
    "AGENT_MYSQL_TEST_DSN=root:$password@tcp($addr)/jdlg_agent_test?parseTime=true" "${args[@]}" \
    JDLG_REPLAY_SURVEY_EDGE="$JDLG_REPLAY_SURVEY_EDGE" JDLG_REPLAY_OUTPUT="$out/replay" \
    JDLG_COMPARISON_OUTPUT="$out/replay/comparison.pdf" JDLG_REPLAY_PAGE_ARCHIVE="$out/archive" \
    go test -mod=readonly -count=1 -v -timeout=30m ./agent \
    -run '^Test(FullBatchMySQL(FloorComparison|FourFloor|RoomGate)Replay|ComparisonReplayFourFloors)$' | tee "$out/tests.log"
if grep -Fq -- '--- SKIP:' "$out/tests.log"; then exit 1; fi
for name in FullBatchMySQLFloorComparisonReplay FullBatchMySQLFourFloorReplay FullBatchMySQLRoomGateReplay ComparisonReplayFourFloors; do
  grep -Fq -- "--- PASS: Test$name " "$out/tests.log" || exit 1
done
