# Five-minute NICo provider demo

The demonstration runs Karpenter and the NICo provider as a Deployment on
the kind control-plane node. They provision and delete workers through a
separate NICo-SIM Docker container. Those workers join the same Kubernetes
cluster and run real kubelets and pods. This
is a CPU lifecycle POC; physical NICo hardware, GPUs and NVKE integration
have not been validated.

```text
kind control plane: Karpenter + NICo provider  -->  NICo-SIM API
             ^                                         |
             | joins this Kubernetes cluster           | creates/deletes
             +----------- worker container <-----------+
```

## Before presenting

From the repository root, prepare the existing environment once:

```sh
export KUBECONFIG="$PWD/.state/kubeconfig"
bash hack/demo-up.sh
test "$(kubectl config current-context)" = kind-karpenter-nico
kubectl -n karpenter rollout status deployment/karpenter --timeout=120s
kubectl get nodepool/nico niconodeclass/simulator
```

`demo-up` refreshes the 24-hour worker join token. Keep Docker/Colima
running. Have a second terminal in the same repository with the same
`KUBECONFIG` export. Start with no demo worker or NodeClaim; an earlier
`bash hack/demo-verify.sh` leaves that baseline after its scale-down check.

## 0:00 — Explain the ownership boundary

“Karpenter makes the scheduling and worker lifecycle decisions. Our
provider translates them into NICo API calls. NICo-SIM creates the worker
container, then kubeadm and kubelet join it to the kind control plane.”

```sh
kubectl get nodes
kubectl get nodeclaims
docker ps --filter label=karpenter.nico.nvidia.com/cluster=karpenter-nico
```

Expect the control-plane Node, no worker NodeClaims and no owned worker
containers. The simulator itself runs separately as `karpenter-nico-sim`.

## 0:45 — Ask for capacity through an ordinary workload

In the first terminal:

```sh
kubectl -n default apply -f config/demo/workload.yaml
kubectl -n default get pods -l app=inflate -o wide --watch
```

In the second terminal, run these snapshots as the pods start:

```sh
kubectl get nodeclaims
kubectl get nodes -o wide
```

“These two pods select `workload=nico-demo`. The control plane does not
match. Karpenter observes pending pods and creates a NodeClaim; the NICo
provider allocates a matching worker.”

Wait for both pods to be Running, then stop the watch with Ctrl-C. The
previous local run reached worker Ready about 18 seconds after NodeClaim
creation; allow up to a few minutes rather than promising that timing.

## 2:00 — Show the infrastructure and identity

```sh
kubectl -n default rollout status deployment/inflate --timeout=300s
python3 hack/check-lifecycle.py up
cat .state/evidence/instances-up.json
docker ps --filter label=karpenter.nico.nvidia.com/cluster=karpenter-nico \
  --format 'table {{.Names}}\t{{.Status}}'
kubectl get nodes -l karpenter.sh/nodepool=nico \
  -o custom-columns=NAME:.metadata.name,PROVIDER-ID:.spec.providerID
```

“The checker matches the NICo instance to its NodeClaim and Ready Node.
This is an actual worker container created through the NICo-compatible
API, with both pods scheduled onto it.”

## 3:00 — Remove demand and watch Karpenter release capacity

```sh
kubectl -n default scale deployment/inflate --replicas=0
kubectl get nodeclaims --watch
```

“The NodePool uses empty-node consolidation with a 15-second delay. Once
the worker is empty, Karpenter drains and deletes it through the provider.”

When the NodeClaim disappears, stop the watch with Ctrl-C and check all
three systems:

```sh
python3 hack/check-lifecycle.py down
kubectl get nodes
docker ps -a --filter label=karpenter.nico.nvidia.com/cluster=karpenter-nico
```

Expect only the control-plane Node and no owned worker containers. If
cleanup is still finishing, wait a few seconds and rerun the checker.

## 4:15 — Show the small provider surface and next step

Open these files:

- [`cmd/controller/main.go`](../cmd/controller/main.go): imports and wires
  upstream Karpenter controllers.
- [`pkg/cloudprovider/cloudprovider.go`](../pkg/cloudprovider/cloudprovider.go):
  instance offerings, create/get/list/delete and ownership recovery.
- [`pkg/nico/client.go`](../pkg/nico/client.go): NICo REST calls.
- [`pkg/bootstrap/bootstrap.go`](../pkg/bootstrap/bootstrap.go): worker join
  configuration for this standalone POC.

"The provider is roughly 800 physical lines of production Go, including the
NodeClass, readiness controller and bootstrap. Scheduling, NodeClaim
lifecycle and disruption come from upstream Karpenter; the simulator is
also reused. This measures POC code size, not production integration effort.”

“The next trial keeps NVKE/CAPI in charge of control-plane nodes and gives
Karpenter exclusive ownership of a worker set. We can connect bootstrap to
NVKE's existing node-agent join machinery. The direct kubeadm path here is
a POC choice; Karpenter does not require removing the agent.”

## Optional: demonstrate controller restart before scale-down

After the `up` check, while both pods are running:

```sh
cp .state/evidence/instances-up.json .state/evidence/instances-before-restart.json
kubectl -n karpenter rollout restart deployment/karpenter
kubectl -n karpenter rollout status deployment/karpenter --timeout=120s
python3 hack/check-lifecycle.py up
cmp .state/evidence/instances-before-restart.json .state/evidence/instances-up.json
```

A silent `cmp` confirms the same NICo instance survived the controller
restart. Then continue with scale-down.

For a fully scripted rehearsal, use `bash hack/demo-verify.sh`. If a step stalls,
`bash hack/demo-status.sh` prints cluster, controller and worker diagnostics.
Use `bash hack/demo-down.sh` only when finished with the environment; it removes
the dedicated control-plane cluster and simulator as well as the workers.
