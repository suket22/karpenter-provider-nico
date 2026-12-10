#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
export KUBECONFIG="$PWD/.state/kubeconfig"
mkdir -p .state/evidence
kubectl apply -f config/demo/workload.yaml
kubectl rollout status deployment/inflate --timeout=300s
kubectl wait node -l karpenter.sh/nodepool=nico --for=condition=Ready --timeout=180s
kubectl get nodes -o wide | tee .state/evidence/nodes.txt
kubectl get nodeclaims -o yaml > .state/evidence/nodeclaims.yaml
kubectl get pods -l app=inflate -o wide | tee .state/evidence/pods.txt
python3 hack/check-lifecycle.py up
cp .state/evidence/instances-up.json .state/evidence/instances-before-restart.json
kubectl logs -n karpenter deployment/karpenter > .state/evidence/controller-scale-up.log
echo 'Restarting the controller to verify instance rediscovery.'
kubectl rollout restart deployment/karpenter -n karpenter
kubectl rollout status deployment/karpenter -n karpenter --timeout=120s
python3 hack/check-lifecycle.py up
cmp .state/evidence/instances-before-restart.json .state/evidence/instances-up.json
kubectl logs -n karpenter deployment/karpenter > .state/evidence/controller.log
echo 'Scale-up verified. Scaling workload to zero and waiting for empty-node consolidation.'
kubectl scale deployment/inflate --replicas=0
for ((attempt=0; attempt<120; attempt++)); do
  claims="$(kubectl get nodeclaims -l karpenter.sh/nodepool=nico -o name)"
  nodes="$(kubectl get nodes -l karpenter.sh/nodepool=nico -o name)"
  if [[ -z "$claims" && -z "$nodes" ]]; then
    if python3 hack/check-lifecycle.py down; then
      kubectl logs -n karpenter deployment/karpenter > .state/evidence/controller-after-scale-down.log
      echo 'Scale-down verified: NodeClaims, worker Nodes and NICo containers removed.'
      exit 0
    fi
  fi
  sleep 2
done
echo 'Timed out waiting for consolidation; inspect .state/evidence and controller logs.' >&2
exit 1
