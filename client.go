// Package rawtree is a Go client for the RawTree API.
//
// rawtree.gen.go is generated from openapi.json. Do not edit it. This file
// adds what the spec does not describe: authentication, regional routing and
// API errors.
package rawtree

//go:generate go run github.com/oapi-codegen/oapi-codegen/v2/cmd/oapi-codegen@v2.9.0 -config oapi-codegen.yaml openapi.json

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
)

// DefaultURL is the global RawTree API.
const DefaultURL = "https://api.rawtree.com"

// Client calls the global API. API keys (rt_...) work on all data-plane
// operations here, because the global router routes them from the key.
//
// Clusters, connectors, service accounts and federation need a user access
// token (OAuth or session JWT). The API rejects API keys and workload
// federation tokens on those operations. Cluster-scoped operations need
// Regional with the deployment from FindCluster.
type Client struct {
	*ClientWithResponses
	url    string
	opts   []ClientOption
	mu     sync.Mutex
	routes map[string]ClusterRoute
}

// New returns a client for url (DefaultURL if empty) that sends token as a
// bearer token. opts go to every generated client, global and regional.
// The HTTP timeout is 60 seconds; WithHTTPClient in opts replaces it.
func New(url, token string, opts ...ClientOption) (*Client, error) {
	if url == "" {
		url = DefaultURL
	}
	auth := WithRequestEditorFn(func(_ context.Context, req *http.Request) error {
		req.Header.Set("Authorization", "Bearer "+token)
		if req.Header.Get("User-Agent") == "" {
			req.Header.Set("User-Agent", "rawtree-sdk-go")
		}
		return nil
	})
	defaults := []ClientOption{WithHTTPClient(&http.Client{Timeout: 60 * time.Second}), auth}
	c := &Client{url: strings.TrimRight(url, "/"), opts: append(defaults, opts...)}
	var err error
	c.ClientWithResponses, err = NewClientWithResponses(c.url, c.opts...)
	return c, err
}

// Deployment is the regional deployment that serves a cluster. The zero
// value is the default deployment, which the API URL serves with no routing.
type Deployment struct {
	ID     string
	Region string
}

