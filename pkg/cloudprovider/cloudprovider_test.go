// SPDX-License-Identifier: Apache-2.0
package cloudprovider

import (
	"context"
	"errors"
	"maps"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	v1 "sigs.k8s.io/karpenter/pkg/apis/v1"
	karpenter "sigs.k8s.io/karpenter/pkg/cloudprovider"

	"github.com/suket22/karpenter-provider-nico/pkg/apis/v1alpha1"
	"github.com/suket22/karpenter-provider-nico/pkg/nico"
)

type fakeNICo struct {
	instances        map[string]nico.Instance
	creates, deletes int
	lastRequest      nico.CreateRequest
	createError      error
}

func (f *fakeNICo) Create(_ context.Context, r nico.CreateRequest) (*nico.Instance, error) {
	f.creates++
	f.lastRequest = r
	i := nico.Instance{ID: "instance-id", Name: r.Name, SiteID: "site", InstanceTypeID: r.InstanceTypeID, Labels: maps.Clone(r.Labels)}
	f.instances[r.Name] = i
	if f.createError != nil {
		return nil, f.createError
	}
	return &i, nil
}
func (f *fakeNICo) FindByName(_ context.Context, name string) (*nico.Instance, error) {
	i, ok := f.instances[name]
	if !ok {
		return nil, nico.ErrNotFound
	}
	return &i, nil
}
func (f *fakeNICo) List(context.Context) ([]nico.Instance, error) {
	var out []nico.Instance
	for _, i := range f.instances {
		out = append(out, i)
	}
	return out, nil
}
func (f *fakeNICo) Delete(_ context.Context, id string) error {
	f.deletes++
	for name, i := range f.instances {
		if i.ID == id {
			delete(f.instances, name)
			return nil
		}
	}
	return nico.ErrNotFound
}

func fixture(t *testing.T) (*CloudProvider, *fakeNICo, *v1.NodeClaim) {
	t.Helper()
	class := &v1alpha1.NICoNodeClass{ObjectMeta: metav1.ObjectMeta{Name: "default", UID: "nodeclass-uid"}, Spec: v1alpha1.NICoNodeClassSpec{
		SiteID: "site", TenantID: "tenant", VPCID: "vpc", SubnetID: "subnet", InstanceTypeID: "flavor", Architecture: "arm64",
		Capacity:           corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("2"), corev1.ResourceMemory: resource.MustParse("4Gi"), corev1.ResourcePods: resource.MustParse("110")},
		BootstrapSecretRef: corev1.SecretReference{Name: "bootstrap", Namespace: "system"},
	}}
	secret := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "bootstrap", Namespace: "system"}, Data: map[string][]byte{"endpoint": []byte("control-plane:6443"), "token": []byte("abcdef.0123456789abcdef"), "caCertHash": []byte("sha256:test")}}
	kube := fake.NewClientBuilder().WithScheme(scheme.Scheme).WithObjects(class, secret).Build()
	api := &fakeNICo{instances: map[string]nico.Instance{}}
	claim := &v1.NodeClaim{ObjectMeta: metav1.ObjectMeta{Name: "workers-abc", UID: types.UID("claim-uid"), Labels: map[string]string{v1.NodePoolLabelKey: "workers"}}, Spec: v1.NodeClaimSpec{
		NodeClassRef: &v1.NodeClassReference{Group: v1alpha1.Group, Kind: "NICoNodeClass", Name: "default"},
		Requirements: []v1.NodeSelectorRequirementWithMinValues{{Key: corev1.LabelInstanceTypeStable, Operator: corev1.NodeSelectorOpIn, Values: []string{"flavor"}}},
		Resources:    v1.ResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("1"), corev1.ResourceMemory: resource.MustParse("1Gi")}},
	}}
	return New(kube, kube, api, "cluster"), api, claim
}

func TestCreateRecoversAfterRestartWithoutDuplicateInstance(t *testing.T) {
	c, api, claim := fixture(t)
	ctx := context.Background()
	created, err := c.Create(ctx, claim)
	if err != nil {
		t.Fatal(err)
	}
	if created.Status.ProviderID != "nico://site/workers-abc" {
		t.Fatalf("provider ID=%s", created.Status.ProviderID)
	}
	if api.lastRequest.UserData == "" {
		t.Fatal("worker bootstrap omitted")
	}
	// A fresh provider has no instance cache; NICo labels recover ownership and claim identity.
	restarted := New(c.kubeClient, c.secretReader, api, "cluster")
	if _, err := restarted.Create(ctx, claim); err != nil {
		t.Fatal(err)
	}
	if api.creates != 1 {
		t.Fatalf("created %d instances after retry", api.creates)
	}
	got, err := restarted.Get(ctx, created.Status.ProviderID)
	if err != nil {
		t.Fatal(err)
	}
	if got.UID != claim.UID || got.Labels[v1.NodePoolLabelKey] != "workers" {
		t.Fatalf("claim metadata not recovered: %+v", got.ObjectMeta)
	}
	api.instances["unrelated"] = nico.Instance{Name: "unrelated", ID: "other"}
	listed, err := restarted.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(listed) != 1 {
		t.Fatalf("listed %d instances, expected only owned instance", len(listed))
	}
	claim.Status.ProviderID = created.Status.ProviderID
	if err := restarted.Delete(ctx, claim); err != nil {
		t.Fatal(err)
	}
	if err := restarted.Delete(ctx, claim); !karpenter.IsNodeClaimNotFoundError(err) {
		t.Fatalf("expected terminal not-found after deletion, got %v", err)
	}
}

