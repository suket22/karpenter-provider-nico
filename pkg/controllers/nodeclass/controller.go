// SPDX-License-Identifier: Apache-2.0
package nodeclass

import (
	"context"
	"time"

	"github.com/awslabs/operatorpkg/status"
	"k8s.io/apimachinery/pkg/api/equality"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/manager"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"github.com/suket22/karpenter-provider-nico/pkg/apis/v1alpha1"
)

type Validator interface {
	ValidateNodeClass(context.Context, *v1alpha1.NICoNodeClass) error
}

type Controller struct {
	client    client.Client
	validator Validator
}

func New(kubeClient client.Client, validator Validator) *Controller {
	return &Controller{client: kubeClient, validator: validator}
}
func (c *Controller) Name() string { return "nodeclass.readiness" }
func (c *Controller) Register(ctx context.Context, m manager.Manager) error {
	return ctrl.NewControllerManagedBy(m).Named(c.Name()).For(&v1alpha1.NICoNodeClass{}).Complete(reconcile.AsReconciler(c.client, c))
}
func (c *Controller) Reconcile(ctx context.Context, class *v1alpha1.NICoNodeClass) (reconcile.Result, error) {
	stored := class.DeepCopy()
	if err := c.validator.ValidateNodeClass(ctx, class); err != nil {
		class.StatusConditions().SetFalse(status.ConditionReady, "InvalidConfiguration", err.Error())
	} else {
		class.StatusConditions().SetTrue(status.ConditionReady)
	}
	if !equality.Semantic.DeepEqual(stored.Status, class.Status) {
		if err := c.client.Status().Patch(ctx, class, client.MergeFrom(stored)); err != nil {
			return reconcile.Result{}, client.IgnoreNotFound(err)
		}
	}
	// Periodically recheck bootstrap Secret changes without watching every Secret.
	return reconcile.Result{RequeueAfter: 30 * time.Second}, nil
}
