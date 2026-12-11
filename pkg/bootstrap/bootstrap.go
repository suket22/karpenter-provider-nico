// SPDX-License-Identifier: Apache-2.0

// Package bootstrap renders the kubeadm worker bootstrap accepted by NICo userData.
package bootstrap

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"sigs.k8s.io/yaml"
)

type Config struct {
	Endpoint   string
	Token      string
	CACertHash string
	NodeName   string
	ProviderID string
	Labels     map[string]string
	MaxPods    int64
}

// Render returns block YAML cloud-config using only write_files and string runcmd entries,
// which work with both real cloud-init and NICO-SIM's container backend.
func Render(cfg Config) (string, error) {
	if cfg.Endpoint == "" || cfg.Token == "" || cfg.CACertHash == "" || cfg.NodeName == "" || cfg.ProviderID == "" {
		return "", errors.New("bootstrap endpoint, token, caCertHash, nodeName, and providerID are required")
	}
	if !strings.HasPrefix(cfg.CACertHash, "sha256:") {
		return "", errors.New("bootstrap caCertHash must start with sha256:")
	}
	args := []map[string]string{
		{"name": "provider-id", "value": cfg.ProviderID},
		{"name": "fail-swap-on", "value": "false"},
		{"name": "runtime-cgroups", "value": "/system.slice/containerd.service"},
	}
	if cfg.MaxPods > 0 {
		args = append(args, map[string]string{"name": "max-pods", "value": strconv.FormatInt(cfg.MaxPods, 10)})
	}
	if len(cfg.Labels) > 0 {
		keys := make([]string, 0, len(cfg.Labels))
		for key := range cfg.Labels {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		labels := make([]string, 0, len(keys))
		for _, key := range keys {
			labels = append(labels, key+"="+cfg.Labels[key])
		}
		args = append(args, map[string]string{"name": "node-labels", "value": strings.Join(labels, ",")})
	}
	join := map[string]any{
		"apiVersion": "kubeadm.k8s.io/v1beta4", "kind": "JoinConfiguration",
		"discovery": map[string]any{"bootstrapToken": map[string]any{"apiServerEndpoint": cfg.Endpoint, "token": cfg.Token, "caCertHashes": []string{cfg.CACertHash}}},
		"nodeRegistration": map[string]any{"name": cfg.NodeName, "criSocket": "unix:///run/containerd/containerd.sock", "kubeletExtraArgs": args,
			"taints": []map[string]string{{"key": "karpenter.sh/unregistered", "effect": "NoExecute"}}},
	}
	joinJSON, err := json.MarshalIndent(join, "", "  ")
	if err != nil {
		return "", fmt.Errorf("encode kubeadm join configuration: %w", err)
	}
	script := "#!/bin/bash\nset -euo pipefail\nexec > >(tee -a /var/log/karpenter-bootstrap.log) 2>&1\n" +
		"systemctl start containerd\n" +
		"kubeadm join --config /etc/karpenter/kubeadm-join.json --ignore-preflight-errors=SystemVerification,Swap\n"
	cloudConfig := map[string]any{
		"write_files": []map[string]string{
			{"path": "/etc/karpenter/kubeadm-join.json", "permissions": "0600", "content": string(joinJSON) + "\n"},
			{"path": "/etc/karpenter/bootstrap.sh", "permissions": "0700", "content": script},
		},
		"runcmd": []string{"systemd-run --unit=karpenter-bootstrap --no-block /bin/bash /etc/karpenter/bootstrap.sh"},
	}
	encoded, err := yaml.Marshal(cloudConfig)
	if err != nil {
		return "", fmt.Errorf("encode cloud-config: %w", err)
	}
	return "#cloud-config\n" + string(encoded), nil
}
