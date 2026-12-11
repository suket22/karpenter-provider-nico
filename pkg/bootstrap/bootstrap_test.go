// SPDX-License-Identifier: Apache-2.0
package bootstrap

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"
)

type renderedCloudConfig struct {
	WriteFiles []struct{ Path, Content, Permissions string } `json:"write_files"`
	RunCmd     []string                                      `json:"runcmd"`
	BootCmd    []string                                      `json:"bootcmd"`
}

func TestRenderRegistersWorkerWithMatchingProviderID(t *testing.T) {
	cfg := Config{Endpoint: "control-plane:6443", Token: "example-token", CACertHash: "sha256:example-hash", NodeName: "worker-123", ProviderID: "nico://site/worker-123", Labels: map[string]string{"karpenter.sh/nodepool": "default"}, MaxPods: 110}
	data, err := Render(cfg)
	if err != nil {
		t.Fatal(err)
	}
	var cloud renderedCloudConfig
	if err := yaml.Unmarshal([]byte(data), &cloud); err != nil {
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

func TestRenderPreservesBootstrapWhenBootCommandsArePrepended(t *testing.T) {
	data, err := Render(Config{
		Endpoint: "control-plane:6443", Token: "example-token", CACertHash: "sha256:example-hash",
		NodeName: "worker-vm", ProviderID: "nico://site/worker-vm",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(data, "#cloud-config\n") {
		t.Fatal("cloud-config header is required")
	}
	var original renderedCloudConfig
	if err := yaml.Unmarshal([]byte(data), &original); err != nil {
		t.Fatal(err)
	}
	// NICo-SIM's VM backend inserts iPXE boot commands after the cloud-config header.
	const bootCommands = "bootcmd:\n  - |\n    echo preparing VM boot\n"
	withBootCommands := strings.Replace(data, "#cloud-config\n", "#cloud-config\n"+bootCommands, 1)
	var merged renderedCloudConfig
	if err := yaml.Unmarshal([]byte(withBootCommands), &merged); err != nil {
		t.Fatalf("prepended boot commands must leave valid cloud-config: %v", err)
	}
	if len(merged.BootCmd) != 1 || strings.TrimSpace(merged.BootCmd[0]) != "echo preparing VM boot" {
		t.Fatalf("missing prepended boot commands: %v", merged.BootCmd)
	}
	if len(merged.WriteFiles) != 2 || !reflect.DeepEqual(original.WriteFiles, merged.WriteFiles) {
		t.Fatal("prepended boot commands must preserve file contents and permissions")
	}
	if len(merged.RunCmd) != 1 || !reflect.DeepEqual(original.RunCmd, merged.RunCmd) {
		t.Fatal("prepended boot commands must preserve the worker bootstrap command")
	}
	if !json.Valid([]byte(merged.WriteFiles[0].Content)) {
		t.Fatal("embedded kubeadm JoinConfiguration must remain JSON")
	}
}

func TestRenderRequiresSecureDiscovery(t *testing.T) {
	if _, err := Render(Config{Endpoint: "cp:6443", Token: "token", CACertHash: "bad", NodeName: "node", ProviderID: "nico://site/node"}); err == nil {
		t.Fatal("expected invalid CA hash to fail")
	}
}
