// SPDX-License-Identifier: Apache-2.0
package cloudprovider

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"strings"
	"sync"

	"github.com/awslabs/operatorpkg/status"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	v1 "sigs.k8s.io/karpenter/pkg/apis/v1"
	karpenter "sigs.k8s.io/karpenter/pkg/cloudprovider"
	"sigs.k8s.io/karpenter/pkg/scheduling"
	"sigs.k8s.io/karpenter/pkg/utils/resources"

	"github.com/suket22/karpenter-provider-nico/pkg/apis/v1alpha1"
	"github.com/suket22/karpenter-provider-nico/pkg/bootstrap"
	"github.com/suket22/karpenter-provider-nico/pkg/nico"
)

const (
	ClusterLabel      = v1alpha1.Group + "/cluster"
	NodeClaimLabel    = v1alpha1.Group + "/nodeclaim"
	NodeClaimUIDLabel = v1alpha1.Group + "/nodeclaim-uid"
	NodePoolLabel     = v1alpha1.Group + "/nodepool"
	NodeClassLabel    = v1alpha1.Group + "/nodeclass"
	NodeClassUIDLabel = v1alpha1.Group + "/nodeclass-uid"
)

type NICoAPI interface {
	Create(context.Context, nico.CreateRequest) (*nico.Instance, error)
	FindByName(context.Context, string) (*nico.Instance, error)
	List(context.Context) ([]nico.Instance, error)
	Delete(context.Context, string) error
}

// CloudProvider adapts NICo instances to upstream Karpenter. It never creates Kubernetes Nodes.
type CloudProvider struct {
	kubeClient   client.Client
	secretReader client.Reader
	nico         NICoAPI
	cluster      string
	// Serialize POC creates to make name-based lookup/create idempotent within this leader.
	createMu sync.Mutex
}

var _ karpenter.CloudProvider = (*CloudProvider)(nil)

func New(kubeClient client.Client, secretReader client.Reader, api NICoAPI, cluster string) *CloudProvider {
	return &CloudProvider{kubeClient: kubeClient, secretReader: secretReader, nico: api, cluster: cluster}
}

func (c *CloudProvider) Name() string                             { return "nico" }
func (c *CloudProvider) RepairPolicies() []karpenter.RepairPolicy { return nil }
func (c *CloudProvider) IsDrifted(context.Context, *v1.NodeClaim) (karpenter.DriftReason, error) {
	return "", nil
}
func (c *CloudProvider) GetSupportedNodeClasses() []status.Object {
	return []status.Object{&v1alpha1.NICoNodeClass{}}
}

func (c *CloudProvider) nodeClass(ctx context.Context, name string) (*v1alpha1.NICoNodeClass, error) {
	class := &v1alpha1.NICoNodeClass{}
	err := c.kubeClient.Get(ctx, types.NamespacedName{Name: name}, class)
	return class, err
}

func (c *CloudProvider) bootstrap(ctx context.Context, class *v1alpha1.NICoNodeClass, name string) (string, error) {
	secret := &corev1.Secret{}
	if err := c.secretReader.Get(ctx, types.NamespacedName{Name: class.Spec.BootstrapSecretRef.Name, Namespace: class.Spec.BootstrapSecretRef.Namespace}, secret); err != nil {
		return "", fmt.Errorf("reading bootstrap secret: %w", err)
	}
	return bootstrap.Render(bootstrap.Config{
		Endpoint: string(secret.Data["endpoint"]), Token: string(secret.Data["token"]), CACertHash: string(secret.Data["caCertHash"]),
		NodeName: name, ProviderID: providerID(class.Spec.SiteID, name), MaxPods: class.Spec.Capacity.Pods().Value(),
		Labels: map[string]string{corev1.LabelInstanceTypeStable: class.Spec.InstanceTypeID, corev1.LabelTopologyZone: class.Spec.SiteID, v1.CapacityTypeLabelKey: v1.CapacityTypeOnDemand},
	})
}

func (c *CloudProvider) ValidateNodeClass(ctx context.Context, class *v1alpha1.NICoNodeClass) error {
	if err := class.Validate(); err != nil {
		return err
	}
	_, err := c.bootstrap(ctx, class, "validation")
	return err
}

