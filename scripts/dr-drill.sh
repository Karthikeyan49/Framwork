#!/bin/sh
# Backup and restore drill (ADR073; docs/operations/DR_DRILL_RUNBOOK.md). Linux host with the
# Docker Compose stack of `make infra-up` and `make migrate`.
#
#   sh scripts/dr-drill.sh run       full drill (make dr-drill; linux-gate.sh step "dr")
#   scripts/dr-drill.sh switch-wal   phase called by the drill test: force a WAL switch, wait until archived
#   scripts/dr-drill.sh restore DB   phase called by the drill test: ship WAL, restore a fresh stack, verify DB
#
# Method: pg_basebackup (tar, -X none) of the source cluster after continuous WAL archiving is
# switched on (archive_timeout, default 60 s), every artefact encrypted with the operator key
# file by cmd/dr (AES-256-GCM) as it leaves the container, then point-in-time recovery to the
# end of the shipped WAL in a separate Compose project on its own volume and port. The script
# uses local sockets for backup and fingerprinting. The Go fixture verifies its driver
# targets against the Compose containers before preparing fixtures or checking migrations.
set -u
umask 077

ROOT=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
cd "$ROOT" || exit 2
SRC="docker compose --env-file .env -f infra/compose/compose.yaml"
ARCHIVING="$SRC -f infra/compose/dr-archive.yaml"
export DR_RESTORE_PORT="${DR_RESTORE_PORT:-55432}"
export DR_ARCHIVE_TIMEOUT="${DR_ARCHIVE_TIMEOUT:-60}"
DR_ROOT="$ROOT/.local/dr"
DR_BIN="$DR_ROOT/bin/dr"
KEY="${DR_KEY_FILE:-$DR_ROOT/backup.key}"
DEPLOYMENT="${DEPLOYMENT_REGION:-local}"
BACKUP_REGION="${DR_BACKUP_REGION:-$DEPLOYMENT}"
export DR_BACKUP_REGION="$BACKUP_REGION"

fail() { echo "dr-drill: $*" >&2; exit 1; }
now() { date +%s.%N 2>/dev/null | sed 's/\.N$//'; }
record() { printf '%s=%s\n' "$1" "$2" >> "$DR_DIR/timings.env" || fail "cannot record drill evidence"; }
psql_source() { $SRC exec -T postgres psql -X -U postgres -d "$1" -qAt -v ON_ERROR_STOP=1 2>/dev/null; }
psql_restored() { $RESTORE exec -T postgres psql -X -U postgres -d "$1" -qAt -v ON_ERROR_STOP=1 2>/dev/null; }
started_sql='SELECT (extract(epoch FROM pg_postmaster_start_time()) * 1000000)::bigint;'

need_dir() {
	[ -n "${DR_DRILL_DIR:-}" ] || fail "DR_DRILL_DIR is not set (phases run inside scripts/dr-drill.sh run)"
	DR_DIR=$DR_DRILL_DIR
	BACKUP_DIR="${DR_BACKUP_DIR:-$DR_DIR/backup}"
	case "${DR_RUN_ID:-}" in ''|*[!a-z0-9]*) fail "invalid drill id" ;; esac
	ARCHIVE_DIR="/var/lib/postgresql/dr-wal-$DR_RUN_ID"
	RESTORE="docker compose -p framework-dr-$DR_RUN_ID -f infra/compose/dr-restore.yaml"
}

# Capture the set before a simulated disaster and ship only those files.
archive_names() { $SRC exec -T postgres ls -1 "$ARCHIVE_DIR" 2>/dev/null; }
ship_wal() {
	for name in $1; do
		case "$name" in
		*.tmp) continue ;; # still being copied by archive_command
		*[!0-9A-Fa-z.]*) fail "unexpected file in the WAL archive" ;;
		esac
		[ -f "$BACKUP_DIR/wal/$name.enc" ] && continue
		status="$DR_DIR/.ship.status"
		{ $SRC exec -T postgres cat "$ARCHIVE_DIR/$name" 2>/dev/null; echo $? > "$status"; } |
			"$DR_BIN" encrypt -key "$KEY" > "$BACKUP_DIR/wal/$name.enc.tmp" || fail "WAL encryption failed"
		[ "$(cat "$status")" = 0 ] || fail "WAL segment read failed"
		mv "$BACKUP_DIR/wal/$name.enc.tmp" "$BACKUP_DIR/wal/$name.enc" || fail "WAL publish failed"
	done
}

