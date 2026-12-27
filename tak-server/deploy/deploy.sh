#!/usr/bin/env bash
# Installs the Go tak-server on this machine in place of the Java server, or
# upgrades an existing Go install. Safe to run again.
#
# Usage, from the unpacked release directory, as root:
#   bash deploy.sh beta|prod
#
# The release directory holds: tak-server (the binary), .env, deploy.sh,
# rollback.sh and migrations/. .env must set TAK_PLAYERS_DB, TAK_GAMES_DB,
# TAK_TELNET_ADDR, TAK_WS_ADDR and TAK_HTTP_ADDR explicitly (beta and prod
# share the machine, and the default ports are prod's).
#
# Steps: on an upgrade, drain the running Go server and wait for its games
# to end (up to TAK_DRAIN_WAIT seconds, 2 hours by default, else abort with
# nothing changed); stop the servers (Java, and the NestJS API, which tak-server
# replaces), back up both databases, run the migrations, install the binary,
# its systemd unit and the hourly rating timer, start it, and check it
# answers on telnet, HTTP and WebSocket. If any step after stopping the
# servers fails, rollback.sh goes back to what ran before: Java and NestJS on
# the first deploy, the previous Go build (kept as tak-server.prev) on an
# upgrade. A failure after the backup but before the Go server starts also
# restores that backup: nothing has written since, so no data is lost, and a
# half-applied migration is undone.
set -Eeuo pipefail

env=${1:-}
case "$env" in
beta | prod) ;;
*)
	echo "usage: deploy.sh beta|prod" >&2
	exit 2
	;;
esac

release=$(cd "$(dirname "$0")" && pwd)
app_dir=/var/apps/tak-server-$env
go_unit=tak-server-$env.service
java_unit=takserver-$env.service
rate_unit=tak-server-rate-$env
# The NestJS API, run by pm2 as $run_user. Its rating job's cursor is in its
# working directory.
node_app=playtak-api-$env
node_cursor=/var/apps/playtak-api-$env/previous.txt
backups=/var/backups/tak-server-$env
# The server runs as the user that owns the databases, so the WAL files
# SQLite creates beside them (-wal, -shm) stay writable by everything else
# that opens them.
run_user=ubuntu

for f in tak-server .env rollback.sh migrations; do
	[ -e "$release/$f" ] || { echo "missing $f in $release" >&2; exit 1; }
done
for cmd in sqlite3 curl; do
	command -v "$cmd" >/dev/null || { echo "$cmd is not installed" >&2; exit 1; }
done
id -u "$run_user" >/dev/null 2>&1 || { echo "user $run_user does not exist" >&2; exit 1; }