func instanceType(class *v1alpha1.NICoNodeClass) *karpenter.InstanceType {
	return &karpenter.InstanceType{
		Name: class.Spec.InstanceTypeID,
		Requirements: scheduling.NewRequirements(
			scheduling.NewRequirement(corev1.LabelInstanceTypeStable, corev1.NodeSelectorOpIn, class.Spec.InstanceTypeID),
			scheduling.NewRequirement(corev1.LabelArchStable, corev1.NodeSelectorOpIn, class.Spec.Architecture),
			scheduling.NewRequirement(corev1.LabelOSStable, corev1.NodeSelectorOpIn, "linux"),
			scheduling.NewRequirement(corev1.LabelTopologyZone, corev1.NodeSelectorOpIn, class.Spec.SiteID),
			scheduling.NewRequirement(corev1.LabelTopologyRegion, corev1.NodeSelectorOpDoesNotExist),
			scheduling.NewRequirement(corev1.LabelWindowsBuild, corev1.NodeSelectorOpDoesNotExist),
			scheduling.NewRequirement(v1.CapacityTypeLabelKey, corev1.NodeSelectorOpIn, v1.CapacityTypeOnDemand),
		),
		Offerings: karpenter.Offerings{&karpenter.Offering{
			Requirements: scheduling.NewRequirements(
				scheduling.NewRequirement(corev1.LabelTopologyZone, corev1.NodeSelectorOpIn, class.Spec.SiteID),
				scheduling.NewRequirement(v1.CapacityTypeLabelKey, corev1.NodeSelectorOpIn, v1.CapacityTypeOnDemand),
			),
			// Relative POC cost used for scheduling; not a NICo billing price.
			Price: class.Spec.Capacity.Cpu().AsApproximateFloat64(), Available: true,
		}},
		Capacity: class.Spec.Capacity.DeepCopy(),
		Overhead: &karpenter.InstanceTypeOverhead{KubeReserved: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("100m"), corev1.ResourceMemory: resource.MustParse("100Mi")}},
	}
}

func (c *CloudProvider) GetInstanceTypes(ctx context.Context, pool *v1.NodePool) ([]*karpenter.InstanceType, error) {
	if pool == nil || pool.Spec.Template.Spec.NodeClassRef == nil {
		return nil, nil
	}
	class, err := c.nodeClass(ctx, pool.Spec.Template.Spec.NodeClassRef.Name)
	if err != nil {
		return nil, err
	}
	if err := class.Validate(); err != nil {
		return nil, err
	}
	return []*karpenter.InstanceType{instanceType(class)}, nil
}

func (c *CloudProvider) Create(ctx context.Context, claim *v1.NodeClaim) (*v1.NodeClaim, error) {
	c.createMu.Lock()
	defer c.createMu.Unlock()
	// Recover an accepted launch before checking configuration that may since have changed.
	instance, err := c.nico.FindByName(ctx, claim.Name)
	if err == nil {
		if !c.owned(instance) || instance.Labels[NodeClaimUIDLabel] != string(claim.UID) {
			return nil, fmt.Errorf("NICo instance name %q is already owned by another NodeClaim", claim.Name)
		}
		return c.toNodeClaim(ctx, instance)
	}
	if !errors.Is(err, nico.ErrNotFound) {
		return nil, err
	}
	if claim.Spec.NodeClassRef == nil {
		return nil, fmt.Errorf("nodeClassRef is required")
	}
	class, err := c.nodeClass(ctx, claim.Spec.NodeClassRef.Name)
	if err != nil {
		return nil, err
	}
	if err := c.ValidateNodeClass(ctx, class); err != nil {
		return nil, karpenter.NewNodeClassNotReadyError(err)
	}
	it := instanceType(class)
	requirements := scheduling.NewNodeSelectorRequirementsWithMinValues(claim.Spec.Requirements...)
	if !requirements.IsCompatible(it.Requirements, scheduling.AllowUndefinedWellKnownLabels) || !resources.Fits(claim.Spec.Resources.Requests, it.Allocatable()) {
		return nil, karpenter.NewInsufficientCapacityError(fmt.Errorf("configured NICo flavor does not fit NodeClaim requirements"))
	}
	userData, err := c.bootstrap(ctx, class, claim.Name)
	if err != nil {
		return nil, err
	}
	labels := map[string]string{ClusterLabel: c.cluster, NodeClaimLabel: claim.Name, NodeClaimUIDLabel: string(claim.UID), NodePoolLabel: claim.Labels[v1.NodePoolLabelKey], NodeClassLabel: class.Name, NodeClassUIDLabel: string(class.UID)}
	instance, err = c.nico.Create(ctx, nico.CreateRequest{
		Name: claim.Name, TenantID: class.Spec.TenantID, InstanceTypeID: class.Spec.InstanceTypeID, VPCID: class.Spec.VPCID,
		UserData: userData, IpxeScript: class.Spec.IpxeScript, SSHKeyGroupIDs: class.Spec.SSHKeyGroupIDs, Labels: labels,
		Interfaces: []nico.InterfaceRequest{{SubnetID: class.Spec.SubnetID}},
	})
	if err != nil {
		return nil, err
	}
	return c.toNodeClaim(ctx, instance)
}