switch_wal() {
	need_dir
	segment=$(echo "SELECT pg_walfile_name(pg_switch_wal());" | psql_source postgres) || fail "WAL switch failed"
	case "$segment" in ''|*[!0-9A-F]*) fail "invalid WAL switch result" ;; esac
	i=0
	while [ "$i" -lt 120 ]; do
		if $SRC exec -T postgres test -f "$ARCHIVE_DIR/$segment" >/dev/null 2>&1; then
			return 0
		fi
		i=$((i + 1))
		sleep 1
	done
	fail "WAL segment was not archived within 120 s (check archive_command)"
}

restore() {
	need_dir
	db=${1:?database name}
	case "$db" in *[!a-z0-9_]*) fail "database name must be [a-z0-9_]" ;; esac
	# Freeze the WAL list before recording the disaster time. Later archives cannot enter recovery.
	names=$(archive_names) || fail "WAL archive unreadable"
	echo 'SELECT extract(epoch FROM clock_timestamp());' | psql_source postgres > "$DR_DIR/disaster-at" || fail "source clock unavailable"
	record restore_started "$(now)"
	ship_wal "$names"
	record wal_segments "$(ls "$BACKUP_DIR/wal" | grep -c '\.enc$')"
	"$DR_BIN" fingerprint-sql | psql_source "$db" > "$DR_DIR/source.json" || fail "source fingerprint failed"

	status="$DR_DIR/.decrypt.status"
	{ "$DR_BIN" decrypt -key "$KEY" < "$BACKUP_DIR/base.tar.enc"; echo $? > "$status"; } |
		$RESTORE run --rm -T --no-deps --user root --entrypoint sh postgres -c \
			'set -e; install -d -m 700 -o postgres -g postgres "$PGDATA"; exec gosu postgres sh -ec '\''tar -xf - -C "$PGDATA"; touch "$PGDATA/recovery.signal"'\''' \
			>/dev/null 2>&1 ||
		fail "base backup extraction failed"
	[ "$(cat "$status")" = 0 ] || fail "base backup failed authentication (wrong key or tampered file)"
	{ "$DR_BIN" wal-tar -key "$KEY" -dir "$BACKUP_DIR/wal"; echo $? > "$status"; } |
		$RESTORE run --rm -T --no-deps --user root --entrypoint sh postgres -c \
			'set -e; p=/var/lib/postgresql/walrestore; install -d -m 700 -o postgres -g postgres "$p"; exec gosu postgres tar -xf - -C "$p"' \
			>/dev/null 2>&1 ||
		fail "WAL extraction failed"
	[ "$(cat "$status")" = 0 ] || fail "shipped WAL failed authentication"
	$RESTORE up -d --wait --wait-timeout 600 >/dev/null 2>&1 || fail "restored stack did not become healthy"
	i=0
	while :; do
		state=$(echo "SELECT pg_is_in_recovery();" | psql_restored postgres)
		[ "$state" = f ] && break
		i=$((i + 1))
		[ "$i" -lt "${DR_RECOVERY_TIMEOUT:-1800}" ] || fail "recovery did not finish"
		sleep 1
	done
	record restore_ready "$(now)"
	printf '%s\n' "$started_sql" | psql_restored "$db" > "$DR_DIR/restore-start-id" || fail "restore identity unavailable"
	"$DR_BIN" fingerprint-sql | psql_restored "$db" > "$DR_DIR/restored.json" || fail "restored fingerprint failed"
	"$DR_BIN" compare -source "$DR_DIR/source.json" -restored "$DR_DIR/restored.json" > "$DR_DIR/compare.json" ||
		echo "dr-drill: fingerprints differ (see compare.json; the report fails)" >&2

}

