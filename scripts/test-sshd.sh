#!/usr/bin/env bash
# Runs the agmsg SSH integration tests against a real sshd in a Docker
# container (issue #537): build the image, start it on a random loopback
# port with a throwaway client key, run the tests, and remove the container.
set -euo pipefail

image=panemux-test-sshd
context=internal/agmsg/testdata/sshd
container=
tmp=$(mktemp -d "${TMPDIR:-/tmp}/panemux-test-sshd.XXXXXX") || exit 1
cleanup() {
  if [ -n "$container" ]; then
    docker rm -f "$container" >/dev/null 2>&1 || true
  fi
  rm -rf -- "$tmp"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

command -v docker >/dev/null 2>&1 || { echo 'test-sshd: docker is required' >&2; exit 1; }
docker build -q -t "$image" "$context" >/dev/null
ssh-keygen -q -t ed25519 -N '' -C panemux-test-sshd -f "$tmp/id_ed25519"
container=$(docker run -d -p 127.0.0.1::2222 -e AUTHORIZED_KEY="$(cat "$tmp/id_ed25519.pub")" "$image")

ready=
for _ in $(seq 100); do
  logs=$(docker logs "$container" 2>&1 || true)
  case "$logs" in
    *'Server listening'*)
      ready=1
      break
      ;;
  esac
  sleep 0.1
done
if [ -z "$ready" ]; then
  docker logs "$container" >&2 || true
  echo 'test-sshd: sshd did not start' >&2
  exit 1
fi

port=$(docker port "$container" 2222/tcp | awk -F: 'NR == 1 { print $NF }')
hostkey=$(docker exec "$container" cat /etc/ssh/ssh_host_ed25519_key.pub | cut -d ' ' -f 1,2)
printf '[127.0.0.1]:%s %s\n' "$port" "$hostkey" > "$tmp/known_hosts"

export PANEMUX_SSHD_ADDR="127.0.0.1:$port"
export PANEMUX_SSHD_USER=agent
export PANEMUX_SSHD_KEY="$tmp/id_ed25519"
export PANEMUX_SSHD_KNOWN_HOSTS="$tmp/known_hosts"

go test -count=1 -timeout 4m -race -v -run '^TestSSHDRelay' ./cmd/panemux/
go test -count=1 -timeout 2m -race -v -run '^TestSSHD' ./internal/agmsg/
go test -count=1 -timeout 2m -race -v -run '^TestSSHDRemoteWorkdirOpenHomeFilesIgnoresRCBanner$' ./internal/session/
go test -count=1 -timeout 2m -race -v -run '^TestSSHDAgyCollectionPrefilterUsesPanemuxCacheLocation$' ./internal/adapters/drivers/agy/
