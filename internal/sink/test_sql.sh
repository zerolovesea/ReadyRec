#!/usr/bin/env bash
# 仅初始化临时数据库，禁用 TCP，进程退出后删除本次目录。
set -euo pipefail
umask 077
cd "$(dirname "$0")/../.."
sandbox="$(mktemp -d /tmp/readyrec-sql.XXXXXXXX)"
mysql_pid=""
pg_started=""
cleanup() {
  if [[ -n "$mysql_pid" ]]; then
    kill "$mysql_pid" 2>/dev/null || true
    wait "$mysql_pid" || true
  fi
  if [[ -n "$pg_started" ]]; then
    pg_ctl -D "$sandbox/pg" -m fast -w stop >/dev/null
  fi
  rm -rf -- "$sandbox"
}
trap cleanup EXIT

if [[ "${1:-all}" == "postgres" || "${1:-all}" == "all" ]]; then
  initdb -D "$sandbox/pg" -U rrtest --encoding=UTF8 --no-locale -A trust > "$sandbox/init.log"
  pg_ctl -D "$sandbox/pg" -l "$sandbox/pg.log" -o "-c listen_addresses='' -k $sandbox" -w start
  pg_started=1
  psql -X -v ON_ERROR_STOP=1 -h "$sandbox" -U rrtest -d postgres -f docs/receiver.sql
  RR_TEST_DB_DRIVER=postgres RR_TEST_DB_SOCKET="$sandbox" go test -count=1 -run '^TestSQLRoundTrip$' -v ./internal/sink
fi

if [[ "${1:-all}" == "mysql" || "${1:-all}" == "all" ]]; then
  socket="$sandbox/mysql.sock"
  mkdir -p "$sandbox/mysql"
  opts=(--no-defaults --datadir="$sandbox/mysql" --skip-networking --socket="$socket" --pid-file="$sandbox/mysql.pid" --log-error="$sandbox/mysql.log" --secure-file-priv=NULL)
  mysqld "${opts[@]}" --initialize-insecure
  mysqld "${opts[@]}" --loose-mysqlx=OFF &
  mysql_pid=$!
  for ((i = 0; i < 60; i++)); do
    if mysqladmin --no-defaults --socket="$socket" --protocol=SOCKET -u root ping >/dev/null 2>&1; then
      break
    fi
    sleep 1
  done
  args=(--no-defaults --socket="$socket" --protocol=SOCKET -u root)
  mysql "${args[@]}" -e "CREATE DATABASE readyrec CHARACTER SET utf8mb4 COLLATE utf8mb4_bin"
  mysql "${args[@]}" readyrec < docs/receiver.sql
  RR_TEST_DB_DRIVER=mysql RR_TEST_DB_SOCKET="$socket" go test -count=1 -run '^TestSQLRoundTrip$' -v ./internal/sink
fi
