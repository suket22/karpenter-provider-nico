# NICo provider for Karpenter: POC design

## Goal and boundaries

Demonstrate that upstream Karpenter can provision and remove worker nodes by
calling NICo directly. The first demonstration uses a kind control plane and
real NICo-SIM container instances that run kubelet and schedule ordinary pods.
It does not install NVKE or CAPI. A successful simulation establishes the
worker orchestration path; it does not establish production readiness or
validate physical machine boot, GPUs, or fabric networking.

This implementation is a standalone provider binary that imports Karpenter. It reuses pod
scheduling, NodeClaim lifecycle and disruption controllers rather than forking
those components. The provider owns a small `NICoNodeClass` API, instance
catalog mapping, bootstrap generation and a NICo API client.

## What the research establishes

| Component | Relevant behavior | Consequence for this POC |
| --- | --- | --- |
| Karpenter | Its `CloudProvider` interface supplies instance types and implements create, get, list and delete of NodeClaims. | Implement that adapter and retain upstream orchestration. |
| NICo | Instances carry an instance type, VPC and interfaces, user data, labels and an optional iPXE script. | Use one seeded site, VPC, subnet and CPU instance type initially. |
| NVKE | The NICo path creates a CAPI `NicoMachine`, bootstrap Secret and `Machine`, then separately drives kubeadm through the node agent. | Direct NICo allocation needs its own worker join bootstrap; existing NVKE user data alone is insufficient. |
| NVKE identity | An NVKE controller currently copies `NicoMachine.spec.providerID` onto the workload Node after registration. | Karpenter workers need matching NodeClaim/Node identity without depending on CAPI objects. |
| NICo-SIM | Its container backend uses Docker on the `kind` network and applies cloud-init `write_files` and string `runcmd` entries. | Use actual container workers with kubeadm, not an API-only mock or synthetic Ready Nodes. |

## Minimal architecture

```mermaid
flowchart LR
    P[Pending workload pods] --> K[Upstream Karpenter controllers]
    NP[NodePool + NICoNodeClass] --> K
    K --> NC[NodeClaim]
    NC --> CP[NICo CloudProvider]
    CP --> API[NICo API / NICo-SIM]
    API --> W[Worker instance]
    W --> J[kubeadm join + kubelet]
    J --> N[Ready Kubernetes Node]
    N --> P
```

`NICoNodeClass` identifies the NICo site/network, instance type, boot settings
and Kubernetes API endpoint. Controller credentials come from runtime
configuration or a Secret, not from committed manifests.

The NodeClass explicitly supplies instance type capacity; this POC does not
discover hardware resources from NICo inventory. For this
demonstration, one configured CPU/memory flavor and a single on-demand
offering are enough. Its scheduling price is a relative CPU-based value, not
a NICo billing price. GPU availability has not been validated.

Create first recovers any existing instance owned by the NodeClaim. For a
new instance, it checks the configured flavor, generates worker bootstrap
and calls NICo. Cluster and NodeClaim ownership labels allow retries to find
the same instance and scope list/delete to provider-owned instances.
The returned NodeClaim contains the instance identity and capacity. Karpenter
remains responsible for recognizing the corresponding Node and tracking readiness.

The bootstrap must make `Node.spec.providerID` match the returned NodeClaim's
provider ID. This provider uses `nico://<site-id>/<nodeclaim-name>` as a stable
identity known before allocation; ownership labels map it to the actual NICo
instance UUID for get, list and delete. This is the POC provider's own identity
format, distinct from NVKE/CAPNICo's `nico://<instance-id>`. The worker starts
with the unregistered taint. Karpenter applies NodeClaim labels and completes
registration before removing that taint.

NICo-SIM executes container cloud-init commands synchronously during create.
The join process runs through a background systemd service so NICo create
can return promptly. Join failures are available in the service journal;
actual kubelet readiness determines success.

## Work in stages

Stages 1–4 were completed for the initial CPU demonstration on December 9,
2026. [The validation record](demo-results.md) contains the observed worker,
workload and deletion evidence. Stage 5 remains the proposed NVKE integration.

1. **Pin the contracts.** Use Karpenter `v1.13.0` and record the NICo-SIM source
   commit; inspect the public NICo REST schema. Define one NodeClass and one
   CPU instance type. Keep networking, image selection and authentication
   explicit.
2. **Implement the provider.** Wire the upstream operator, NodeClass readiness,
   NICo lifecycle client and kubeadm worker bootstrap. Verify flavor
   selection, ownership filtering, retry reuse, provider identity and
   not-found deletion with focused tests.
3. **Run a real local lifecycle.** Start an isolated kind cluster and NICo-SIM
   container backend on the same Docker network. Run the provider, submit a
   workload that requires its workers, and observe pending pods cause a NICo
   instance and NodeClaim to appear. Wait for the worker to become Ready and
   the workload to run.
4. **Demonstrate release of capacity.** Remove the workload, allow Karpenter's
   empty-node disruption policy to act, and verify the NodeClaim, Kubernetes
   Node and NICo container disappear. Restart the provider once and verify
   it rediscovers its existing instances.
5. **Prepare the NVKE proposal.** Describe the proven API surface and measured
   implementation effort. Replace simulator-specific bootstrap with the
   chosen real NICo image and join contract before testing physical hardware.

## Local environment choices

- Use the same pinned `kindest/node:v1.34.8` image for the control plane and
  simulated workers. The simulator accepts a node image override; the full
  NVKE CAPD image includes agent, SPIRE and TPM components this experiment
  does not need.
