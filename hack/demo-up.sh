#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
export KUBECONFIG="$PWD/.state/kubeconfig"
mkdir -p .state bin
docker info >/dev/null
node_image="${NODE_IMAGE:-kindest/node:v1.34.8}"
if ! docker image inspect "$node_image" >/dev/null 2>&1; then
  docker pull "$node_image"
fi
if kind get clusters 2>/dev/null | grep -qx karpenter-nico; then
  kind export kubeconfig --name karpenter-nico --kubeconfig "$KUBECONFIG"
else
  kind create cluster --config config/kind.yaml --image "$node_image" --kubeconfig "$KUBECONFIG" --wait 120s
fi

# Simulator helper reuses a published artifact when available, otherwise the
# pinned simulator module. It writes an address reachable from the kind pods.
NODE_IMAGE="$node_image" bash hack/simulator-up.sh
sim_address="$(cat .state/simulator-address)"
if [[ -n "${PROVIDER_PREBUILT_BINARY:-}" ]]; then
  cp "$PROVIDER_PREBUILT_BINARY" bin/controller-linux
else
  go mod download
  CGO_ENABLED=0 GOOS=linux go build -trimpath -o bin/controller-linux ./cmd/controller
fi
docker cp karpenter-nico-control-plane:/etc/ssl/certs/ca-certificates.crt bin/ca-certificates.crt
docker build -t karpenter-provider-nico:local -f hack/Dockerfile.local bin
# Import directly: the installed kind loader cannot parse this node image's
# containerd v4 configuration. CRI unpacks the image when starting the pod.
docker save karpenter-provider-nico:local | \
  docker exec -i karpenter-nico-control-plane ctr --namespace k8s.io images import --all-platforms --no-unpack -

karpenter_crd_dir="${KARPENTER_CRD_DIR:-}"
if [[ -z "$karpenter_crd_dir" ]]; then
  karpenter_crd_dir="$(go list -m -f '{{.Dir}}' sigs.k8s.io/karpenter)/pkg/apis/crds"
fi
kubectl apply --server-side -f "$karpenter_crd_dir/"
kubectl apply -f config/crds/
kubectl apply -f config/controller.yaml

# The controller reads just this named Secret through an uncached API reader.
# Worker joins use the control-plane Docker address, not the host kubeconfig.
join_command="$(docker exec karpenter-nico-control-plane kubeadm token create --ttl 24h --print-join-command)"
read -r -a join_args <<< "$join_command"
endpoint="${join_args[2]}"
token=""
ca_hash=""
for ((i=0; i<${#join_args[@]}; i++)); do
  case "${join_args[$i]}" in
    --token) token="${join_args[$((i+1))]}" ;;
    --discovery-token-ca-cert-hash) ca_hash="${join_args[$((i+1))]}" ;;
  esac
done
test -n "$token" && test -n "$ca_hash"
# kubeadm discovery needs the bootstrap signer's asynchronous ConfigMap update.
for ((attempt=0; attempt<60; attempt++)); do
  signature="$(kubectl -n kube-public get configmap cluster-info -o "jsonpath={.data.jws-kubeconfig-${token%%.*}}")"
  if [[ -n "$signature" ]]; then break; fi
  if ((attempt == 59)); then
    echo 'The control plane has not signed the new bootstrap token; check kube-controller-manager.' >&2
    exit 1
  fi
  sleep 1
done
kubectl create secret generic worker-bootstrap -n karpenter \
  --from-literal="endpoint=$endpoint" --from-literal="token=$token" \
  --from-literal="caCertHash=$ca_hash" --dry-run=client -o yaml | kubectl apply -f -
kubectl create secret generic nico-credentials -n karpenter \
  --from-literal=token=local-simulator-only --dry-run=client -o yaml | kubectl apply -f -
cat <<EOF | kubectl apply -f -
apiVersion: v1
kind: Service
metadata:
  name: nico-sim
  namespace: karpenter
spec:
  ports:
    - {name: http, port: 18080, targetPort: 18080}
---
apiVersion: discovery.k8s.io/v1
kind: EndpointSlice
metadata:
  name: nico-sim
  namespace: karpenter
  labels:
    kubernetes.io/service-name: nico-sim
addressType: IPv4
ports:
  - {name: http, protocol: TCP, port: 18080}
endpoints:
  - addresses: ["$sim_address"]
    conditions: {ready: true}
EOF
architecture="$(docker info --format '{{.Architecture}}')"
case "$architecture" in
  aarch64|arm64) architecture=arm64 ;;
  x86_64|amd64) architecture=amd64 ;;
  *) echo "Unsupported Docker architecture: $architecture" >&2; exit 1 ;;
esac
sed "s/arm64/$architecture/g" config/demo/nodepool.yaml | kubectl apply -f -
kubectl rollout restart deployment/karpenter -n karpenter
kubectl rollout status deployment/karpenter -n karpenter --timeout=180s
kubectl wait niconodeclass/simulator --for=condition=Ready --timeout=120s
kubectl wait nodepool/nico --for=condition=Ready --timeout=120s
echo 'Ready. Run make demo-verify to exercise scale-up and scale-down.'
