// SPDX-License-Identifier: Apache-2.0
package main

import (
	"fmt"
	"net/http"
	"os"
	"time"

	"sigs.k8s.io/karpenter/pkg/cloudprovider/overlay"
	"sigs.k8s.io/karpenter/pkg/controllers"
	"sigs.k8s.io/karpenter/pkg/controllers/state"
	"sigs.k8s.io/karpenter/pkg/operator"

	nicoprovider "github.com/suket22/karpenter-provider-nico/pkg/cloudprovider"
	"github.com/suket22/karpenter-provider-nico/pkg/controllers/nodeclass"
	"github.com/suket22/karpenter-provider-nico/pkg/nico"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() error {
	cluster := os.Getenv("CLUSTER_NAME")
	if cluster == "" {
		return fmt.Errorf("CLUSTER_NAME is required to scope NICo instance ownership")
	}
	timeout := 10 * time.Minute
	if value := os.Getenv("NICO_REQUEST_TIMEOUT"); value != "" {
		var err error
		timeout, err = time.ParseDuration(value)
		if err != nil || timeout <= 0 {
			return fmt.Errorf("NICO_REQUEST_TIMEOUT must be a positive duration")
		}
	}
	api, err := nico.New(nico.Config{Endpoint: os.Getenv("NICO_ENDPOINT"), OrgID: os.Getenv("NICO_ORG_ID"), Token: os.Getenv("NICO_TOKEN"), APIName: os.Getenv("NICO_API_NAME"), HTTPClient: &http.Client{Timeout: timeout}})
	if err != nil {
		return err
	}
	ctx, op := operator.NewOperator()
	provider := nicoprovider.New(op.GetClient(), op.GetAPIReader(), api, cluster)
	decorated := overlay.Decorate(provider, op.GetClient(), op.InstanceTypeStore)
	clusterState := state.NewCluster(op.Clock, op.GetClient(), decorated)
	op.WithControllers(ctx, nodeclass.New(op.GetClient(), provider)).
		WithControllers(ctx, controllers.NewControllers(ctx, op.Manager, op.Clock, op.GetClient(), op.EventRecorder, decorated, provider, clusterState, op.InstanceTypeStore)...).
		Start(ctx)
	return nil
}
