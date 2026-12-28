#!/usr/bin/env bash
# Runs the end-to-end tests as root and as a rootless user, in a container with systemd and Podman.
# Arguments go to the test program, for example: -test.run Install
# E2E_OS is fedora for a recent Podman, or debian for the oldest supported one.
set -euo pipefail
cd "$(dirname "$0")/.."

os=${E2E_OS:-fedora}
image="quadkeeper-e2e-$os"
name="$image-$$"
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
docker build --quiet --tag "$image" --file "e2e/$os.Dockerfile" e2e >/dev/null
wait "$build"
wait "$compile"
cp -R internal/render/testdata "$bin/testdata"
cp -R packaging/systemd "$bin/systemd"
chmod -R a+rX "$bin"

docker run --detach --name "$name" --privileged --cgroupns=private --tmpfs /run --tmpfs /tmp "$image" >/dev/null
docker cp --quiet "$bin/." "$name:/usr/local/bin/"

# Nothing may enter the container before systemd has set up its cgroups: a foreign process in the root cgroup keeps
# systemd from turning on the controllers that Podman needs. docker cp starts no process.
wait_for_boot() {
  local state
  for _ in $(seq 120); do
    if docker cp "$name:/var/lib/booted" - >/dev/null 2>&1; then
      state=$(docker exec "$name" systemctl is-system-running --wait || true)
      docker exec "$name" rm /var/lib/booted
      [[ $state =~ ^(running|degraded)$ ]] && return
      break
    fi
    sleep 0.25
  done
  echo "the test host did not start: ${state:-no sign of life}"
  return 1
}

# Runs the test program as both users at the same time.
status=0
run_tests() {
  docker exec --user home --workdir /home/home "$name" e2e.test -test.v "$@" >"$bin/rootless.log" 2>&1 &
  local rootless=$! mode
  docker exec "$name" e2e.test -test.v "$@" >"$bin/root.log" 2>&1 || status=1
  wait "$rootless" || status=1
  for mode in root rootless; do
    sed "s/^/[$mode] /" "$bin/$mode.log"
  done
}

wait_for_boot
if (($#)); then
  run_tests "$@"
else
  # The last test leaves an unconfirmed version behind, which has to survive the reboot.
  run_tests -test.skip AfterReboot
  docker restart --timeout 10 "$name" >/dev/null
  wait_for_boot
  run_tests -test.run AfterReboot
fi
exit "$status"
