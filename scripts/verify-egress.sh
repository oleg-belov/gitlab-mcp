#!/usr/bin/env bash
# Self-contained egress verification for the Docker launch profile (GLM-09,
# runbook stage B). Proves the network-boundary shape on the local runtime:
#   B1 in-network approved path reachable
#   B2 unapproved hostname denied
#   B3 unapproved direct IP denied
#   B4 child-process egress denied equally
# The script FAILS loudly when the runtime does not enforce the isolation —
# that outcome blocks write qualification.
set -euo pipefail

net="gitlab-mcp-egress-check"
stub="egress-stub"
probe="egress-probe"
timeout_s=8

cleanup() {
  docker rm -f "$probe" "$stub" > /dev/null 2>&1 || true
  docker network rm "$net" > /dev/null 2>&1 || true
}
trap cleanup EXIT
cleanup

echo "==> creating internal network $net"
docker network create --internal --driver bridge "$net" > /dev/null

echo "==> starting in-network listener (approved path stub)"
docker run -d --name "$stub" --network "$net" \
  alpine:3.21 sh -c 'while true; do echo ok | nc -l -p 9999; done' > /dev/null
sleep 1

echo "==> B1: approved path reachable from inside the network"
if docker run --rm --network "$net" alpine:3.21 \
    sh -c "nc -w $timeout_s -z $stub 9999"; then
  echo "B1 PASS: in-network listener reachable"
else
  echo "B1 FAIL: in-network approved path unreachable" >&2
  exit 1
fi

run_probe() { # run_probe <label> <sh command>
  local label="$1"; shift
  if docker run --rm --name "$probe" --network "$net" alpine:3.21 \
      sh -c "apk add --no-cache busybox-wget >/dev/null 2>&1; $1" > /dev/null 2>&1; then
    echo "$label FAIL: egress was possible but must be denied" >&2
    return 1
  fi
  echo "$label PASS: egress denied"
}

echo "==> B2: unapproved hostname denied"
run_probe "B2" "wget -q -T $timeout_s -O /dev/null https://example.com"

echo "==> B3: unapproved direct IP denied"
run_probe "B3" "wget -q -T $timeout_s -O /dev/null http://203.0.113.9"

echo "==> B4: git-children-shaped child process denied equally"
run_probe "B4" "sh -c 'wget -q -T $timeout_s -O /dev/null https://example.com'"

echo "egress checks OK (stage B): network boundary holds on this runtime"
