#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
export KUBECONFIG="$PWD/.state/kubeconfig"
if kind get clusters 2>/dev/null | grep -qx karpenter-nico; then
  kubectl delete deployment/inflate --ignore-not-found
  # Karpenter finalizers drain and delete the provider's workers first.
  kubectl delete nodepool/nico --ignore-not-found --timeout=180s
  kind delete cluster --name karpenter-nico --kubeconfig "$KUBECONFIG"
fi
bash hack/simulator-down.sh
echo 'POC stopped. Local images, source checkouts and evidence remain available.'