func TestRejectsForeignOwnershipAndMismatchedRequirements(t *testing.T) {
	c, api, claim := fixture(t)
	ctx := context.Background()
	claim.Spec.Requirements[0].Values = []string{"different-flavor"}
	if _, err := c.Create(ctx, claim); !karpenter.IsInsufficientCapacityError(err) {
		t.Fatalf("expected capacity error, got %v", err)
	}
	if api.creates != 0 {
		t.Fatal("created incompatible instance")
	}
	claim.Spec.Requirements[0].Values = []string{"flavor"}
	created, err := c.Create(ctx, claim)
	if err != nil {
		t.Fatal(err)
	}
	foreign := New(c.kubeClient, c.secretReader, api, "another-cluster")
	if _, err := foreign.Get(ctx, created.Status.ProviderID); !karpenter.IsNodeClaimNotFoundError(err) {
		t.Fatalf("foreign cluster could read owned instance: %v", err)
	}
	claim.Status.ProviderID = created.Status.ProviderID
	claim.UID = "wrong-uid"
	if err := c.Delete(ctx, claim); err == nil {
		t.Fatal("deleted instance with mismatched claim UID")
	}
	if api.deletes != 0 {
		t.Fatal("sent foreign deletion to NICo")
	}
}

func TestCustomNodePoolLabelsDoNotExcludeTheConfiguredFlavor(t *testing.T) {
	c, _, claim := fixture(t)
	claim.Labels["demo"] = "nico"
	claim.Spec.Requirements = append(claim.Spec.Requirements, v1.NodeSelectorRequirementWithMinValues{
		Key: "demo", Operator: corev1.NodeSelectorOpIn, Values: []string{"nico"},
	})
	if _, err := c.Create(context.Background(), claim); err != nil {
		t.Fatalf("custom NodePool label should be applied by Karpenter registration, not exclude the flavor: %v", err)
	}
}

func TestCreateRecoversAcceptedLaunchAfterLostResponseAndDeletedSecret(t *testing.T) {
	c, api, claim := fixture(t)
	ctx := context.Background()
	api.createError = errors.New("response lost after NICo accepted launch")
	if _, err := c.Create(ctx, claim); err == nil {
		t.Fatal("expected lost response error")
	}
	if api.creates != 1 {
		t.Fatalf("expected accepted launch, got %d creates", api.creates)
	}
	if err := c.kubeClient.Delete(ctx, &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "bootstrap", Namespace: "system"}}); err != nil {
		t.Fatal(err)
	}
	restarted := New(c.kubeClient, c.secretReader, api, "cluster")
	recovered, err := restarted.Create(ctx, claim)
	if err != nil {
		t.Fatalf("must recover existing infrastructure before reading deleted Secret: %v", err)
	}
	if recovered.Status.ProviderID != "nico://site/workers-abc" || api.creates != 1 {
		t.Fatalf("accepted launch not recovered: providerID=%q, creates=%d", recovered.Status.ProviderID, api.creates)
	}
}

func TestRecreatedNodeClassDoesNotChangeExistingInstanceShape(t *testing.T) {
	c, _, claim := fixture(t)
	ctx := context.Background()
	created, err := c.Create(ctx, claim)
	if err != nil {
		t.Fatal(err)
	}
	class, err := c.nodeClass(ctx, "default")
	if err != nil {
		t.Fatal(err)
	}
	if err := c.kubeClient.Delete(ctx, class); err != nil {
		t.Fatal(err)
	}
	class.UID = "replacement-nodeclass-uid"
	class.ResourceVersion = ""
	class.Spec.Capacity[corev1.ResourceCPU] = resource.MustParse("64")
	class.Spec.Architecture = "amd64"
	if err := c.kubeClient.Create(ctx, class); err != nil {
		t.Fatal(err)
	}
	got, err := c.Get(ctx, created.Status.ProviderID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status.ProviderID != created.Status.ProviderID || got.UID != claim.UID {
		t.Fatal("existing instance identity was lost")
	}
	if len(got.Status.Capacity) != 0 || len(got.Status.Allocatable) != 0 || got.Labels[corev1.LabelArchStable] != "" {
		t.Fatalf("reported replacement class shape for existing instance: %+v", got)
	}
	listed, err := c.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(listed) != 1 || len(listed[0].Status.Capacity) != 0 {
		t.Fatalf("List reported replacement class shape: %+v", listed)
	}
}

func TestUnsupportedRegionAndWindowsBuildCannotTriggerLaunch(t *testing.T) {
	for _, key := range []string{corev1.LabelTopologyRegion, corev1.LabelWindowsBuild} {
		t.Run(key, func(t *testing.T) {
			c, api, claim := fixture(t)
			claim.Spec.Requirements = append(claim.Spec.Requirements, v1.NodeSelectorRequirementWithMinValues{Key: key, Operator: corev1.NodeSelectorOpIn, Values: []string{"unsupported"}})
			if _, err := c.Create(context.Background(), claim); !karpenter.IsInsufficientCapacityError(err) {
				t.Fatalf("expected unsupported well-known label to reject launch, got %v", err)
			}
			if api.creates != 0 {
				t.Fatal("launched a worker that cannot satisfy the label selector")
			}
		})
	}
}