func providerID(site, name string) string { return "nico://" + site + "/" + name }

func splitProviderID(id string) (string, string, error) {
	if !strings.HasPrefix(id, "nico://") {
		return "", "", fmt.Errorf("invalid NICo provider ID %q", id)
	}
	parts := strings.Split(strings.TrimPrefix(id, "nico://"), "/")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return "", "", fmt.Errorf("invalid NICo provider ID %q", id)
	}
	return parts[0], parts[1], nil
}

func (c *CloudProvider) owned(instance *nico.Instance) bool {
	return instance.Labels[ClusterLabel] == c.cluster && instance.Labels[NodeClaimLabel] == instance.Name && instance.Labels[NodeClaimUIDLabel] != "" && instance.Labels[NodeClassLabel] != ""
}

func (c *CloudProvider) find(ctx context.Context, id string) (*nico.Instance, error) {
	site, name, err := splitProviderID(id)
	if err != nil {
		return nil, err
	}
	instance, err := c.nico.FindByName(ctx, name)
	if errors.Is(err, nico.ErrNotFound) {
		return nil, karpenter.NewNodeClaimNotFoundError(err)
	}
	if err != nil {
		return nil, err
	}
	if !c.owned(instance) || instance.SiteID != site {
		return nil, karpenter.NewNodeClaimNotFoundError(fmt.Errorf("NICo instance is not owned by this cluster"))
	}
	return instance, nil
}

func (c *CloudProvider) Get(ctx context.Context, id string) (*v1.NodeClaim, error) {
	instance, err := c.find(ctx, id)
	if err != nil {
		return nil, err
	}
	return c.toNodeClaim(ctx, instance)
}

func (c *CloudProvider) List(ctx context.Context) ([]*v1.NodeClaim, error) {
	instances, err := c.nico.List(ctx)
	if err != nil {
		return nil, err
	}
	claims := make([]*v1.NodeClaim, 0, len(instances))
	for i := range instances {
		if !c.owned(&instances[i]) {
			continue
		}
		claim, err := c.toNodeClaim(ctx, &instances[i])
		if err != nil {
			return nil, err
		}
		claims = append(claims, claim)
	}
	return claims, nil
}

func (c *CloudProvider) Delete(ctx context.Context, claim *v1.NodeClaim) error {
	instance, err := c.find(ctx, claim.Status.ProviderID)
	if err != nil {
		return err
	}
	if instance.Labels[NodeClaimUIDLabel] != string(claim.UID) {
		return fmt.Errorf("refusing to delete NICo instance owned by a different NodeClaim UID")
	}
	if strings.EqualFold(instance.Status, "terminating") {
		return nil
	}
	if err := c.nico.Delete(ctx, instance.ID); err != nil {
		if errors.Is(err, nico.ErrNotFound) {
			return karpenter.NewNodeClaimNotFoundError(err)
		}
		return err
	}
	return nil
}

func (c *CloudProvider) toNodeClaim(ctx context.Context, instance *nico.Instance) (*v1.NodeClaim, error) {
	claim := &v1.NodeClaim{
		ObjectMeta: metav1.ObjectMeta{Name: instance.Labels[NodeClaimLabel], UID: types.UID(instance.Labels[NodeClaimUIDLabel]), Labels: map[string]string{v1.NodePoolLabelKey: instance.Labels[NodePoolLabel], corev1.LabelInstanceTypeStable: instance.InstanceTypeID, corev1.LabelTopologyZone: instance.SiteID, v1.CapacityTypeLabelKey: v1.CapacityTypeOnDemand}},
		Spec:       v1.NodeClaimSpec{NodeClassRef: &v1.NodeClassReference{Group: v1alpha1.Group, Kind: "NICoNodeClass", Name: instance.Labels[NodeClassLabel]}},
		Status:     v1.NodeClaimStatus{ProviderID: providerID(instance.SiteID, instance.Name)},
	}
	class, err := c.nodeClass(ctx, instance.Labels[NodeClassLabel])
	if apierrors.IsNotFound(err) {
		return claim, nil
	}
	if err != nil {
		return nil, err
	}
	if string(class.UID) != instance.Labels[NodeClassUIDLabel] || class.Spec.InstanceTypeID != instance.InstanceTypeID || class.Spec.SiteID != instance.SiteID {
		return claim, nil
	}
	it := instanceType(class)
	maps.Copy(claim.Labels, map[string]string{corev1.LabelArchStable: class.Spec.Architecture, corev1.LabelOSStable: "linux"})
	claim.Status.Capacity = it.Capacity.DeepCopy()
	claim.Status.Allocatable = it.Allocatable().DeepCopy()
	return claim, nil
}
