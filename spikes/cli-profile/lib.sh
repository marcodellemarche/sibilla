# Shared helpers for the verify scripts. Sourced, not run.

# True once Postgres in container $1 accepts TCP on 127.0.0.1:5432 inside the
# container. The entrypoint's temporary init server answers only on the Unix
# socket, so only the final server passes this check.
pg_tcp_ready() {
	docker exec "$1" pg_isready -h 127.0.0.1 -p 5432 -U postgres -d postgres >/dev/null 2>&1
}

# Waits until pg_tcp_ready, for up to $2 seconds (default 60).
wait_for_pg() {
	local container="$1" timeout_s="${2:-60}"
	for _ in $(seq "$timeout_s"); do
		if pg_tcp_ready "$container"; then
			return 0
		fi
		sleep 1
	done
	return 1
}
