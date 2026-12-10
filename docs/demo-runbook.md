# NICo provider runbook

This environment runs Karpenter and the NICo provider on a kind control-plane
node. A separate NICo-SIM container provides the instance API and creates
worker containers. Each worker joins the same Kubernetes cluster through
kubeadm and runs ordinary pods.

```text
Pending pods -> Karpenter -> NICo provider -> NICo-SIM API
                  ^                              |
                  | worker joins kind            | creates/deletes
                  +-------- worker container <---+
```

The validated configuration uses CPU workers. Physical NICo hardware, GPUs
and NVKE integration have not been validated.

## Prepare the environment

From the repository root, with Docker running:

```sh
export KUBECONFIG="$PWD/.state/kubeconfig"
bash hack/demo-up.sh
test "$(kubectl config current-context)" = kind-karpenter-nico
kubectl -n karpenter rollout status deployment/karpenter --timeout=120s
kubectl get nodepool/nico niconodeclass/simulator
```

Both the NodePool and NICoNodeClass must be Ready. Setup refreshes the
24-hour worker join token. On a preconfigured host, retain its Docker socket
and prebuilt-asset environment variables when running these commands.

## Verify the baseline

```sh
kubectl get nodes
kubectl get nodeclaims
docker ps --filter label=karpenter.nico.nvidia.com/cluster=karpenter-nico
```

With the workload scaled to zero and consolidation complete, expect one
control-plane Node, no worker NodeClaims and no owned worker containers.
The simulator runs separately as `karpenter-nico-sim`.

## Create the workload

```sh
kubectl -n default apply -f config/demo/workload.yaml
kubectl -n default get pods -l app=inflate -o wide --watch
```

The two pods select `workload=nico-demo`, which the control plane does not
match. Karpenter creates a NodeClaim and the provider requests a NICo
instance. NICo-SIM starts a worker container; its kubelet registers with
the cluster and the pods become Running.

Use another terminal with the same kubeconfig to inspect provisioning:

```sh
kubectl get nodeclaims
kubectl get nodes -o wide
```

Stop watch commands with Ctrl-C once the expected state is reached.

## Verify worker registration

```sh
kubectl -n default rollout status deployment/inflate --timeout=300s
python3 hack/check-lifecycle.py up
cat .state/evidence/instances-up.json
docker ps --filter label=karpenter.nico.nvidia.com/cluster=karpenter-nico \
  --format 'table {{.Names}}\t{{.Status}}'
kubectl get nodes -l karpenter.sh/nodepool=nico \
  -o custom-columns=NAME:.metadata.name,PROVIDER-ID:.spec.providerID
```

The lifecycle checker verifies that each NodeClaim matches a Ready Node
and exactly one owned NICo instance. Both workload pods should run on the
worker.

## Verify controller restart recovery

With the workload still running:

```sh
cp .state/evidence/instances-up.json .state/evidence/instances-before-restart.json
kubectl -n karpenter rollout restart deployment/karpenter
kubectl -n karpenter rollout status deployment/karpenter --timeout=120s
python3 hack/check-lifecycle.py up
cmp .state/evidence/instances-before-restart.json .state/evidence/instances-up.json
```

A successful `cmp` produces no output and confirms that the NICo instance
identity is unchanged.

## Remove the workload

```sh
kubectl -n default scale deployment/inflate --replicas=0
kubectl get nodeclaims --watch
```

The NodePool uses empty-node consolidation with a 15-second delay. Once
the worker is empty, Karpenter drains it and requests instance deletion.
After the NodeClaim disappears, stop the watch and verify cleanup:

```sh
python3 hack/check-lifecycle.py down
kubectl get nodes
docker ps -a --filter label=karpenter.nico.nvidia.com/cluster=karpenter-nico
```

Expect only the control-plane Node. The worker NodeClaim, Kubernetes Node,
NICo instance and owned Docker worker container must all be absent. If
cleanup is still finishing, wait and rerun the checker.

## Automated verification and diagnostics

```sh
bash hack/demo-verify.sh
bash hack/demo-status.sh
```

The verification script performs scale-up, registration checks, controller
restart and scale-down, then leaves the workload at zero replicas.
Evidence is saved under `.state/evidence/`. The status script prints
cluster, controller and worker diagnostics.

## Teardown

```sh
bash hack/demo-down.sh
```

Teardown removes the dedicated kind cluster and simulator as well as its
workers. Local images, source checkouts and evidence remain available.
