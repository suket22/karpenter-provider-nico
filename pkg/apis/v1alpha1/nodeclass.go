// SPDX-License-Identifier: Apache-2.0
package v1alpha1

import (
	"fmt"

	"github.com/awslabs/operatorpkg/status"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes/scheme"
)

const Group = "karpenter.nico.nvidia.com"

var GroupVersion = schema.GroupVersion{Group: Group, Version: "v1alpha1"}

func init() {
	scheme.Scheme.AddKnownTypes(GroupVersion, &NICoNodeClass{}, &NICoNodeClassList{})
	metav1.AddToGroupVersion(scheme.Scheme, GroupVersion)
}

// NICoNodeClassSpec describes one NICo flavor and its worker bootstrap settings.
// Capacity is explicit because the NICo API does not consistently expose flavor resources.
type NICoNodeClassSpec struct {
	SiteID             string                 `json:"siteID"`
	TenantID           string                 `json:"tenantID"`
	VPCID              string                 `json:"vpcID"`
	SubnetID           string                 `json:"subnetID"`
	InstanceTypeID     string                 `json:"instanceTypeID"`
	IpxeScript         string                 `json:"ipxeScript,omitempty"`
	SSHKeyGroupIDs     []string               `json:"sshKeyGroupIDs,omitempty"`
	Architecture       string                 `json:"architecture"`
	Capacity           corev1.ResourceList    `json:"capacity"`
	BootstrapSecretRef corev1.SecretReference `json:"bootstrapSecretRef"`
}

type NICoNodeClassStatus struct {
	Conditions []status.Condition `json:"conditions,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:resource:scope=Cluster
// +kubebuilder:subresource:status
type NICoNodeClass struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`
	Spec              NICoNodeClassSpec   `json:"spec"`
	Status            NICoNodeClassStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true
type NICoNodeClassList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []NICoNodeClass `json:"items"`
}

func (n *NICoNodeClass) StatusConditions(opts ...status.ForOption) status.ConditionSet {
	return status.NewReadyConditions().For(n, opts...)
}
func (n *NICoNodeClass) GetConditions() []status.Condition  { return n.Status.Conditions }
func (n *NICoNodeClass) SetConditions(c []status.Condition) { n.Status.Conditions = c }

func (n *NICoNodeClass) Validate() error {
	for key, value := range map[string]string{
		"siteID": n.Spec.SiteID, "vpcID": n.Spec.VPCID, "subnetID": n.Spec.SubnetID,
		"tenantID": n.Spec.TenantID, "instanceTypeID": n.Spec.InstanceTypeID,
		"bootstrapSecretRef.name":      n.Spec.BootstrapSecretRef.Name,
		"bootstrapSecretRef.namespace": n.Spec.BootstrapSecretRef.Namespace,
	} {
		if value == "" {
			return fmt.Errorf("%s is required", key)
		}
	}
	if n.Spec.Architecture != "amd64" && n.Spec.Architecture != "arm64" {
		return fmt.Errorf("architecture must be amd64 or arm64")
	}
	for _, resource := range []corev1.ResourceName{corev1.ResourceCPU, corev1.ResourceMemory, corev1.ResourcePods} {
		if q := n.Spec.Capacity[resource]; q.Sign() <= 0 {
			return fmt.Errorf("capacity.%s must be positive", resource)
		}
	}
	return nil
}

func (n *NICoNodeClass) DeepCopyInto(out *NICoNodeClass) {
	*out = *n
	n.ObjectMeta.DeepCopyInto(&out.ObjectMeta)
	out.Spec.Capacity = n.Spec.Capacity.DeepCopy()
	out.Spec.SSHKeyGroupIDs = append([]string(nil), n.Spec.SSHKeyGroupIDs...)
	if n.Status.Conditions != nil {
		out.Status.Conditions = make([]status.Condition, len(n.Status.Conditions))
		for i := range n.Status.Conditions {
			n.Status.Conditions[i].DeepCopyInto(&out.Status.Conditions[i])
		}
	}
}
func (n *NICoNodeClass) DeepCopy() *NICoNodeClass {
	if n == nil {
		return nil
	}
	out := new(NICoNodeClass)
	n.DeepCopyInto(out)
	return out
}
func (n *NICoNodeClass) DeepCopyObject() runtime.Object {
	if n == nil {
		return nil
	}
	return n.DeepCopy()
}
func (n *NICoNodeClassList) DeepCopyObject() runtime.Object {
	if n == nil {
		return nil
	}
	out := new(NICoNodeClassList)
	*out = *n
	n.ListMeta.DeepCopyInto(&out.ListMeta)
	if n.Items != nil {
		out.Items = make([]NICoNodeClass, len(n.Items))
		for i := range n.Items {
			n.Items[i].DeepCopyInto(&out.Items[i])
		}
	}
	return out
}
