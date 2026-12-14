package rawtree

import (
	"encoding/json"
	"testing"
)

func TestClusterStatusPreservesReadinessDuringDegradation(t *testing.T) {
	var cluster ClusterItem
	err := json.Unmarshal([]byte(`{
		"status":{"phase":"degraded","ready":true,"label":"Degraded","message":"Ingestion is temporarily unavailable.","severity":"warning"},
		"can_pause":false,"can_resume":false,"can_delete":true
	}`), &cluster)
	if err != nil {
		t.Fatal(err)
	}
	status := cluster.Status
	if status.Phase != Degraded || !status.Ready || status.Severity != ClusterStatusSeverityWarning {
		t.Fatalf("unexpected status: %+v", status)
	}
	if status.Label != "Degraded" || status.Message.MustGet() != "Ingestion is temporarily unavailable." {
		t.Fatalf("unexpected copy: %+v", status)
	}
	if cluster.CanPause || cluster.CanResume || !cluster.CanDelete {
		t.Fatal("unexpected cluster capabilities")
	}
}
