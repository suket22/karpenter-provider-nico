# Local validation record

**Pass: CPU worker lifecycle through upstream Karpenter and NICo-SIM.**
The completed run was on December 9, 2026, approximately 16:21–16:22 PST.
`bash hack/demo-run.sh` exited successfully in 73.7 seconds using an existing
kind cluster and cached build inputs; this is not a cold installation time.

The environment was macOS/arm64 with Colima/Docker, Karpenter `v1.13.0`,
`kindest/node:v1.34.8` for the control plane and workers, and NICo-SIM's
container backend from public source. No NVKE management plane or CAPI
controller participated in worker provisioning.

| Check | Result | Evidence |
| --- | --- | --- |
| Focused provider, REST and bootstrap tests | Pass | `go test ./...`; ownership, retry/restart recovery, flavor requirements, REST payloads and kubeadm bootstrap |
| Native and static Linux provider builds | Pass | `go build -o /tmp/karpenter-nico-controller ./cmd/controller` and Linux cross-build |
| Simulator reachable from kind | Pass | Simulator and control plane share Docker's `kind` network |
| Pending workload causes NICo allocation | Pass | NodeClaim `nico-cksdn` and one owned NICo instance |
| Worker joins and runs workload | Pass | Worker Ready; both `inflate` pods Running on that worker |
| Controller restart preserves allocation | Pass | Lifecycle checker confirmed the same owned instance after rollout restart |
| Empty-node consolidation removes capacity | Pass | NodeClaim, Node, NICo API instance and owned Docker worker container all absent |
| Combined setup and verification script | Pass | `bash hack/demo-run.sh`, exit 0 |

## December 10 hardened rehearsal

The hardened local POC passed another full provisioning, controller-restart
and deletion rehearsal on December 10, 2026. The kind control plane hosted
Karpenter; NICo-SIM supplied the worker containers. This adds validation of
the updated provider and schema, without establishing real NICo hardware.

| Additional check | Result |
| --- | --- |
| `go test ./...` and `go vet ./...` | Pass |
| NodeClass API-server validation and launch-setting immutability | Pass |
| Retry recovers an accepted NICo launch after its response is lost, even if the bootstrap Secret is subsequently removed | Pass |
| A recreated NodeClass UID cannot change an existing instance's reported shape | Pass |
| Unsupported region and Windows-build requirements cannot trigger a launch | Pass |
| Controller restart retains the same owned instance; workload removal deletes NodeClaim, Node, NICo instance and Docker worker | Pass |

The published test/build workflow also passed. Hosted status is available
in [GitHub Actions](https://github.com/suket22/karpenter-provider-nico/actions).

## Additional Linux/AMD64 host

A second Linux/AMD64 Docker host passed the same lifecycle on December 10:
a kind control plane hosted Karpenter, and NICo-SIM created the worker.
The worker became Ready and ran both workload pods. Controller restart
retained the same instance. Scale-down removed the NodeClaim, Node, NICo
instance and Docker worker container. This confirms the simulator-based
workflow on another host architecture; real NICo hardware remains unvalidated.

## December 9 timing and evidence

The worker's NodeClaim was created at **16:20:59 PST**, launched at
**16:21:00**, and registered, initialized and Ready at **16:21:17**. After
the workload scaled to zero, Karpenter selected the empty worker for
deletion at **16:21:52** and logged Node/NodeClaim deletion at **16:22:02**.
Controller log timestamps are UTC, eight hours ahead of these PST times.

Credential-free excerpts from the saved evidence:

```text
NODE          STATUS   VERSION
nico-cksdn    Ready    v1.34.8

POD                            READY   STATUS    IP           NODE
inflate-55c4c56869-6wjsh       1/1     Running   10.244.1.2   nico-cksdn
inflate-55c4c56869-7xfq8       1/1     Running   10.244.1.3   nico-cksdn

NICo instance: b8df8a94-8f68-4f55-b6eb-038f3528284e
Name:          nico-cksdn
Status:        Ready
Provider ID:   nico://00000000-0000-0000-0000-000000000001/nico-cksdn

Verified worker NodeClaims, Nodes, NICo instances and owned containers were removed
```

The lifecycle checker compares NodeClaim and Ready Node provider IDs with
NICo ownership labels and instance identity. After scale-down it independently
queries Kubernetes, NICo and Docker. Local evidence remains in
`.state/evidence/{nodes.txt,pods.txt,nodeclaims.yaml,instances-up.json,controller-after-scale-down.log}`.
Generated state, kubeconfigs and credentials are Git-ignored; only the
selected excerpts above are included here.

## Implementation size

Measured on December 10: physical lines including blank lines and comments, excluding research
checkouts, dependencies, `go.sum` and build outputs:

| Authored component | Files | Lines |
| --- | ---: | ---: |
| Production Go (`cmd/`, `pkg/`, excluding tests) | 6 | 786 |
| Go tests | 3 | 407 |
| Demo shell/Python helpers and helper Dockerfiles | 10 | 453 |
| Kubernetes configuration YAML | 5 | 260 |

The provider reuses upstream Karpenter controllers and NICo-SIM rather than
implementing their behavior. These counts describe implementation size,
not engineering time or the size of a production NVKE integration.

## Reproduce and extend

Run `make demo-up`, `make demo-verify` and, when finished, `make demo-down`.
The successful run verified worker removal; teardown of the retained kind
control plane and simulator is a separate cleanup command. The checks above
are local results; [GitHub Actions](https://github.com/suket22/karpenter-provider-nico/actions)
reports hosted test and build status.

The runner uses a module-only Zig/CGO build of NICo-SIM and a cached official
Docker static CLI. It reuses cached node images and builds scratch runtime
images, avoiding the Colima registry DNS failure encountered during setup.

The next milestone is an NVKE workload-cluster trial: keep NVKE/CAPI in
charge of control-plane nodes, give Karpenter exclusive ownership of a small
worker set, and connect bootstrap to NVKE's existing agent join machinery.
Direct kubeadm cloud-init is the standalone POC choice; the node agent can
remain part of an NVKE integration.

This run establishes CPU worker orchestration with real kubelets and pods.
All NICo API calls in this run went to NICo-SIM. The generic endpoint and
NodeClass configuration have not been exercised against a real NICo service;
the demo scripts and lifecycle checker use simulator-specific catalog IDs.
Real NICo hardware boot, GPUs, fabric allocation, NVKE security integration,
upgrades and hardware repair remain unvalidated. NodeClass CPU/memory values
are scheduling inputs, not proof of simulator resource isolation. The
CPU-based scheduling price is synthetic and is not a NICo billing price.
