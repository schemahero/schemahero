#!/usr/bin/env bash
set -euo pipefail

version=$1
spec=$2
test_name=$3
cli=../../../../bin/kubectl-schemahero

# Keep each fixture isolated without building a new image for every test.
container=$(docker run -d -p 127.0.0.1::3306 \
    --tmpfs /var/lib/mysql \
    -e MYSQL_USER=schemahero -e MYSQL_PASSWORD=password \
    -e MYSQL_DATABASE=schemahero -e MYSQL_RANDOM_ROOT_PASSWORD=1 \
    -v "$PWD/fixtures.sql:/docker-entrypoint-initdb.d/fixtures.sql:ro" \
    "mysql:$version")
cleanup() {
    if (( $? != 0 )); then
        docker logs "$container" >&2 || true
    fi
    docker rm -fv "$container" >/dev/null || true
}
trap cleanup EXIT
port=$(docker port "$container" 3306/tcp)
uri="schemahero:password@tcp($port)/schemahero?tls=false"

# The temporary initialization server accepts socket connections before
# fixtures are loaded. Only the final server listens on TCP.
deadline=$((SECONDS + 90))
until docker exec "$container" mysql --protocol=TCP -h127.0.0.1 \
    -uschemahero -ppassword schemahero -e 'SELECT 1' >/dev/null 2>&1; do
    if (( SECONDS >= deadline )) || [[ $(docker inspect -f '{{.State.Running}}' "$container") != true ]]; then
        echo "MySQL $version failed to start for $test_name" >&2
        exit 1
    fi
    sleep 1
done

echo "Verifying $test_name on MySQL $version"
"$cli" plan --seed-data --driver=mysql --uri="$uri" --spec-file "$spec" > out.sql
diff -B expect.sql out.sql
"$cli" apply --driver=mysql --uri="$uri" --ddl out.sql
bash ../../../check-plugin-leaks.sh
