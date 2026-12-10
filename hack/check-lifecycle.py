#!/usr/bin/env python3
"""Check real Kubernetes/NICo worker lifecycle and save credential-free evidence."""
import json
import os
from pathlib import Path
import subprocess
import sys
from urllib.request import ProxyHandler, Request, build_opener

ROOT = Path(__file__).resolve().parent.parent
STATE = ROOT / ".state"
EVIDENCE = STATE / "evidence" / "instances-up.json"
PREFIX = "karpenter.nico.nvidia.com/"
CLUSTER = "karpenter-nico"
HTTP = build_opener(ProxyHandler({}))


def run(*args):
    return subprocess.check_output(args, text=True, stderr=subprocess.PIPE).strip()


def kube(resource):
    return json.loads(run("kubectl", "--kubeconfig", str(STATE / "kubeconfig"),
                          "get", resource, "-l", "karpenter.sh/nodepool=nico", "-o", "json"))["items"]


def instances():
    base = (f"http://127.0.0.1:{os.environ['NICO_SIM_PORT']}" if os.environ.get("NICO_SIM_PORT")
            else (STATE / "simulator-url").read_text().strip().rstrip("/"))
    token = os.environ.get("NICO_TOKEN", "local-simulator-only")
    found = []
    for page in range(1, 1001):
        target = f"{base}/v2/org/novxwn552ssc/carbide/instance?pageSize=100&pageNumber={page}"
        request = Request(target, headers={"Authorization": f"Bearer {token}"})
        with HTTP.open(request, timeout=15) as response:
            batch = json.load(response)
        if not isinstance(batch, list):
            raise RuntimeError("NICo returned an unexpected instance-list format")
        found.extend(i for i in batch if (i.get("labels") or {}).get(PREFIX + "cluster") == CLUSTER)
        if len(batch) < 100:
            return found
    raise RuntimeError("NICo pagination did not terminate")


def check_up():
    claims, nodes, infrastructure = kube("nodeclaims"), kube("nodes"), instances()
    if not claims:
        raise RuntimeError("No NICo NodeClaims exist")
    ready = {n["spec"].get("providerID"): n for n in nodes
             if any(c["type"] == "Ready" and c["status"] == "True"
                    for c in n.get("status", {}).get("conditions", []))}
    recorded = []
    for claim in claims:
        name, uid = claim["metadata"]["name"], claim["metadata"]["uid"]
        identity = claim.get("status", {}).get("providerID")
        if not identity or identity not in ready:
            raise RuntimeError(f"NodeClaim {name} has no Ready Node with its provider ID")
        matches = [i for i in infrastructure if (i.get("labels") or {}).get(PREFIX + "nodeclaim") == name
                   and (i.get("labels") or {}).get(PREFIX + "nodeclaim-uid") == uid]
        if len(matches) != 1:
            raise RuntimeError(f"NodeClaim {name} does not map to exactly one owned NICo instance")
        instance = matches[0]
        if identity != f"nico://{instance.get('siteId')}/{instance.get('name')}":
            raise RuntimeError(f"NodeClaim {name} and NICo instance identities differ")
        recorded.append({key: instance.get(key) for key in ("id", "name", "status")})
    if len(infrastructure) != len(recorded):
        raise RuntimeError("Extra owned NICo instances have no matching NodeClaim")
    EVIDENCE.parent.mkdir(parents=True, exist_ok=True)
    EVIDENCE.write_text(json.dumps(recorded, indent=2) + "\n")
    print(f"Verified {len(recorded)} NICo instances matched to Ready workers and NodeClaims")


def check_down():
    active = [i for i in instances() if str(i.get("status", "")).lower() not in ("deleted", "terminated")]
    if active or kube("nodeclaims") or kube("nodes"):
        raise RuntimeError("Owned NICo instances, NodeClaims or workers still exist")
    containers = run("docker", "ps", "-aq", "--filter", f"label={PREFIX}cluster={CLUSTER}")
    if containers:
        raise RuntimeError("Owned NICo worker containers still exist")
    print("Verified worker NodeClaims, Nodes, NICo instances and owned containers were removed")


if __name__ == "__main__":
    try:
        if len(sys.argv) != 2 or sys.argv[1] not in ("up", "down"):
            raise RuntimeError("Usage: python3 hack/check-lifecycle.py up|down")
        (check_up if sys.argv[1] == "up" else check_down)()
    except (OSError, ValueError, KeyError, RuntimeError, subprocess.CalledProcessError) as exc:
        print(f"Lifecycle check failed: {exc}", file=sys.stderr)
        sys.exit(1)
