package commands

import (
	"testing"

	"github.com/GPULab-AI/gpulab-cli/internal/api"
	"github.com/GPULab-AI/gpulab-cli/internal/output"
)

func TestStaleness_NaiveVolumeMtimeMatchesReplicaServerOffset(t *testing.T) {
	replicas := []api.ServerlessReplica{
		{UUID: "fresh-1", CreatedAt: "2026-12-12T16:46:32+05:30"},
		{UUID: "stale-1", CreatedAt: "2026-12-12T15:27:00+05:30"},
	}

	loc := inferServerLocation(replicas)
	_, offset := output.ParseTimestampInLocation("2026-12-12T16:44:22", loc)
	if !offset {
		t.Fatal("expected valid naive parse")
	}
	newest, ok := output.ParseTimestampInLocation("2026-12-12T16:44:22", loc)
	if !ok {
		t.Fatal("failed to parse volume mtime")
	}

	res := evaluateReplicaStaleness(replicas, "server/boxes.py", newest)
	if res["fresh-1"].Stale {
		t.Fatalf("fresh-1 created at 16:46:32+05:30 should NOT be stale vs 16:44:22 volume mtime")
	}
	if !res["stale-1"].Stale {
		t.Fatalf("stale-1 created at 15:27:00+05:30 SHOULD be stale vs 16:44:22 volume mtime")
	}
}

func TestStaleness_UTCReplicasKeepUTCBaseline(t *testing.T) {
	replicas := []api.ServerlessReplica{
		{UUID: "fresh-utc", CreatedAt: "2026-12-12T11:20:00Z"},
		{UUID: "stale-utc", CreatedAt: "2026-12-12T11:10:00Z"},
	}
	loc := inferServerLocation(replicas)
	newest, ok := output.ParseTimestampInLocation("2026-12-12T11:14:22", loc)
	if !ok {
		t.Fatal("failed to parse UTC naive mtime")
	}

	res := evaluateReplicaStaleness(replicas, "server/boxes.py", newest)
	if res["fresh-utc"].Stale {
		t.Fatalf("fresh-utc should not be stale")
	}
	if !res["stale-utc"].Stale {
		t.Fatalf("stale-utc should be stale")
	}
}
