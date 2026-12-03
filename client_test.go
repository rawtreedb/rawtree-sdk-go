package rawtree

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

const testOrg = "00000000-0000-4000-8000-000000000001"

func testCluster(id, name, dep string) string {
	d := "null"
	if dep != "" {
		d = `"` + dep + `"`
	}
	return `{"id":"` + id + `","name":"` + name + `","deployment_id":` + d + `,"cloud_region":"us-east-1",` +
		`"status":{"label":"Running","message":null,"phase":"running","ready":true},` +
		`"created_at":"","idle_timeout_minutes":0,"can_pause":false,"can_resume":false}`
}

// TestRouting checks the access-token path: regions of the organization,
// cluster lookup per deployment, then a regional call with routing headers.
// One region has no deployment ID, so the default deployment serves it.
func TestRouting(t *testing.T) {
	var routed *http.Request
	clusterLists := 0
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
				{"id":"r1","name":"default","cloud_region":"us-east-1","deployment_id":null,"enabled":true,"created_at":"","updated_at":""},
				{"id":"r2","name":"use1","cloud_region":"us-east-1","deployment_id":"0000bbbb","enabled":true,"created_at":"","updated_at":""}]}`))
		case "/v1/clusters":
			clusterLists++
			if r.Header.Get("X-RawTree-Organization-Id") != testOrg {
				t.Errorf("cluster list without organization: %v", r.Header)
			}
			switch r.Header.Get("X-RawTree-Deployment-Id") {
			case "":
				_, _ = w.Write([]byte(`{"clusters":[` + testCluster("c-0", "dev", "") + `]}`))
			case "0000bbbb":
				_, _ = w.Write([]byte(`{"clusters":[` + testCluster("c-1", "prod", "0000bbbb") + `]}`))
			default:
				t.Errorf("cluster list routed to %v", r.Header)
			}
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

	dev, err := c.FindCluster(ctx, org, "dev")
	if err != nil || dev != (ClusterRoute{ID: "c-0"}) {
		t.Fatalf("cluster on the default deployment: %+v %v", dev, err)
	}
	prod, err := c.FindCluster(ctx, org, "prod")
	want := ClusterRoute{ID: "c-1", Deployment: Deployment{ID: "0000bbbb", Region: "us-east-1"}}
	if err != nil || prod != want {
		t.Fatalf("regional cluster: %+v %v", prod, err)
	}
	// The ID resolves from the cache, with no new requests.
	before := clusterLists
	if p, err := c.FindCluster(ctx, org, "c-1"); err != nil || p != want || clusterLists != before {
		t.Errorf("cache by id: %+v %v", p, err)
	}

	rc, err := c.Regional(prod.Deployment)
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
	server := func(d Deployment) string {
		rc, err := c.Regional(d)
		if err != nil {
			t.Fatalf("%+v: %v", d, err)
		}
		return rc.ClientInterface.(*BaseClient).Server
	}
	if got := server(Deployment{ID: "0000bbbb", Region: "us-east-1"}); got != "https://api.0000bbbb.us-east-1.aws.rawtree.com/" {
		t.Errorf("hosted: %s", got)
	}
	if got := server(Deployment{}); got != "https://api.rawtree.com/" {
		t.Errorf("default deployment: %s", got)
	}
	for _, bad := range []Deployment{{ID: "x.evil.com/", Region: "us-east-1"}, {ID: "0000bbbb", Region: "us-east-01"}} {
		if _, err := c.Regional(bad); err == nil {
			t.Errorf("want error for %+v", bad)
		}
	}
}

func TestDefaultTimeout(t *testing.T) {
	c, _ := New("", "t")
	if hc, ok := c.ClientInterface.(*BaseClient).Client.(*http.Client); !ok || hc.Timeout != 60*time.Second {
		t.Errorf("default HTTP client: %#v", c.ClientInterface.(*BaseClient).Client)
	}
	mine := &http.Client{Timeout: time.Second}
	c, _ = New("", "t", WithHTTPClient(mine))
	if c.ClientInterface.(*BaseClient).Client != mine {
		t.Error("WithHTTPClient must replace the default")
	}
}

// The HTTP status must win over a status key in the error body.
func TestCheckResponseKeepsStatus(t *testing.T) {
	err := CheckResponse(http.StatusNotFound, []byte(`{"error":"not_found","message":"m","hint":"","status":200,"body":"x"}`))
	if !IsNotFound(err) || err.(*APIError).Body != `{"error":"not_found","message":"m","hint":"","status":200,"body":"x"}` {
		t.Errorf("got %#v", err)
	}
}

// Regional clients made at the same time must keep their own routing headers,
// also when New got an extra option (which gives c.opts spare capacity).
func TestRegionalConcurrent(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"databases":[]}`))
	}))
	defer srv.Close()
	extra := WithRequestEditorFn(func(context.Context, *http.Request) error { return nil })
	c, err := New(srv.URL, "t", extra)
	if err != nil {
		t.Fatal(err)
	}
	deps := []Deployment{{"0000aaa1", "us-east-1"}, {"0000aaa2", "us-east-1"}, {"0000aaa3", "eu-west-1"}, {"0000aaa4", "eu-west-1"}}
	var wg sync.WaitGroup
	for _, d := range deps {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 50 {
				rc, err := c.Regional(d)
				if err != nil {
					t.Error(err)
					return
				}
				resp, err := rc.DatabasesListWithResponse(context.Background(), nil)
				if err != nil {
					t.Error(err)
					return
				}
				if got := resp.HTTPResponse.Request.Header.Get("X-RawTree-Deployment-Id"); got != d.ID {
					t.Errorf("client for %s sent %s", d.ID, got)
					return
				}
			}
		}()
	}
	wg.Wait()
}

// Request bodies leave out the fields that are not set, and keep an explicit null.
func TestNullableRequestFields(t *testing.T) {
	var u UpdateTableRequest
	u.Ttl.SetNull()
	for _, c := range []struct {
		body any
		want string
	}{
		{CreateApiKeyRequest{Name: "k"}, `{"name":"k"}`},
		{u, `{"ttl":null}`},
	} {
		if b, err := json.Marshal(c.body); err != nil || string(b) != c.want {
			t.Errorf("got %s %v, want %s", b, err, c.want)
		}
	}
}
