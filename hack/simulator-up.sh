#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
project_dir="$PWD"
state_dir="$project_dir/.state/simulator"
binary="$project_dir/.state/nico-sim-linux"
container_name=karpenter-nico-sim
image_name=karpenter-nico-sim:local
build_dir="$project_dir/.state/simulator-build"
socket_path="${DOCKER_SOCKET_PATH:-/var/run/docker.sock}"
host_port="${NICO_SIM_PORT:-18080}"
mkdir -p "$state_dir"
node_image="${NODE_IMAGE:-kindest/node:v1.34.8}"
docker image inspect "$node_image" >/dev/null

# Build only the pinned public simulator module. This does not build the
# management plane or agent, or require VM images or cloud resources.
if [[ -n "${NICO_SIM_PREBUILT_DIR:-}" ]]; then
  module_dir="$NICO_SIM_PREBUILT_DIR"
elif [[ -n "${NKE_REPO:-}" ]]; then
  source_dir="$NKE_REPO"
elif [[ -f "$project_dir/research/nke/controller/nico-sim/go.mod" ]]; then
  source_dir="$project_dir/research/nke"
else
  source_dir="$project_dir/.state/nke"
  if [[ ! -d "$source_dir/.git" ]]; then
    git clone --depth 1 --branch v0.21.0 --filter=blob:none --sparse https://github.com/NVIDIA/nke.git "$source_dir"
    git -C "$source_dir" sparse-checkout set controller/nico-sim
  fi
fi
if [[ -z "${NICO_SIM_PREBUILT_DIR:-}" ]]; then
  source_dir="$(cd "$source_dir" && pwd)"
  module_dir="$source_dir/controller/nico-sim"
  test -f "$module_dir/go.mod"
fi

# Retire the earlier host-process experiment without touching other processes.
if [[ -f "$state_dir/pid" ]]; then
  simulator_pid="$(cat "$state_dir/pid")"
  if [[ "$simulator_pid" =~ ^[0-9]+$ ]] && kill -0 "$simulator_pid" 2>/dev/null; then
    if ps -p "$simulator_pid" -o command= | grep -Fq "$project_dir/.state/nico-sim"; then
      kill "$simulator_pid"
      for ((attempt=0; attempt<20; attempt++)); do
        if ! kill -0 "$simulator_pid" 2>/dev/null; then break; fi
        sleep 1
      done
    else
      echo 'Recorded simulator PID belongs to another process; refusing to reuse it.' >&2
      exit 1
    fi
  fi
fi

# Cross-compile a static Linux simulator for the Docker daemon's architecture.
# The scratch image needs no registry downloads.
mkdir -p "$build_dir/tmp"
if [[ -n "${NICO_SIM_PREBUILT_DIR:-}" ]]; then
  cp "$module_dir/nico-sim-linux" "$build_dir/nico-sim"
  cp "$module_dir/default-seed.yaml" "$module_dir/docker" "$build_dir/"
  cp -R "$module_dir/ui" "$build_dir/"
else
architecture="$(docker info --format '{{.Architecture}}')"
case "$architecture" in
  aarch64|arm64) go_arch=arm64; zig_target=aarch64-linux-musl ;;
  x86_64|amd64) go_arch=amd64; zig_target=x86_64-linux-musl ;;
  *) echo "Unsupported Docker architecture: $architecture" >&2; exit 1 ;;
esac
command -v zig >/dev/null
(cd "$module_dir" && GOWORK=off CGO_ENABLED=1 GOOS=linux GOARCH="$go_arch" \
  CC="zig cc -target $zig_target" go build -tags 'netgo osusergo' \
  -ldflags '-linkmode external -extldflags -static' -o "$binary" ./cmd/nico-sim)
cp "$binary" "$build_dir/nico-sim"
cp "$module_dir/internal/seed/default-seed.yaml" "$build_dir/default-seed.yaml"
cp -R "$module_dir/ui" "$build_dir/"
# Docker's published static CLI runs in scratch. Colima's packaged CLI needs
# its VM's dynamic loader, so mounting that binary alone is insufficient.
if [[ ! -f "$build_dir/docker" ]]; then
  archive="$project_dir/.state/docker-cli-$go_arch.tgz"
  if [[ ! -f "$archive" ]]; then
    curl --fail --location --retry 2 --max-time 180 \
      "https://download.docker.com/linux/static/stable/${zig_target%%-linux-musl}/docker-27.5.1.tgz" \
      --output "$archive.partial"
    mv "$archive.partial" "$archive"
  fi
  tar -xzf "$archive" -C "$build_dir" --strip-components=1 docker/docker
fi
fi
docker build -t "$image_name" -f hack/Dockerfile.nico-sim "$build_dir"

if docker container inspect "$container_name" >/dev/null 2>&1; then
  owner="$(docker inspect --format '{{index .Config.Labels "karpenter.nico/owner"}}' "$container_name")"
  if [[ "$owner" != karpenter-nico ]]; then
    echo 'Simulator container name belongs to another owner; refusing to modify it.' >&2
    exit 1
  fi
  existing_image="$(docker inspect --format '{{.Image}}' "$container_name")"
  current_image="$(docker image inspect --format '{{.Id}}' "$image_name")"
  existing_port="$(docker inspect --format '{{(index (index .HostConfig.PortBindings "18080/tcp") 0).HostPort}}' "$container_name")"
  existing_socket="$(docker inspect --format '{{range .Mounts}}{{if eq .Destination "/var/run/docker.sock"}}{{.Source}}{{end}}{{end}}' "$container_name")"
  if [[ "$existing_image" != "$current_image" || "$existing_port" != "$host_port" || "$existing_socket" != "$socket_path" ]]; then
    docker rm -f "$container_name" >/dev/null
  fi
fi
if docker container inspect "$container_name" >/dev/null 2>&1; then
  docker start "$container_name" >/dev/null
else
  docker run -d --name "$container_name" --label karpenter.nico/owner=karpenter-nico \
    --network kind --publish "127.0.0.1:$host_port:18080" \
    --mount "type=bind,source=$state_dir,target=/state" \
    --mount "type=bind,source=$socket_path,target=/var/run/docker.sock" \
    --env "NICO_CONTAINERS_NODE_IMAGE=$node_image" "$image_name" >/dev/null
fi
for ((attempt=0; attempt<30; attempt++)); do
  if curl --noproxy '*' --silent --fail --max-time 2 "http://127.0.0.1:$host_port/healthz" >/dev/null; then break; fi
  if ((attempt == 29)); then
    docker logs --tail 40 "$container_name" >&2
    echo 'NICO-SIM failed to become healthy.' >&2
    exit 1
  fi
  sleep 1
done

address="$(docker inspect --format '{{(index .NetworkSettings.Networks "kind").IPAddress}}' "$container_name")"
test -n "$address"
# Simulator and kind control plane share the same Docker network.
docker exec karpenter-nico-control-plane curl --noproxy '*' --silent --fail --max-time 5 "http://$address:18080/healthz" >/dev/null
printf '%s\n' "$address" >"$project_dir/.state/simulator-address"
printf '%s\n' "http://127.0.0.1:$host_port" >"$project_dir/.state/simulator-url"
echo "NICO-SIM is healthy at http://$address:18080 from kind."
