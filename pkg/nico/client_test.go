// SPDX-License-Identifier: Apache-2.0
package nico

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestClientWireContractAndDeleteRetry(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer example-token" {
			t.Error("missing bearer auth")
		}
		if r.URL.Path != "/v2/org/example/forge/instance" && r.URL.Path != "/v2/org/example/forge/instance/instance-1" {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		switch r.Method {
		case http.MethodPost:
			var req map[string]any
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Error(err)
			}
			if req["tenantId"] != "tenant" || req["instanceTypeId"] != "type" || req["vpcId"] != "vpc" {
				t.Errorf("wrong wire keys: %v", req)
			}
			json.NewEncoder(w).Encode(Instance{ID: "instance-1", Name: "worker"})
		case http.MethodGet:
			if r.URL.Query().Get("name") != "worker" || r.URL.Query().Get("pageNumber") != "1" {
				t.Error("missing name filter or pagination")
			}
			json.NewEncoder(w).Encode([]Instance{{ID: "instance-1", Name: "worker"}})
		case http.MethodDelete:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	c, err := New(Config{Endpoint: server.URL, OrgID: "example", Token: "example-token", APIName: "forge"})
	if err != nil {
		t.Fatal(err)
	}
	instance, err := c.Create(context.Background(), CreateRequest{Name: "worker", TenantID: "tenant", InstanceTypeID: "type", VPCID: "vpc", Interfaces: []InterfaceRequest{{SubnetID: "subnet"}}})
	if err != nil || instance.ID != "instance-1" {
		t.Fatalf("create: %v %v", instance, err)
	}
	if _, err = c.FindByName(context.Background(), "worker"); err != nil {
		t.Fatal(err)
	}
	if err = c.Delete(context.Background(), "instance-1"); err != nil {
		t.Fatalf("delete must tolerate absent instance: %v", err)
	}
}

func TestFindByNameAbsentAndAmbiguous(t *testing.T) {
	for _, tc := range []struct {
		name      string
		instances []Instance
		notFound  bool
	}{{"absent", []Instance{}, true}, {"prefix-only", []Instance{{ID: "1", Name: "worker-other"}}, true}, {"ambiguous", []Instance{{ID: "1", Name: "worker"}, {ID: "2", Name: "worker"}}, false}} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { json.NewEncoder(w).Encode(tc.instances) }))
			defer server.Close()
			c, _ := New(Config{Endpoint: server.URL, OrgID: "example", Token: "example-token"})
			_, err := c.FindByName(context.Background(), "worker")
			if err == nil || errors.Is(err, ErrNotFound) != tc.notFound {
				t.Fatalf("unexpected lookup error: %v", err)
			}
		})
	}
}

func TestFindByNamePaginatesAndRequiresAnExactMatch(t *testing.T) {
	pages := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		pages++
		if r.URL.Query().Get("pageSize") != "100" || r.URL.Query().Get("name") != "worker" {
			t.Error("missing page size or name filter")
		}
		switch r.URL.Query().Get("pageNumber") {
		case "1":
			batch := make([]Instance, 100)
			for i := range batch {
				batch[i] = Instance{ID: "other", Name: "worker-prefix-match"}
			}
			json.NewEncoder(w).Encode(batch)
		case "2":
			json.NewEncoder(w).Encode([]Instance{{ID: "exact", Name: "worker"}})
		default:
			t.Error("unexpected extra page")
			json.NewEncoder(w).Encode([]Instance{})
		}
	}))
	defer server.Close()
	c, _ := New(Config{Endpoint: server.URL, OrgID: "example", Token: "example-token"})
	instance, err := c.FindByName(context.Background(), "worker")
	if err != nil || instance.ID != "exact" || pages != 2 {
		t.Fatalf("lookup across pages: instance=%v, pages=%d, error=%v", instance, pages, err)
	}
}
