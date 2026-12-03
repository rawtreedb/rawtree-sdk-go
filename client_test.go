package rawtree

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

const testOrg = "00000000-0000-4000-8000-000000000001"

// TestRouting checks the access-token path: regions of the organization,
// cluster lookup per deployment, then a regional call with routing headers.
func TestRouting(t *testing.T) {
	var routed *http.Request
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-token" {
			t.Errorf("auth header: %q", r.Header.Get("Authorization"))
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/organizations":
			_, _ = w.Write([]byte(`{"organizations":[{"organization_id":"` + testOrg + `","name":"acme","plan_id":"p","role":null}]}`))
		case "/v1/regions":
			if r.URL.Query().Get("organization_id") != testOrg {
				t.Errorf("regions query: %s", r.URL.RawQuery)
			}
			_, _ = w.Write([]byte(`{"regions":[
				{"id":"r0","name":"off","cloud_region":"eu-west-1","deployment_id":"0000aaaa","enabled":false,"created_at":"","updated_at":""},
				{"id":"r1","name":"use1","cloud_region":"us-east-1","deployment_id":"0000bbbb","enabled":true,"created_at":"","updated_at":""}]}`))
		case "/v1/clusters":
			if r.Header.Get("X-RawTree-Deployment-Id") != "0000bbbb" || r.Header.Get("X-RawTree-Organization-Id") != testOrg {
				t.Errorf("cluster list not routed: %v", r.Header)
			}
			_, _ = w.Write([]byte(`{"clusters":[{"id":"c-1","name":"prod","deployment_id":"0000bbbb","cloud_region":"us-east-1","status":{"label":"Running","message":null,"phase":"running","ready":true},"created_at":"","idle_timeout_minutes":0,"can_pause":false,"can_resume":false}]}`))
		case "/v1/databases":
			routed = r
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":"not_found","message":"no database","hint":""}`))
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	}))
	defer srv.Close()

	ctx := context.Background()
	c, err := New(srv.URL, "test-token")
	if err != nil {
		t.Fatal(err)
	}
	org, err := c.OrganizationID(ctx, "acme")
	if err != nil || org != testOrg {
		t.Fatalf("OrganizationID: %q %v", org, err)
	}
	d, err := c.ClusterDeployment(ctx, org, "prod")
	if err != nil || d != (Deployment{ID: "0000bbbb", Region: "us-east-1"}) {
		t.Fatalf("ClusterDeployment: %+v %v", d, err)
	}
	// The ID resolves from the cache, with no new requests.
	if d2, err := c.ClusterDeployment(ctx, org, "c-1"); err != nil || d2 != d {
		t.Errorf("cache by id: %+v %v", d2, err)
	}

	rc, err := c.Regional(d)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := rc.DatabasesListWithResponse(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := CheckResponse(resp.StatusCode(), resp.Body); !IsNotFound(err) || err.Error() != "rawtree API 404 not_found: no database" {
		t.Errorf("want 404 APIError, got %v", err)
	}
	if routed.Header.Get("X-RawTree-Region") != "us-east-1" {
		t.Errorf("regional call headers: %v", routed.Header)
	}
}

func TestRegionalURL(t *testing.T) {
	c, _ := New("", "t")
	rc, err := c.Regional(Deployment{ID: "0000bbbb", Region: "us-east-1"})
	if err != nil {
		t.Fatal(err)
	}
	if got := rc.ClientInterface.(*BaseClient).Server; got != "https://api.0000bbbb.us-east-1.aws.rawtree.com/" {
		t.Errorf("hosted: %s", got)
	}
	for _, bad := range []Deployment{{ID: "x.evil.com/", Region: "us-east-1"}, {ID: "0000bbbb", Region: "us-east-01"}} {
		if _, err := c.Regional(bad); err == nil {
			t.Errorf("want error for %+v", bad)
		}
	}
}