# Read one setting from .env (or the file given second). Not sourced, so secrets are never run as shell.
setting() { { grep -E "^$1=" "${2:-$release/.env}" || true; } | tail -n1 | cut -d= -f2- | sed -E "s/^[\"'](.*)[\"']$/\\1/"; }
players_db=$(setting TAK_PLAYERS_DB)
games_db=$(setting TAK_GAMES_DB)
telnet_port=$(setting TAK_TELNET_ADDR)
telnet_port=${telnet_port##*:}
ws_port=$(setting TAK_WS_ADDR)
ws_port=${ws_port##*:}
http_port=$(setting TAK_HTTP_ADDR)
http_port=${http_port##*:}
cursor=$(setting TAK_RATING_CURSOR_FILE)
cursor=${cursor:-$(dirname "$games_db")/previous.txt}
for v in TAK_PLAYERS_DB=players_db TAK_GAMES_DB=games_db TAK_TELNET_ADDR=telnet_port TAK_WS_ADDR=ws_port TAK_HTTP_ADDR=http_port; do
	var=${v#*=}
	[ -n "${!var}" ] || { echo "${v%%=*} is not set in .env" >&2; exit 1; }
done
for db in "$players_db" "$games_db"; do
	[ -f "$db" ] || { echo "database not found: $db" >&2; exit 1; }
done

# What a failure rolls back to depends on how far the deploy got:
#   stopped:  the databases are untouched; start Java.
#   backed-up: restore the backup taken after stopping (lossless), start Java.
#   started:  set before Go starts, not after the health check: once running,
#             Go may write (registrations, tokens, games) even if it then
#             fails the check, and a restore would lose that. Keep the data
#             and start Java, which runs on the migrated schema.
phase=stopped
on_failure() {
	trap - ERR
	local to="Java" args=()
	if [ -n "$upgrade" ]; then
		to="the previous Go build"
		args+=(--previous)
	fi
	echo "deploy failed at step '$phase'; rolling back to $to" >&2
	journalctl -u "$go_unit" -n 30 --no-pager >&2 2>/dev/null || true
	if [ "$phase" = backed-up ]; then
		args+=(--restore-db)
	fi
	if ! bash "$release/rollback.sh" "$env" "${args[@]}"; then
		cat >&2 <<-EOF
			ROLLBACK FAILED; the message above says how far it got.
			Check: systemctl status $go_unit $java_unit
			Retry: bash $release/rollback.sh $env ${args[*]}
		EOF
		exit 2
	fi
	exit 1
}

pm2() { sudo -u "$run_user" -i pm2 "$@"; }
# Otherwise every pm2 check below fails quietly: NestJS keeps running, and its
# rating job and Go's rate the same games.
if ! pm2 --version >/dev/null 2>&1; then
	echo "pm2 does not run as $run_user (sudo -u $run_user -i pm2); deploy aborted, nothing changed" >&2
	exit 1
fi

# api.<env>.playtak.com reaches whichever API is live through one nginx
# upstream. point_api sets the port in that block only, checks the config
# and reloads; on a bad config it puts the file back. The copy is kept
# outside sites-enabled, where nginx would load it as a second config.
# Prod's config is proxysettings, beta's proxysettings-beta.
nginx_conf=/etc/nginx/sites-enabled/proxysettings
[ "$env" = prod ] || nginx_conf=$nginx_conf-$env
nginx_upstream=playtak-api-$env
node_api_port_file=$app_dir/nginx-api-port.node
api_port() { sed -n "/^upstream $nginx_upstream {/,/}/ s/.*127\.0\.0\.1:\([0-9]\+\).*/\1/p" "$nginx_conf"; }
point_api() {
	if [ -z "$(api_port)" ]; then
		echo "no 'upstream $nginx_upstream' block with a 127.0.0.1 port in $nginx_conf" >&2
		return 1
	fi
	cp "$nginx_conf" "$app_dir/proxysettings.before"
	sed -i --follow-symlinks "/^upstream $nginx_upstream {/,/}/ s/127\.0\.0\.1:[0-9]\+/127.0.0.1:$1/" "$nginx_conf"
	if ! nginx -t -q; then
		cp "$app_dir/proxysettings.before" "$(readlink -f "$nginx_conf")"
		echo "nginx rejected the config; left it as it was" >&2
		return 1
	fi
	systemctl reload nginx
}

# api_real_ip_check UPSTREAM PROXY_PARAMS_SETS_IT FILE...: succeeds if every
# location proxying to UPSTREAM passes X-Real-IP, and there is at least one.
# Otherwise prints what's wrong.
api_real_ip_check() {
	local upstream=$1 pp=$2
	shift 2
	awk -v up="$upstream" -v pp="$pp" '
		FNR == 1 { depth = 0; loc = 0; srv = 0 }
		{
			line = $0
			sub(/#.*/, "", line)
			if (line ~ /^[ \t]*server[ \t]*\{/) { srv = depth + 1; sreal = 0; need = 0 }
			if (line ~ /^[ \t]*location[ \t].*\{/ && !loc) { loc = depth + 1; lany = 0; lreal = 0; lproxy = 0 }
			inc = line ~ /^[ \t]*include[ \t]+([^;]*\/)?proxy_params[ \t]*;/
			sets = inc || line ~ /^[ \t]*proxy_set_header[ \t]/
			real = (inc && pp) || line ~ /^[ \t]*proxy_set_header[ \t]+X-Real-IP[ \t]/
			if (loc) {
				if (sets) lany = 1
				if (real) lreal = 1
				if (line ~ ("proxy_pass[ \t]+https?://" up "[/; \t]")) lproxy = 1
			} else if (srv && real) sreal = 1
			depth += gsub(/\{/, "{", line) - gsub(/\}/, "}", line)
			if (loc && depth < loc) {
				if (lproxy) { found++; if (lany && !lreal) { bad++; where = FILENAME } else if (!lany) need++ }
				loc = 0
			}
			if (srv && depth < srv) {
				if (need && !sreal) { bad += need; where = FILENAME }
				srv = 0
			}
		}
		END {
			if (!found) { print "no nginx location proxies to " up; exit 1 }
			if (bad) { print "a location in " where " proxies to " up " without X-Real-IP"; exit 1 }
		}
	' "$@"
}

# Without X-Real-IP every client behind nginx looks like 127.0.0.1 and shares
# one per-IP limit, so the 101st WebSocket player is refused. nginx -T includes
# included files (e.g. proxy_params). It can't tell that every location sets
# it, only that the config isn't missing it entirely.
# Captured first: the dump is large (globalblacklist.conf), and grep -q exiting
# early would SIGPIPE nginx and fail the pipeline under pipefail.
nginx_config=$(nginx -T 2>/dev/null)
if ! grep -Eq '^[[:space:]]*proxy_set_header[[:space:]]+X-Real-IP[[:space:]]' <<<"$nginx_config"; then
	echo "nginx never sets X-Real-IP; add 'proxy_set_header X-Real-IP \$remote_addr;' to the tak-server locations" >&2
	exit 1
fi
# The API's own locations, checked strictly: without X-Real-IP there, every
# API visitor shares one rate limit. A location that sets any
# proxy_set_header doesn't inherit the server block's, so it must set
# X-Real-IP itself (or include proxy_params, if that sets it).
# shortcut: one directive per line, no nested locations, http-level headers
# ignored; upgrade if the nginx config ever needs those.
proxy_params_real=0
grep -Eq '^[[:space:]]*proxy_set_header[[:space:]]+X-Real-IP[[:space:]]' /etc/nginx/proxy_params 2>/dev/null && proxy_params_real=1
if ! problem=$(api_real_ip_check "$nginx_upstream" "$proxy_params_real" /etc/nginx/sites-enabled/*); then
	echo "$problem; add 'proxy_set_header X-Real-IP \$remote_addr;' to it" >&2
	exit 1
fi

# Before anything stops: an upgrade rolls back to this build, a first deploy
# to Java. Copying it now, rather than at install, means a failure before the
# install "rolls back" to the same binary.
upgrade=
if [ -x "$app_dir/tak-server" ] && systemctl is-enabled --quiet "$go_unit" 2>/dev/null; then
	upgrade=1
	install -m 0755 "$app_dir/tak-server" "$app_dir/tak-server.prev"
	install -m 0600 -o "$run_user" "$app_dir/.env" "$app_dir/.env.prev"
fi

# Let the games in progress end first: SIGUSR1 stops new games starting,
# and /health counts the ones left. A build too old to drain would be killed
# by SIGUSR1, so it is only sent when /health shows the build can drain.
# After drain_wait the drain is ended (SIGUSR2) and the deploy aborted, with
# nothing changed; so is a deploy interrupted while it waits.
drain_wait=${TAK_DRAIN_WAIT:-7200} # seconds
running_http=$(setting TAK_HTTP_ADDR "$app_dir/.env")
running_health() { curl -fsS --max-time 2 "http://127.0.0.1:${running_http##*:}/health" 2>/dev/null; }
if [ -n "$upgrade" ] && systemctl is-active --quiet "$go_unit"; then
	if running_health | grep -q '"draining":'; then
		echo "draining: no new games; waiting up to $((drain_wait / 60)) minutes for the games in progress to end"
		trap 'systemctl kill -s USR2 "$go_unit" 2>/dev/null || true' EXIT
		systemctl kill -s USR1 "$go_unit"
		waited=0
		while systemctl is-active --quiet "$go_unit"; do
			games=$(running_health | grep -o '"games":[0-9]*' | cut -d: -f2) || games=
			[ "$games" = 0 ] && break
			if [ "$waited" -ge "$drain_wait" ]; then
				echo "${games:-?} games still in progress after $((drain_wait / 60)) minutes; drain ended, deploy aborted, nothing changed" >&2
				exit 1 # the EXIT trap ends the drain
			fi
			if [ $((waited % 60)) -eq 0 ]; then
				echo "  ${games:-?} games in progress"
			fi
			sleep 10
			waited=$((waited + 10))
		done
		trap - EXIT
	else
		echo "the running build can't drain (or didn't answer /health); stopping it without waiting"
	fi
fi

echo "stopping servers"
systemctl stop "$go_unit" 2>/dev/null || true
systemctl stop "$java_unit" 2>/dev/null || true
# A server that won't stop still holds the databases: leave everything as it
# is rather than back up or migrate underneath it. Checked before anything
# else is stopped, so the abort really leaves things as they were.
for unit in "$go_unit" "$java_unit"; do
	if systemctl is-active --quiet "$unit"; then
		echo "$unit did not stop; deploy aborted, nothing changed" >&2
		exit 1
	fi
done

# From here a failure rolls back, which starts Java and NestJS again.
trap on_failure ERR

# The rating job writes both databases and the cursor, so it must not run
# during the backup or the migrations. Stopped, not disabled (enabled again
# below); a run in progress is let finish, as in rollback.sh.
systemctl stop "$rate_unit.timer" 2>/dev/null || true
for _ in $(seq 1 600); do
	systemctl is-active --quiet "$rate_unit.service" || break
	sleep 1
done
if systemctl is-active --quiet "$rate_unit.service"; then
	echo "$rate_unit.service is still running after 10 minutes" >&2
	on_failure
fi

# Stopped, not deleted, so rollback.sh can start it again. Saved so a reboot
# doesn't bring it back; its rating job and Go's would rate games twice.
if pm2 describe "$node_app" >/dev/null 2>&1; then
	pm2 stop "$node_app" >/dev/null || true # checked below
	pm2 save >/dev/null || true
fi
if pm2 pid "$node_app" 2>/dev/null | grep -q '[1-9]'; then
	echo "$node_app did not stop" >&2
	on_failure
fi

# Backed up only after stopping, so no write can fall between the backup and
# the migrations; restoring it then loses nothing.

stamp=$(date +%Y%m%d-%H%M%S)
echo "backing up databases to $backups/$stamp"
# Owner-only: the backups hold password hashes and emails. chmod as well as
# mkdir -m, so a directory made by an older deploy is locked down too.
mkdir -p "$backups/$stamp"
chmod 700 "$backups" "$backups/$stamp"
sqlite3 "$players_db" ".backup '$backups/$stamp/players.db'"
sqlite3 "$games_db" ".backup '$backups/$stamp/games.db'"
chmod 600 "$backups/$stamp/players.db" "$backups/$stamp/games.db"
# The rating cursor that matches these databases, for rollback.sh --restore-db.
for f in "$cursor" "$node_cursor"; do
	if [ -f "$f" ]; then
		cp "$f" "$backups/$stamp/previous.txt"
		break
	fi
done
# Written last: rollback.sh only restores backups that have it.
printf '%s\n%s\n' "$players_db" "$games_db" >"$backups/$stamp/paths"
phase=backed-up

echo "running migrations"
bash "$release/migrations/run-all.sh" "$players_db" "$games_db"
# The backup and migrations ran as root: if SQLite left WAL files behind,
# hand them back, or the server couldn't write to the database.
for db in "$players_db" "$games_db"; do
	chown "$run_user:" "$db"
	chown -f "$run_user:" "$db-wal" "$db-shm" "$db-journal" 2>/dev/null || true # usually absent
done
# The server writes this file, so it must be the server user's even if root
# created it.
pending=$(setting TAK_PENDING_RESULTS_FILE)
chown -f "$run_user:" "${pending:-$(dirname "$games_db")/pending-game-results.jsonl}" 2>/dev/null || true

echo "installing to $app_dir"
mkdir -p "$app_dir"
install -m 0755 "$release/tak-server" "$app_dir/tak-server.new"
mv -f "$app_dir/tak-server.new" "$app_dir/tak-server"
install -m 0600 -o "$run_user" "$release/.env" "$app_dir/.env"
install -m 0755 "$release/rollback.sh" "$app_dir/rollback.sh"

# The rating job carries on from where the NestJS job stopped. Once Go has
# its own cursor, that one is kept: rollback.sh moves it back to NestJS.
if [ ! -f "$cursor" ]; then
	if [ ! -f "$node_cursor" ]; then
		echo "no rating cursor: neither $cursor nor $node_cursor exists" >&2
		on_failure
	fi
	install -m 0644 -o "$run_user" -g "$(id -gn "$run_user")" "$node_cursor" "$cursor"
fi

# TODO: the server runs as $run_user with no sandboxing, so a remote code
# execution bug gets that user's files. Once the NodeJS API and the Java
# server are retired, run tak-server in a rootless podman container instead
# (or at least a dedicated user plus NoNewPrivileges, ProtectSystem=strict,
# ReadWritePaths= for the DB directory and PrivateTmp).
cat >"/etc/systemd/system/$go_unit" <<EOF
[Unit]
Description=PlayTak Go server ($env)
After=network.target

[Service]
WorkingDirectory=$app_dir
ExecStart=$app_dir/tak-server
User=$run_user
Type=simple
Restart=on-failure
RestartSec=10
# Lets the server close connections and save pending results before exit.
TimeoutStopSec=30

[Install]
WantedBy=multi-user.target
EOF

# The rating job, hourly at minute 19 as the NestJS job ran. A oneshot
# service never runs twice at once, and Persistent= makes up a run missed
# while the machine was down. Logs: journalctl -u $rate_unit
cat >"/etc/systemd/system/$rate_unit.service" <<EOF
[Unit]
Description=PlayTak rating job ($env)

[Service]
Type=oneshot
WorkingDirectory=$app_dir
ExecStart=$app_dir/tak-server rate
User=$run_user
EOF
cat >"/etc/systemd/system/$rate_unit.timer" <<EOF
[Unit]
Description=PlayTak rating job ($env), hourly

[Timer]
OnCalendar=*-*-* *:19:00
Persistent=true

[Install]
WantedBy=timers.target
EOF

systemctl daemon-reload
# Disabled so a reboot can't start both servers on the same ports.
systemctl disable "$java_unit" 2>/dev/null || true # fails if there's no Java unit
if systemctl is-enabled --quiet "$java_unit" 2>/dev/null; then
	echo "$java_unit is still enabled; a reboot would start both servers" >&2
	on_failure
fi
phase=started
systemctl enable --now "$go_unit"
systemctl enable --now "$rate_unit.timer"

# All three listeners: telnet sends Welcome!, the API's /health answers 200,
# and a WebSocket upgrade gets 101 (curl then waits for frames until its
# timeout, so its exit code is ignored).
answers() {
	local line
	line=$(timeout 2 bash -c "exec 3<>/dev/tcp/127.0.0.1/$telnet_port && head -n1 <&3" 2>/dev/null) &&
		[[ $line == Welcome!* ]] &&
		curl -fsS -o /dev/null --max-time 2 "http://127.0.0.1:$http_port/health" 2>/dev/null &&
		[ "$(curl -s -o /dev/null -w '%{http_code}' --max-time 2 \
			-H 'Connection: Upgrade' -H 'Upgrade: websocket' -H 'Sec-WebSocket-Version: 13' \
			-H 'Sec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==' "http://127.0.0.1:$ws_port/ws" 2>/dev/null)" = 101 ]
}

echo "checking the server answers on ports $telnet_port (telnet), $http_port (HTTP) and $ws_port (WebSocket)"
for _ in $(seq 1 30); do
	if answers; then
		# Only now, with Go answering, move the API over. A failure here
		# still rolls back. The NestJS port is saved for rollback.sh; on an
		# upgrade the API is already on Go, so there's none to save.
		if [ -z "$upgrade" ] && [ "$(api_port)" != "$http_port" ]; then
			api_port >"$node_api_port_file"
		fi
		echo "pointing nginx upstream $nginx_upstream at port $http_port"
		point_api "$http_port"
		echo "deployed: $go_unit is running"
		# Deployed, so nothing below may roll back.
		trap - ERR
		# Keep the 10 newest backups, pruning only now so a run of failed
		# deploys can't push out the last good one. Names are timestamps, so
		# the glob sorts oldest first.
		backup_dirs=("$backups"/*/)
		if [ "${#backup_dirs[@]}" -gt 10 ]; then
			rm -rf "${backup_dirs[@]:0:${#backup_dirs[@]}-10}" || echo "warning: could not prune old backups in $backups" >&2
		fi
		exit 0
	fi
	sleep 1
done

echo "the Go server did not answer" >&2
on_failure
