#!/usr/bin/env bash
set -u
cd "$(dirname "$0")/.."
export KUBECONFIG="$PWD/.state/kubeconfig"
kubectl get nodes -o wide
kubectl get pods -A -o wide
kubectl get nodepool/nico niconodeclass/simulator -o yaml
kubectl get nodeclaims -o yaml
kubectl logs -n karpenter deployment/karpenter --tail=80
kubectl get events -A --sort-by=.lastTimestamp | tail -n 25
docker logs --tail=50 karpenter-nico-sim
for worker in $(docker ps -q --filter label=karpenter.nico.nvidia.com/cluster=karpenter-nico); do
  docker exec "$worker" tail -n 60 /var/log/karpenter-bootstrap.log
done