cleanup() {
	cleaned=PASS
	if ! $RESTORE down -v >/dev/null 2>&1; then
		echo "dr-drill: cleanup required for framework-dr-$DR_RUN_ID" >&2
		cleaned=FAIL
	fi
	# Back to the ordinary source configuration (no archiving) for the gate steps that follow.
	if $SRC up -d --wait --wait-timeout 120 postgres >/dev/null 2>&1; then
		if ! $SRC exec -T postgres rm -rf "$ARCHIVE_DIR" >/dev/null 2>&1; then
			echo "dr-drill: source staging WAL needs cleanup" >&2
			cleaned=FAIL
		fi
	else
		echo "dr-drill: source postgres did not come back; run make infra-up" >&2
		cleaned=FAIL
	fi
	record check_cleanup "$cleaned"
}

publish_metrics() {
	dir=${DR_METRICS_DIR:-$DR_ROOT/metrics}
	mkdir -p "$dir" || return 1
	tmp=$(mktemp "$dir/.dr-metrics-XXXXXXXX") || return 1
	if ! cat "$DR_DIR/dr_drill.prom" > "$tmp" || ! chmod 644 "$tmp" ||
		! mv "$tmp" "$dir/framework_dr_latest.prom"; then
		rm -f "$tmp"
		return 1
	fi
	if [ "$1" -eq 0 ]; then
		tmp=$(mktemp "$dir/.dr-metrics-XXXXXXXX") || return 1
		stamp=$(awk '/^framework_dr_drill_last_run_timestamp_seconds / { print $2 }' "$DR_DIR/dr_drill.prom")
		if ! printf 'framework_dr_drill_last_success_timestamp_seconds %s\n' "$stamp" > "$tmp" ||
			! chmod 644 "$tmp" || ! mv "$tmp" "$dir/framework_dr_last_success.prom"; then
			rm -f "$tmp"
			return 1
		fi
	fi
}

finish() {
	status=$?
	trap - EXIT INT TERM
	if [ "${source_reconfigured:-false}" = true ]; then cleanup; fi
	rmdir "$DR_ROOT/lock"
	"$DR_BIN" report -dir "$DR_DIR"
	report_status=$?
	echo "dr-drill: report $DR_DIR/report.json"
	publish_metrics "$report_status" || fail "could not publish drill metrics"
	[ "$status" -eq 0 ] && [ "$report_status" -eq 0 ]
}

