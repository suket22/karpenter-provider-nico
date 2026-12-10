// SPDX-License-Identifier: Apache-2.0

// Package nico implements the small NICo REST surface needed by Karpenter.
package nico

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

var ErrNotFound = errors.New("NICo instance not found")

type Config struct {
	Endpoint   string
	OrgID      string
	Token      string
	APIName    string
	HTTPClient *http.Client
}

type Client struct {
	baseURL string
	token   string
	http    *http.Client
}

type APIError struct {
	StatusCode int
	Body       string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("NICo API returned HTTP %d: %s", e.StatusCode, e.Body)
}
func (e *APIError) Is(target error) bool {
	return target == ErrNotFound && e.StatusCode == http.StatusNotFound
}

type InterfaceRequest struct {
	SubnetID    string `json:"subnetId,omitempty"`
	VPCPrefixID string `json:"vpcPrefixId,omitempty"`
}

type CreateRequest struct {
	Name           string             `json:"name"`
	TenantID       string             `json:"tenantId"`
	InstanceTypeID string             `json:"instanceTypeId"`
	VPCID          string             `json:"vpcId"`
	UserData       string             `json:"userData,omitempty"`
	IpxeScript     string             `json:"ipxeScript,omitempty"`
	Labels         map[string]string  `json:"labels,omitempty"`
	Interfaces     []InterfaceRequest `json:"interfaces"`
	SSHKeyGroupIDs []string           `json:"sshKeyGroupIds,omitempty"`
}

type Interface struct {
	IPAddresses []string `json:"ipAddresses"`
}

type Instance struct {
	ID             string            `json:"id"`
	Name           string            `json:"name"`
	TenantID       string            `json:"tenantId"`
	SiteID         string            `json:"siteId"`
	VPCID          string            `json:"vpcId"`
	InstanceTypeID string            `json:"instanceTypeId"`
	Status         string            `json:"status"`
	Labels         map[string]string `json:"labels"`
	Interfaces     []Interface       `json:"interfaces"`
}

func New(cfg Config) (*Client, error) {
	u, err := url.Parse(strings.TrimRight(cfg.Endpoint, "/"))
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("NICo endpoint must be an http(s) URL without credentials, query, or fragment")
	}
	if cfg.OrgID == "" || strings.ContainsAny(cfg.OrgID, "/?#") || strings.TrimSpace(cfg.Token) == "" {
		return nil, errors.New("NICo org ID and bearer token are required")
	}
	if cfg.APIName == "" {
		cfg.APIName = "carbide"
	}
	if cfg.APIName != "carbide" && cfg.APIName != "forge" {
		return nil, errors.New("NICo API name must be carbide or forge")
	}
	if cfg.HTTPClient == nil {
		cfg.HTTPClient = &http.Client{Timeout: 2 * time.Minute}
	}
	return &Client{baseURL: u.String() + "/v2/org/" + url.PathEscape(cfg.OrgID) + "/" + cfg.APIName, token: cfg.Token, http: cfg.HTTPClient}, nil
}

func (c *Client) Create(ctx context.Context, request CreateRequest) (*Instance, error) {
	var instance Instance
	if err := c.request(ctx, http.MethodPost, "/instance", nil, request, &instance); err != nil {
		return nil, err
	}
	return &instance, nil
}

// FindByName returns a unique match. Ownership and site checks belong to the provider.
func (c *Client) FindByName(ctx context.Context, name string) (*Instance, error) {
	instances, err := c.list(ctx, url.Values{"name": {name}})
	if err != nil {
		return nil, err
	}
	var matches []Instance
	for _, instance := range instances {
		if instance.Name == name {
			matches = append(matches, instance)
		}
	}
	if len(matches) == 0 {
		return nil, ErrNotFound
	}
	if len(matches) != 1 {
		return nil, fmt.Errorf("NICo instance name %q is ambiguous across sites", name)
	}
	return &matches[0], nil
}

func (c *Client) List(ctx context.Context) ([]Instance, error) { return c.list(ctx, url.Values{}) }

func (c *Client) list(ctx context.Context, query url.Values) ([]Instance, error) {
	const pageSize = 100
	instances := []Instance{}
	query.Set("pageSize", strconv.Itoa(pageSize))
	query.Set("orderBy", "CREATED_ASC")
	for page := 1; ; page++ {
		query.Set("pageNumber", strconv.Itoa(page))
		var batch []Instance
		if err := c.request(ctx, http.MethodGet, "/instance", query, nil, &batch); err != nil {
			return nil, err
		}
		instances = append(instances, batch...)
		if len(batch) < pageSize {
			return instances, nil
		}
	}
}

// Delete succeeds for an already-absent instance, allowing reconciliation retries.
func (c *Client) Delete(ctx context.Context, id string) error {
	err := c.request(ctx, http.MethodDelete, "/instance/"+url.PathEscape(id), nil, nil, nil)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	return err
}

func (c *Client) request(ctx context.Context, method, path string, query url.Values, input, output any) error {
	var body io.Reader
	if input != nil {
		encoded, err := json.Marshal(input)
		if err != nil {
			return fmt.Errorf("encode NICo request: %w", err)
		}
		body = bytes.NewReader(encoded)
	}
	target := c.baseURL + path
	if len(query) > 0 {
		target += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, target, body)
	if err != nil {
		return fmt.Errorf("construct NICo request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Accept", "application/json")
	if input != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("call NICo API: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		message, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return &APIError{StatusCode: resp.StatusCode, Body: strings.TrimSpace(string(message))}
	}
	if output != nil {
		if err := json.NewDecoder(io.LimitReader(resp.Body, 32<<20)).Decode(output); err != nil {
			return fmt.Errorf("decode NICo response: %w", err)
		}
	}
	return nil
}
