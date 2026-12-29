#!/usr/bin/env bash
# Local disposable fixture only. Never use CRM_DB_* or an existing database.
set -euo pipefail
umask 077
mode=${1:?usage: dashboard-mysql.sh start|run|stop /absolute/fixture-dir, or report /absolute/logfile}
dir=${2:?absolute fixture directory required}
[[ "$dir" == /* && "$dir" != / ]] || exit 2
cd "$(dirname "$0")/.."
if [[ "$mode" == report ]]; then
  exec python3 - "$dir" <<'PY'
from collections import defaultdict
from itertools import product
from math import ceil
from statistics import median
import sys

lines = open(sys.argv[1], encoding="utf-8").read().splitlines()
if not any("BUILD SUCCESS" in line for line in lines):
    raise SystemExit("No successful test run")
samples = defaultdict(dict)
for line in lines:
    if not line.startswith("DASHBOARD,"):
        continue
    _, owners, role, pair, variant, sql, nanos = line.split(",")
    group = samples[int(owners), role, variant]
    if int(pair) in group or int(nanos) <= 0:
        raise SystemExit("Duplicate or invalid sample")
    group[int(pair)] = int(sql), int(nanos)/1e6
if set(samples) != set(product([0, 1, 16, 128], ["admin", "staff"], ["legacy", "aggregate"])):
    raise SystemExit("Incomplete or unexpected test groups")
pairs = len(samples[0, "admin", "legacy"])
for group in samples.values():
    if set(group) != set(range(pairs)) or len({s for s, _ in group.values()}) != 1:
        raise SystemExit("Inconsistent pair numbers or SQL counts")
print(f"每组 {pairs} 对，耗时单位 ms，P95 取排序后第 {ceil(.95*pairs)} 个样本。")
print("| 负责人 | 角色 | SQL | 中位数 | P95 | 中位数加速比 | 更快对数 |")
print("|---:|---|---:|---:|---:|---:|---:|")
for owners, role in product([0, 1, 16, 128], ["admin", "staff"]):
    old, new = (samples[owners, role, v] for v in ("legacy", "aggregate"))
    a, b = ([x[i][1] for i in range(pairs)] for x in (old, new))
    p = ceil(.95*pairs)-1
    wins = sum(x>y for x, y in zip(a,b))
    print(f"| {owners} | {'主管' if role=='admin' else '员工'} | {old[0][0]} → {new[0][0]} | "
          f"{median(a):.2f} → {median(b):.2f} | {sorted(a)[p]:.2f} → {sorted(b)[p]:.2f} | "
          f"{median(a)/median(b):.2f}× | {wins}/{pairs} |")
PY
fi

label=jdlg.dashboard.fixture
if [[ "$mode" == start ]]; then
  mkdir "$dir"
  export MYSQL_ROOT_PASSWORD="$(openssl rand -hex 24)" MYSQL_PASSWORD="$(openssl rand -hex 24)"
  docker run -d --rm --pull never --label "$label=$dir" -p 127.0.0.1::3306 \
    -e MYSQL_ROOT_PASSWORD -e MYSQL_DATABASE=dashboard_test -e MYSQL_USER=fixture -e MYSQL_PASSWORD \
    mysql:8 >"$dir/id"
  printf '%s\n' "$MYSQL_PASSWORD" >"$dir/password"
fi
id=$(cat "$dir/id")
[[ "$id" =~ ^[a-f0-9]{64}$ && $(docker inspect -f "{{index .Config.Labels \"$label\"}}" "$id") == "$dir" ]] || exit 2
case "$mode" in
  start)
    for i in {1..90}; do
      if docker exec "$id" sh -c 'MYSQL_PWD="$MYSQL_PASSWORD" mysql --protocol=tcp -u fixture -h 127.0.0.1 dashboard_test -N -e "select version(),@@transaction_isolation,@@sql_mode"' 2>/dev/null; then
        docker port "$id" 3306/tcp
        exit 0
      fi
      sleep 1
    done
    echo "Fixture did not become ready. Use stop to remove it." >&2
    exit 1 ;;
  run)
    port=$(docker port "$id" 3306/tcp)
    [[ "$port" == 127.0.0.1:* ]] || exit 2
    export DASHBOARD_MYSQL_PORT="${port##*:}" DASHBOARD_MYSQL_PASSWORD="$(cat "$dir/password")"
    exec mvn -o -Dtest=DashboardQueryTest -Ddashboard.pairs="${PAIRS:-30}" test ;;
  stop)
    docker stop "$id"
    rm "$dir/id" "$dir/password"
    rmdir "$dir" ;;
  *) exit 2 ;;
esac
