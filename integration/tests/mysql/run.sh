#!/usr/bin/env bash
set -euo pipefail

version=$1
spec=$2
test_name=$3
fixture=${PWD##*/}
cli=../../../../bin/kubectl-schemahero

report_dir=${SCHEMAHERO_CI_TIMINGS_DIR:-}
if [[ -n $report_dir ]]; then
    mkdir -p "$report_dir"
fi

# Bash writes the elapsed time to the report and leaves the command's stderr
# on the original descriptor. Preserve the command's exit status.
measure() {
    local phase=$1
    shift
    if [[ -z $report_dir ]]; then
        "$@"
        return
    fi
    local TIMEFORMAT
    TIMEFORMAT=$(printf '%s\t%s\t%%3R' "$fixture" "$phase")
    local status=0
    { time "$@" 2>&3; } 3>&2 2>>"$report_dir/phases.tsv" || status=$?
    return "$status"
}

container=
cleanup() {
    local status=$?
    [[ -n $container ]] || return
    if (( status != 0 )); then
        docker logs "$container" >&2 || true
    fi
    docker rm -fv "$container" >/dev/null || true
}
trap cleanup EXIT

start_container() {
    # Keep each fixture isolated without building a new image for every test.
    container=$(docker run -d -p 127.0.0.1::3306 \
        --tmpfs /var/lib/mysql \
        -e MYSQL_USER=schemahero -e MYSQL_PASSWORD=password \
        -e MYSQL_DATABASE=schemahero -e MYSQL_RANDOM_ROOT_PASSWORD=1 \
        -v "$PWD/fixtures.sql:/docker-entrypoint-initdb.d/fixtures.sql:ro" \
        "mysql:$version") || return
    port=$(docker port "$container" 3306/tcp) || return
    uri="schemahero:password@tcp($port)/schemahero?tls=false"
}

wait_for_mysql() {
    # The temporary initialization server accepts socket connections before
    # fixtures are loaded. Only the final server listens on TCP.
    deadline=$((SECONDS + 90))
    until docker exec "$container" mysql --protocol=TCP -h127.0.0.1 \
        -uschemahero -ppassword schemahero -e 'SELECT 1' >/dev/null 2>&1; do
        if (( SECONDS >= deadline )) || [[ $(docker inspect -f '{{.State.Running}}' "$container") != true ]]; then
            echo "MySQL $version failed to start for $test_name" >&2
            return 1
        fi
        sleep 1
    done
}

plan() {
    if [[ -z $report_dir ]]; then
        "$cli" plan --seed-data --driver=mysql --uri="$uri" --spec-file "$spec" > out.sql
        return
    fi
    local status=0
    "$cli" plan --timings --seed-data --driver=mysql --uri="$uri" --spec-file "$spec" \
        > out.sql 2>"$report_dir/$fixture.stderr" || status=$?
    cat "$report_dir/$fixture.stderr" >&2 || return
    sed -n 's/^schemahero-timings //p' "$report_dir/$fixture.stderr" > "$report_dir/$fixture.json" || return
    rm "$report_dir/$fixture.stderr" || return
    return "$status"
}

measure container_start start_container
measure mysql_ready wait_for_mysql
echo "Verifying $test_name on MySQL $version"
measure plan plan
diff -B expect.sql out.sql
measure apply "$cli" apply --driver=mysql --uri="$uri" --ddl out.sql
bash ../../../check-plugin-leaks.sh