run() {
	command -v docker >/dev/null || fail "docker is required"
	[ -f .env ] || fail "run make env, make infra-up and make migrate first"
	node scripts/with-env.mjs node -e 'process.exit(["test", "development"].includes(process.env.APP_ENV) ? 0 : 1)' ||
		fail "the drill requires a development/test stack"
	[ "$($SRC port postgres 5432 2>/dev/null)" = "127.0.0.1:5432" ] || fail "expected the local gate postgres on port 5432"
	case "$DR_RESTORE_PORT" in ''|*[!0-9]*) fail "invalid restore port" ;; esac
	[ "$DR_RESTORE_PORT" -ge 1024 ] && [ "$DR_RESTORE_PORT" -le 65535 ] && [ "$DR_RESTORE_PORT" -ne 5432 ] || fail "invalid restore port"
	case "$DR_ARCHIVE_TIMEOUT" in ''|*[!0-9]*) fail "invalid archive timeout" ;; esac
	[ "$DR_ARCHIVE_TIMEOUT" -ge 1 ] && [ "$DR_ARCHIVE_TIMEOUT" -le 450 ] || fail "invalid archive timeout"
	case "${DR_ALLOW_CROSS_REGION_BACKUP:-false}" in true|false) ;; *) fail "invalid backup region override" ;; esac
	for region in "$DEPLOYMENT" "$BACKUP_REGION"; do
		printf '%s\n' "$region" | grep -Eq '^[a-z][a-z0-9-]{1,31}$' || fail "invalid region label"
	done
	mkdir -p "$DR_ROOT" || fail "cannot create drill root"
	mkdir "$DR_ROOT/lock" || fail "another drill is active or needs cleanup"
	trap 'rmdir "$DR_ROOT/lock"' EXIT
	stamp=$(date -u +%Y%m%dT%H%M%SZ)
	export DR_RUN_ID="$(printf '%s%s' "$stamp" "$$" | tr '[:upper:]' '[:lower:]')"
	DR_DRILL_DIR=$(mktemp -d "$DR_ROOT/drill-$stamp-XXXXXXXX") || fail "cannot create drill directory"
	export DR_DRILL_DIR
	need_dir
	mkdir "$BACKUP_DIR" && mkdir "$BACKUP_DIR/wal" || fail "backup directory must be new"
	: > "$DR_DIR/timings.env" || fail "drill directory not writable"
	record commit "$(git rev-parse --short HEAD 2>/dev/null || echo unknown)"
	record run_id "$DR_RUN_ID"
	record backup_dir "$BACKUP_DIR"
	record backup_region "$BACKUP_REGION"
	record deployment_region "$DEPLOYMENT"
	record cross_region_allowed "${DR_ALLOW_CROSS_REGION_BACKUP:-false}"
	record archive_timeout "$DR_ARCHIVE_TIMEOUT"
	mkdir -p "$DR_ROOT/bin"
	./scripts/go.sh build -p 1 -o "$DR_BIN" ./cmd/dr || fail "cmd/dr build failed"
	trap 'finish; exit $?' EXIT
	trap 'exit 130' INT TERM
	if [ ! -f "$KEY" ]; then
		[ -z "${DR_KEY_FILE:-}" ] || fail "operator key file is missing"
		"$DR_BIN" keygen -key "$KEY" > /dev/null || fail "backup key generation failed"
		echo "dr-drill: generated a local drill key"
	fi
	key_id=$("$DR_BIN" key-id -key "$KEY") || fail "backup key unusable"
	record key_id "$key_id"

	# 1. Continuous archiving on the source (recreates the container; the data volume stays).
	source_reconfigured=true
	$ARCHIVING up -d --wait --wait-timeout 120 postgres >/dev/null 2>&1 || fail "source postgres with archiving did not start"
	[ "$(echo 'SHOW archive_mode;' | psql_source postgres)" = on ] || fail "archive_mode is not on"
	printf '%s\n' "$started_sql" | psql_source framework > "$DR_DIR/source-start-id" || fail "source identity unavailable"

	# 2. Encrypted base backup, streamed out of the container; plaintext never touches the host disk.
	record backup_started "$(now)"
	status="$DR_DIR/.backup.status"
	{ $SRC exec -T postgres pg_basebackup -U postgres -D - -Ft -X none --no-manifest --checkpoint=fast 2>/dev/null; echo $? > "$status"; } |
		"$DR_BIN" encrypt -key "$KEY" > "$BACKUP_DIR/base.tar.enc.tmp" || fail "base backup encryption failed"
	[ "$(cat "$status")" = 0 ] || fail "pg_basebackup failed"
	mv "$BACKUP_DIR/base.tar.enc.tmp" "$BACKUP_DIR/base.tar.enc" || fail "base backup publish failed"
	record backup_finished "$(now)"
	record base_bytes "$(wc -c < "$BACKUP_DIR/base.tar.enc" | tr -d ' ')"

	# 3. The drill test seeds after the backup (so recovery must replay archived WAL), measures
	#    the RPO with heartbeats, calls the restore phase and smoke-tests the restored API.
	DR_DRILL_SCRIPT="$ROOT/scripts/dr-drill.sh" node scripts/with-env.mjs ./scripts/go.sh test -p 2 -tags=integration,drdrill \
		-count=1 -timeout=90m -run '^TestM15DRDrill$' ./tests/integration > /dev/null 2>&1
	test_status=$?
	if [ "$test_status" -eq 0 ]; then record check_drill_test PASS; else record check_drill_test FAIL; fi

	return "$test_status"
}

case "${1:-}" in
run) run ;;
switch-wal) switch_wal ;;
restore) shift; restore "$@" ;;
*) echo "usage: $0 run|switch-wal|restore DB" >&2; exit 2 ;;
esac