- Build the simulator module alone, using that checkout's pinned Go
  toolchain; a full NVKE management-plane build is unnecessary. The local
  runner uses Zig/CGO to cross-compile NICo-SIM as a static Linux binary and
  places it on the Docker `kind` network. A native development build is
  available through `make -C controller/nico-sim build`.
- Select the seeded **container** site/VPC. The VM mock backend is useful for
  API tests but does not produce schedulable Kubernetes workers.
- Set `NICO_CONTAINERS_NODE_NETWORK=kind`, override
  `NICO_CONTAINERS_NODE_IMAGE` to the matching kind image, and use
  `NICO_CONTAINERS_SPIRE_ATTESTATION_METHOD=joinToken` to omit the TPM path.
  This is a simulator setting; this POC does not deploy SPIRE.
- On macOS, Docker runs inside Colima. Keep the control plane, worker
  containers and simulator's Docker connection on the same Docker daemon.
  Use the control plane's Docker-network address for worker joins, not the
  Mac's loopback kubeconfig endpoint. The simulator container receives the
  static Docker CLI and socket so its API can create worker containers.
  The helper downloads and caches the official Docker `27.5.1` CLI bundle.

## Success criteria

- An ordinary pending pod causes upstream Karpenter to create a NodeClaim and
  the provider to request an instance through the NICo API.
- NICo-SIM starts a real worker container; kubeadm joins it to kind, its
  provider ID matches the NodeClaim, and kubelet reports Ready.
- The pod runs on that dynamically created worker, with provider logs,
  NodeClaim status and NICo instance output available as evidence.
- Removing the workload eventually removes the worker through Karpenter's
  disruption and provider delete paths.
- The repository includes repeatable setup, demonstration and cleanup steps,
  with an honest record of what was executed and what remains unverified.

## Later NVKE integration

The completed demo validates NICo-SIM only. The provider's endpoint,
organization and NodeClass settings are configurable, but the demo scripts
and lifecycle checker assume the simulator's seeded catalog and local
credentials. A real NICo trial must establish authentication, available
instance types, networking, image boot and worker join behavior.

The proposed integration retains NVKE/CAPI ownership of control-plane nodes
and gives Karpenter exclusive ownership of its worker instances. A worker
belongs to either an NVKE fixed-count pool or a Karpenter NodePool. NVKE can
later install the provider and supply credentials, image/release, network and bootstrap
configuration for a workload cluster.

Keep the next trial small:

1. Select one worker instance type and network in an NVKE workload cluster;
   install this provider with credentials scoped to that worker allocation.
2. Adapt bootstrap to the public NVKE agent's join interface and chosen node
   image, preserving the NodeClaim/Node provider-ID contract. Decide how the
   agent receives trusted join configuration and how its identity is admitted.
3. Repeat pending-pod provisioning, controller restart and empty-worker
   deletion. Verify that NVKE's fixed-count pools do not reconcile those same
   workers before expanding the integration.

Direct kubeadm bootstrap is a deliberate shortcut for the standalone kind
demonstration. Karpenter replaces the worker capacity/provisioning role; it
does not inherently replace or remove NVKE's node agent. An NVKE integration
can reuse the agent and its existing kubeadm join machinery behind the
provider's bootstrap path. The follow-on design must decide how workers
receive trusted join credentials and how NVKE's SPIRE/TPM identity, agent
features, upgrades and repair workflows apply to Karpenter-owned workers.
The initial experiment intentionally uses CPU workers,
one network and one image, with no NVLink/InfiniBand allocation, image upgrade,
hardware repair, spot capacity or price optimization.

## Sources

- [Karpenter provider contract](https://github.com/kubernetes-sigs/karpenter/blob/v1.13.0/pkg/cloudprovider/types.go)
  and [KWOK reference provider](https://github.com/kubernetes-sigs/karpenter/tree/v1.13.0/kwok).
- [NVKE architecture](https://github.com/dsx-ai-factory/nvke/blob/d36f0b61ad1b0369087ddb3a277eec99fe63dbdb/docs/architecture.md),
  [NICo machine materialization](https://github.com/dsx-ai-factory/nvke/blob/d36f0b61ad1b0369087ddb3a277eec99fe63dbdb/controller/internal/clients/nico/machine.go),
  [kubeadm join orchestration](https://github.com/dsx-ai-factory/nvke/blob/d36f0b61ad1b0369087ddb3a277eec99fe63dbdb/controller/internal/temporal/activities/kubeadm_join.go),
  and [provider identity reconciliation](https://github.com/dsx-ai-factory/nvke/blob/d36f0b61ad1b0369087ddb3a277eec99fe63dbdb/controller/internal/controllers/capi/nico_provider_id_controller.go).
- [NICo-SIM README](https://github.com/dsx-ai-factory/nvke/blob/33fb71b2f4224b470ebc628a9165fc4b92870406/controller/nico-sim/README.md),
  [container lifecycle](https://github.com/dsx-ai-factory/nvke/blob/33fb71b2f4224b470ebc628a9165fc4b92870406/controller/nico-sim/internal/container/service.go),
  [cloud-init subset](https://github.com/dsx-ai-factory/nvke/blob/33fb71b2f4224b470ebc628a9165fc4b92870406/controller/nico-sim/internal/container/docker.go),
  and [build targets](https://github.com/dsx-ai-factory/nvke/blob/33fb71b2f4224b470ebc628a9165fc4b92870406/controller/nico-sim/Makefile).
- [Public NICo REST API and Go SDK](https://github.com/NVIDIA/infra-controller-rest).
- [NVKE local site and Colima guide](https://github.com/dsx-ai-factory/nvke/blob/d36f0b61ad1b0369087ddb3a277eec99fe63dbdb/docs/get-started/local-site.md).