var hexID = regexp.MustCompile(`^([0-9a-f]{8}|[0-9a-f]{32})$`)
var cloudRegion = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)+-[1-9][0-9]*$`)

// valid matches the rtree CLI check, so a bad API value cannot build a host name.
func (d Deployment) valid() bool {
	return hexID.MatchString(d.ID) && len(d.Region) <= 63 && cloudRegion.MatchString(d.Region)
}

// Regional returns a client for one deployment. On the hosted API the host
// becomes api.<id>.<region>.aws.rawtree.com. Other URLs (local gateways,
// tests) are kept, and the routing headers select the deployment. The
// default deployment gets a client on the API URL with no routing headers.
func (c *Client) Regional(d Deployment) (*ClientWithResponses, error) {
	if d == (Deployment{}) {
		return NewClientWithResponses(c.url, c.opts...)
	}
	if !d.valid() {
		return nil, fmt.Errorf("invalid deployment %q in region %q", d.ID, d.Region)
	}
	url := c.url
	if url == DefaultURL || url == "https://api.rawtree.dev" {
		url = strings.Replace(url, "api.", fmt.Sprintf("api.%s.%s.aws.", d.ID, d.Region), 1)
	}
	route := WithRequestEditorFn(func(_ context.Context, req *http.Request) error {
		req.Header.Set("X-RawTree-Deployment-Id", d.ID)
		req.Header.Set("X-RawTree-Region", d.Region)
		return nil
	})
	// Clip: c.opts can have spare capacity, and concurrent appends would share it.
	return NewClientWithResponses(url, append(slices.Clip(c.opts), route)...)
}

// OrganizationID returns the ID of an organization, from its name or ID.
func (c *Client) OrganizationID(ctx context.Context, nameOrID string) (string, error) {
	resp, err := c.OrganizationsListWithResponse(ctx)
	if err == nil {
		err = expectJSON(resp.StatusCode(), resp.Body, resp.JSON200 != nil)
	}
	if err != nil {
		return "", err
	}
	for _, o := range resp.JSON200.Organizations {
		if o.Name == nameOrID || o.OrganizationId == nameOrID {
			return o.OrganizationId, nil
		}
	}
	return "", fmt.Errorf("organization %q not found for this token", nameOrID)
}

// ClusterRoute is a cluster ID and the deployment that serves it.
type ClusterRoute struct {
	ID         string
	Deployment Deployment
}

// FindCluster resolves a cluster name or ID to its ID and deployment. It asks
// each enabled region of the organization, like the rtree CLI. A region with
// no deployment ID is served by the default deployment.
// ponytail: cached for the life of the client, a cluster does not move regions.
func (c *Client) FindCluster(ctx context.Context, orgID, cluster string) (ClusterRoute, error) {
	c.mu.Lock()
	route, ok := c.routes[orgID+"/"+cluster]
	c.mu.Unlock()
	if ok {
		return route, nil
	}
	org, err := uuid.Parse(orgID)
	if err != nil {
		return ClusterRoute{}, fmt.Errorf("organization ID %q: %w", orgID, err)
	}
	regions, err := c.RegionsListWithResponse(ctx, &RegionsListParams{OrganizationId: &org})
	if err == nil {
		err = expectJSON(regions.StatusCode(), regions.Body, regions.JSON200 != nil)
	}
	if err != nil {
		return ClusterRoute{}, err
	}
	seen := map[Deployment]bool{}
	var lastErr error
	for _, r := range regions.JSON200.Regions {
		var rd Deployment
		// Get fails for null and for a field the API left out: both mean the default deployment.
		if id, err := r.DeploymentId.Get(); err == nil {
			rd = Deployment{ID: id, Region: r.CloudRegion}
			if !rd.valid() {
				continue
			}
		}
		if !r.Enabled || seen[rd] {
			continue
		}
		seen[rd] = true
		rc, err := c.Regional(rd)
		if err != nil {
			return ClusterRoute{}, err
		}
		list, err := rc.ClustersListWithResponse(ctx, &ClustersListParams{XRawTreeOrganizationId: &org})
		if err == nil {
			err = expectJSON(list.StatusCode(), list.Body, list.JSON200 != nil)
		}
		if err != nil {
			lastErr = err
			continue
		}
		for _, cl := range list.JSON200.Clusters {
			if cl.Id != cluster && cl.Name != cluster {
				continue
			}
			found := ClusterRoute{ID: cl.Id, Deployment: rd}
			// The cluster reports its own deployment when it differs from the region's.
			id, errID := cl.DeploymentId.Get()
			region, errRegion := cl.CloudRegion.Get()
			if errID == nil && errRegion == nil {
				if own := (Deployment{ID: id, Region: region}); own.valid() {
					found.Deployment = own
				}
			}
			c.mu.Lock()
			if c.routes == nil {
				c.routes = map[string]ClusterRoute{}
			}
			c.routes[orgID+"/"+cl.Id] = found
			c.routes[orgID+"/"+cl.Name] = found
			c.mu.Unlock()
			return found, nil
		}
	}
	if lastErr != nil {
		return ClusterRoute{}, fmt.Errorf("cluster %q not found; a region lookup failed: %w", cluster, lastErr)
	}
	return ClusterRoute{}, fmt.Errorf("cluster %q not found", cluster)
}

// ForgetCluster removes a cached route, for example after a cluster is deleted.
func (c *Client) ForgetCluster(orgID string, ids ...string) {
	c.mu.Lock()
	for _, id := range ids {
		delete(c.routes, orgID+"/"+id)
	}
	c.mu.Unlock()
}

// APIError is a non-2xx API response.
type APIError struct {
	Status  int    `json:"-"`
	Code    string `json:"error"`
	Message string `json:"message"`
	Hint    string `json:"hint"`
	Body    string `json:"-"`
}

func (e *APIError) Error() string {
	msg := fmt.Sprintf("rawtree API %d", e.Status)
	if e.Code != "" {
		msg += " " + e.Code
	}
	if e.Message != "" {
		msg += ": " + e.Message
	} else if e.Body != "" {
		msg += ": " + e.Body
	}
	if e.Hint != "" {
		msg += " (" + e.Hint + ")"
	}
	return msg
}

// IsNotFound reports whether err is an API 404.
func IsNotFound(err error) bool {
	var e *APIError
	return errors.As(err, &e) && e.Status == http.StatusNotFound
}

// CheckResponse returns an *APIError for a non-2xx status, else nil.
// Use it with the Resp types: CheckResponse(resp.StatusCode(), resp.Body).
func CheckResponse(status int, body []byte) error {
	if status >= 200 && status < 300 {
		return nil
	}
	e := &APIError{Status: status, Body: strings.TrimSpace(string(body))}
	_ = json.Unmarshal(body, e)
	return e
}

// expectJSON is CheckResponse plus a check that a 2xx response had a JSON body.
func expectJSON(status int, body []byte, decoded bool) error {
	if err := CheckResponse(status, body); err != nil {
		return err
	}
	if !decoded {
		return fmt.Errorf("rawtree API %d: unexpected response body", status)
	}
	return nil
}
