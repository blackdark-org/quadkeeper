#!/usr/bin/env bash
# Runs the end-to-end tests as root and as a rootless user, in a container with systemd and Podman.
# Arguments go to the test program, for example: -test.run Install
set -euo pipefail
cd "$(dirname "$0")/.."

name="quadkeeper-e2e-$$"
bin=$(mktemp -d)
cleanup() {
  docker rm --force --volumes "$name" >/dev/null 2>&1 || true
  rm -rf "$bin"
}
trap cleanup EXIT

export GOOS=linux CGO_ENABLED=0
GOARCH=$(docker version --format '{{.Server.Arch}}')
export GOARCH
go build -o "$bin/quadkeeper" ./cmd/quadkeeper &
build=$!
go test -c -tags e2e -o "$bin/e2e.test" ./e2e &
compile=$!
docker build --quiet --tag quadkeeper-e2e e2e >/dev/null
wait "$build"
wait "$compile"
chmod -R a+rX "$bin"

docker run --detach --name "$name" --privileged --cgroupns=private --tmpfs /run --tmpfs /tmp quadkeeper-e2e >/dev/null
docker cp --quiet "$bin/." "$name:/usr/local/bin/"
# Fails when some unit failed to start, which does not matter here.
docker exec "$name" systemctl is-system-running --wait >/dev/null || true

docker exec --user home --workdir /home/home "$name" e2e.test -test.v "$@" >"$bin/rootless.log" 2>&1 &
rootless=$!
status=0
docker exec "$name" e2e.test -test.v "$@" >"$bin/root.log" 2>&1 || status=1
wait "$rootless" || status=1
for mode in root rootless; do
  sed "s/^/[$mode] /" "$bin/$mode.log"
done
exit "$status"
