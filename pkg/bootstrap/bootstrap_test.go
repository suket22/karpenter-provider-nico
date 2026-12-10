// SPDX-License-Identifier: Apache-2.0
package bootstrap

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestRenderRegistersWorkerWithMatchingProviderID(t *testing.T) {
	cfg := Config{Endpoint: "control-plane:6443", Token: "example-token", CACertHash: "sha256:example-hash", NodeName: "worker-123", ProviderID: "nico://site/worker-123", Labels: map[string]string{"karpenter.sh/nodepool": "default"}, MaxPods: 110}
	data, err := Render(cfg)
	if err != nil {
		t.Fatal(err)
	}
	var cloud struct {
		WriteFiles []struct{ Path, Content, Permissions string } `json:"write_files"`
		RunCmd     []string                                      `json:"runcmd"`
	}
	if err := json.Unmarshal([]byte(strings.TrimPrefix(data, "#cloud-config\n")), &cloud); err != nil {
		t.Fatal(err)
	}
	if len(cloud.RunCmd) != 1 || !strings.Contains(cloud.RunCmd[0], "systemd-run") || !strings.Contains(cloud.RunCmd[0], "--no-block") {
		t.Fatalf("bootstrap must run asynchronously: %v", cloud.RunCmd)
	}
	var join struct {
		APIVersion string `json:"apiVersion"`
		Node       struct {
			Name   string
			Args   []struct{ Name, Value string } `json:"kubeletExtraArgs"`
			Taints []struct{ Key, Effect string }
		} `json:"nodeRegistration"`
	}
	if len(cloud.WriteFiles) != 2 || cloud.WriteFiles[0].Permissions != "0600" {
		t.Fatalf("join credentials must be private: %+v", cloud.WriteFiles)
	}
	if err := json.Unmarshal([]byte(cloud.WriteFiles[0].Content), &join); err != nil {
		t.Fatal(err)
	}
	if join.APIVersion != "kubeadm.k8s.io/v1beta4" || join.Node.Name != cfg.NodeName {
		t.Fatalf("invalid join config: %+v", join)
	}
	foundID := false
	for _, arg := range join.Node.Args {
		if arg.Name == "provider-id" && arg.Value == cfg.ProviderID {
			foundID = true
		}
	}
	if !foundID {
		t.Fatal("kubelet must register with the NodeClaim provider ID")
	}
	if len(join.Node.Taints) != 1 || join.Node.Taints[0].Key != "karpenter.sh/unregistered" || join.Node.Taints[0].Effect != "NoExecute" {
		t.Fatalf("missing Karpenter registration taint: %+v", join.Node.Taints)
	}
}

func TestRenderRequiresSecureDiscovery(t *testing.T) {
	if _, err := Render(Config{Endpoint: "cp:6443", Token: "token", CACertHash: "bad", NodeName: "node", ProviderID: "nico://site/node"}); err == nil {
		t.Fatal("expected invalid CA hash to fail")
	}
}
