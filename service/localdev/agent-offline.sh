#!/usr/bin/env bash
# Exercise the Linux runtime on a local Docker engine. No port publishing,
# service env files, cloud clients, customer pictures or provider calls.
set -euo pipefail
umask 077
if [[ $# != 2 || $1 != /* || $2 != /* ]]; then
  echo "usage: bash localdev/agent-offline.sh /absolute/fonts /absolute/compiled/packets" >&2
  exit 2
fi
fonts=$1
packets=("$2"/rooms-*.json)
[[ -d $2 && ! -L $2 && ${#packets[@]} == 1 && -f ${packets[0]} && ! -L ${packets[0]} ]] || {
  echo 'Expected one indexed room packet in the compiler output.' >&2
  exit 2
}
names=(NotoSansSC-Regular.ttf NotoSerifSC-Regular.ttf NotoSerifSC-SemiBold.ttf)
for name in "${names[@]}"; do
  [[ -f "$fonts/$name" && ! -L "$fonts/$name" ]] || { echo "Missing static font: $name" >&2; exit 2; }
done
cd "$(dirname "$0")/.."
# The evidence packet is private. Refuse network-managed Docker engines.
endpoint=${DOCKER_HOST:-$(docker context inspect --format '{{.Endpoints.docker.Host}}')}
[[ "$endpoint" == unix:///* ]] || { echo 'Use a local Unix Docker socket.' >&2; exit 2; }
export DOCKER_HOST="$endpoint"
unset DOCKER_CONTEXT
image=jdlg-agent-offline:local
arch=$(docker image inspect --format '{{.Architecture}}' "$image")
tmp=$(mktemp -d)
db=
runner=
cleanup() {
  if [[ -n "$runner" ]]; then docker stop -t 2 "$runner" >/dev/null || echo 'Test container cleanup failed' >&2; fi
  if [[ -n "$db" ]]; then docker stop -t 8 "$db" >/dev/null || echo 'Test DB cleanup failed' >&2; fi
  rm -rf -- "$tmp"
}
trap cleanup EXIT
packages=(agent model route contentstorage component)
for pkg in "${packages[@]}"; do
  GOOS=linux GOARCH="$arch" CGO_ENABLED=0 GOPROXY=off GOTOOLCHAIN=local go test -mod=readonly -c -o "$tmp/$pkg" "./$pkg"
done

# The two containers share a loopback interface with no external NIC.
db=$(docker run --rm --pull=never --network none -d -e MYSQL_ALLOW_EMPTY_PASSWORD=yes mysql:8.4.7)
runner=$(docker run --rm --pull=never --network "container:$db" -d --env-file localdev/agent-offline.env.example "$image" sleep 1200)
docker exec "$runner" mkdir -p "${packages[@]}" designproposalpdf reportpdf sql schema-review
for pkg in "${packages[@]}"; do docker cp "$tmp/$pkg" "$runner:/opt/service/$pkg/tests"; done
for file in designproposalpdf/{layout,render,preflight,page_archive,page_book}.py reportpdf/agent_materials.py \
            sql/agent_*_up.sql sql/agent_page_book_*_down.sql schema-review/agent_material_history_v1.sql; do
  docker cp "$file" "$runner:/opt/service/$file"
done
for name in "${names[@]}"; do docker cp "$fonts/$name" "$runner:/opt/agent/fonts/$name"; done
docker cp "${packets[0]}" "$runner:/opt/agent/packets/"
for i in {1..75}; do
  if docker exec "$db" mysqladmin ping --silent -h127.0.0.1 >/dev/null 2>&1; then break; fi
  sleep 1
done
docker exec "$db" mysqladmin ping --silent -h127.0.0.1
suite='^Test(OfflineAgentRuntime|OfflineRoomPacket|RoomWorkflowStartAndResumeUsingPageEvidence|AllProductionToolsRegister|AgentMaterial|MaterialHistory|AgentPageBook|PageBookHTTP|PDFReference|AgentPDFBatch|PDFPage|PDFPostScript|SharedNoteFastStartKeepsEachTicketOnOneRepresentation)'
for pkg in "${packages[@]}"; do
  docker exec -w "/opt/service/$pkg" "$runner" ./tests -test.v -test.timeout=5m -test.run "$suite" | tee -a "$tmp/tests.log"
done
if grep -Fq -- '--- SKIP:' "$tmp/tests.log"; then echo 'Incomplete Linux verification' >&2; exit 1; fi
for test in OfflineAgentRuntime OfflineRoomPacket AgentMaterialPreviewRealPDF MaterialHistoryArchivePDFMySQL \
            AgentPageBookMigrationGate MaterialHistoryPersistentMySQL PDFReferenceRealGhostscriptToImageResolver \
            PDFPageBatchRealGhostscriptTwentyPages MaterialHistoryPrivateReadRechecksACL; do
  grep -Fq -- "--- PASS: Test$test " "$tmp/tests.log" || { echo "Missing $test" >&2; exit 1; }
done
