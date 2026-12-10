# Karpenter provider for NICo

[![Tests](https://github.com/suket22/karpenter-provider-nico/actions/workflows/test.yaml/badge.svg)](https://github.com/suket22/karpenter-provider-nico/actions/workflows/test.yaml)

A small proof-of-concept adapter connecting upstream
[Karpenter](https://github.com/kubernetes-sigs/karpenter) to
[NVIDIA Infra Controller (NICo)](https://github.com/NVIDIA/infra-controller-rest)
for Kubernetes worker capacity. The demonstrated backend is NICo-SIM;
deployment against a real NICo service has not been validated.

The provider imports Karpenter's scheduling, NodeClaim lifecycle and
disruption controllers. It adds a `NICoNodeClass`, a NICo REST adapter and
worker bootstrap. It does not require a Karpenter fork or CAPI.

The local demonstration uses a kind control plane and the open-source
[NICo-SIM container backend](https://github.com/dsx-ai-factory/nvke/tree/33fb71b2f4224b470ebc628a9165fc4b92870406/controller/nico-sim).
Simulated instances are real Docker containers running kubelet; the provider
does not create synthetic Kubernetes Nodes or mark them Ready.

```mermaid
flowchart LR
    subgraph Cluster["kind Kubernetes cluster"]
        Pods["Workload pods"] -->|Need capacity| Karpenter["Upstream Karpenter + NICo provider"]
        Worker["Dynamic worker"] -->|Runs| Pods
    end
    Karpenter -->|NICo REST API| Simulator["NICo-SIM"]
    Simulator -->|Creates / deletes container| Worker
```

## Status

The CPU worker POC works end to end on kind with NICo-SIM: pending pods
trigger a real worker, workloads run, controller restart preserves the
instance, and empty-node consolidation removes it. Focused tests and
native/Linux provider builds also pass. The lifecycle has passed on
macOS/arm64 with Colima and on a second Linux/AMD64 Docker host. See
[demo results](docs/demo-results.md) for the executed checks and
[the design](docs/design.md) for research, scope and NVKE integration notes.

## Build

Use Go 1.26.4 or newer and access to public Go modules. Karpenter is pinned
to `v1.13.0`. The controller is a static Go binary; it does not need CGO.

```sh
make test
make build
```

The controller binary is written to `bin/controller`.

## Local demonstration

For a live presentation, use the [five-minute demo runbook](docs/demo-runbook.md).

Install Docker, Go 1.26.5, kind, kubectl, Git, Make, Python 3 and curl.
The simulator source build also uses Zig as its C compiler:
NICo-SIM requires CGO, while the provider does not. On macOS, start Docker
through Colima before running the targets. Public source repositories and
Go modules must be reachable; the kind node image must be cached or pullable.
The scripts use a dedicated kind cluster named `karpenter-nico` and store
its kubeconfig and local state in the Git-ignored `.state/` directory.

```sh
make demo-up       # prepare simulator, provider and a CPU NodePool
make demo-verify   # run workload, capture evidence, then exercise scale-down
make demo-down     # remove this POC's workers, cluster and simulator
```

`demo-up` builds the provider and creates or reuses the dedicated cluster.
The control plane and workers use the same `kindest/node:v1.34.8` image and
Docker daemon; `NODE_IMAGE` can
override that image. The scripts select the Docker daemon's architecture.

The runner reuses cached node images and builds a small provider image from
the host's static Linux binary and an existing CA bundle. NICo-SIM is built
from its module alone, using public source at the pinned revision; it does
not build NVKE, its management plane or the node agent. The simulator runs
on the Docker `kind` network with socket access. Setup downloads Docker's
official static CLI bundle (`27.5.1`) once and caches it locally, so that
download needs network access even when the node image is already cached.
No published simulator release artifact is required. The provider image is
imported directly into the kind node's containerd; the scripts handle this.

The same runner can execute on another Docker host. Run it from a checkout
on that host, using that host's Docker daemon and `.state/kubeconfig`.
Prepared assets can replace source builds; both binaries and the static
Docker CLI must target the daemon's Linux architecture.

| Optional environment variable | Purpose |
| --- | --- |
| `DOCKER_SOCKET_PATH` | Daemon-visible socket to mount into the simulator; default `/var/run/docker.sock`. |
| `NICO_SIM_PORT` | Host loopback port for the simulator API; default `18080`. Its container port remains `18080`. |
| `NICO_SIM_PREBUILT_DIR` | Directory containing `nico-sim-linux`, `default-seed.yaml`, a static `docker` CLI and `ui/`; skips the simulator source build. |
| `PROVIDER_PREBUILT_BINARY` | Static Linux controller binary; skips the provider Go build. |
| `KARPENTER_CRD_DIR` | Directory of upstream Karpenter `v1.13.0` CRD YAML files; skips locating them through the local Go module cache. |

Providing all three asset overrides removes the Go/Zig source-build steps
from the runner. Docker, kind, kubectl, Python 3 and the shell utilities are
still needed on the demo host. This contract does not provision a remote
host or configure access to one.

Setup creates local NICo credentials and a kubeadm bootstrap token with a
24-hour lifetime. Rerun `make demo-up` to refresh an expired join token.
For manual inspection, use `kubectl --kubeconfig .state/kubeconfig ...`.
`demo-verify` saves evidence under `.state/evidence/` and scales the demo
workload to zero. Cleanup preserves evidence, source checkouts and local
images, and leaves Colima running.

The verified lifecycle is:

1. Workload pods cannot schedule because no matching worker exists.
2. Karpenter creates a NodeClaim; the provider calls NICo-SIM to create an
   instance, and NICo-SIM starts a worker container.
3. The worker joins kind, reports Ready with the matching provider ID, and
   runs the pods.
4. After workload removal, Karpenter deletes the empty worker through the
   provider and NICo-SIM removes its container.

`demo-verify` also restarts the controller while the workload runs and
rechecks the existing instance. `bash hack/demo-run.sh` runs setup and
verification together, collecting diagnostics if a step fails.

## Provider configuration

`NICoNodeClass` describes one NICo instance type, architecture, explicit
CPU/memory/pod capacity, site, VPC, subnet, optional iPXE script and SSH key
groups. It references a Kubernetes Secret containing `endpoint`, `token`
and `caCertHash` for kubeadm worker discovery. See
[the example NodeClass and NodePool](config/demo/nodepool.yaml).

The controller reads `CLUSTER_NAME`, `NICO_ENDPOINT`, `NICO_ORG_ID` and
`NICO_TOKEN` from its environment. `NICO_API_NAME` optionally selects
`carbide` (default) or `forge`; `NICO_REQUEST_TIMEOUT` overrides the request
timeout. The deployment reads the NICo token from a Secret. Credentials and
generated kubeconfigs belong outside Git.

Instances carry cluster and NodeClaim ownership labels. The stable provider
ID is `nico://<site-id>/<nodeclaim-name>`; those labels map it to the actual
NICo instance UUID. Lookup after controller restart does not depend on an
in-memory instance cache. NodeClass launch settings are immutable; create a
new class to change them. Rotate bootstrap credentials by updating the referenced
Secret contents.

## Upstream provider pattern

The public [AWS provider implementation](https://github.com/aws/karpenter-provider-aws/blob/2be95547983a8948b7172aa66bf92c905fbbf001/pkg/cloudprovider/cloudprovider.go)
uses the same Karpenter `CloudProvider` boundary: instance offerings,
create/get/list/delete, supported NodeClasses, drift and repair policies.
This POC implements that boundary for NICo and reuses upstream scheduling
and lifecycle controllers. It does not port the AWS infrastructure
implementation; the initial NICo scope is one configured CPU flavor,
with drift and hardware repair deferred.

## Scope and NVKE integration

This POC uses one configured CPU flavor per NodeClass and on-demand capacity.
Capacity comes from the NodeClass; the relative scheduling price is not a
NICo billing price. Drift detection, hardware repair, GPU resources and
NVLink/InfiniBand allocation are outside this experiment.

The controller accepts a configurable NICo endpoint, organization and
NodeClass network settings. The demo scripts and lifecycle checker use the
simulator's seeded IDs and local credentials. Real NICo authentication,
inventory, image boot and worker registration still need a deployment trial.

Direct kubeadm cloud-init is the bootstrap strategy for this standalone
demonstration. Karpenter replaces worker capacity orchestration; it does not
inherently replace NVKE's node agent. A later NVKE integration can reuse the
agent's existing join machinery and identity flow. NVKE/CAPI can retain
control-plane ownership while Karpenter exclusively manages its own workers.

The next NVKE milestone is to connect this provider's worker bootstrap to
NVKE's existing agent join machinery, supplying the selected image, network
and trusted join configuration. Keep one dedicated Karpenter-owned worker
set alongside NVKE-managed control-plane nodes, then repeat the same
scale-up/restart/scale-down proof on an NVKE workload cluster.
