#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
binary="$PWD/.state/nico-sim"
pid_file="$PWD/.state/simulator/pid"
container_name=karpenter-nico-sim
if docker container inspect "$container_name" >/dev/null 2>&1; then
  owner="$(docker inspect --format '{{index .Config.Labels "karpenter.nico/owner"}}' "$container_name")"
  if [[ "$owner" != karpenter-nico ]]; then
    echo 'Simulator container belongs to another owner; refusing to stop it.' >&2
    exit 1
  fi
  docker stop "$container_name" >/dev/null
fi
if [[ ! -f "$pid_file" ]]; then
  echo 'NICO-SIM stopped. Its state remains in .state/simulator.'
  exit 0
fi
simulator_pid="$(cat "$pid_file")"
if [[ ! "$simulator_pid" =~ ^[0-9]+$ ]]; then
  echo 'Invalid simulator PID file; refusing to stop a process.' >&2
  exit 1
fi
if kill -0 "$simulator_pid" 2>/dev/null; then
  if ! ps -p "$simulator_pid" -o command= | grep -Fq "$binary"; then
    echo 'Recorded PID belongs to another process; refusing to stop it.' >&2
    exit 1
  fi
  kill "$simulator_pid"
fi
echo 'NICO-SIM stopped. Its state and logs remain in .state/simulator.'
