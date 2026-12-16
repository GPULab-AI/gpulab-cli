package commands

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/GPULab-AI/gpulab-cli/internal/api"
	"github.com/spf13/cobra"
)

type recordedRequest struct {
	Method  string
	Path    string
	Query   string
	IfMatch string
	Body    map[string]interface{}
}

// fakeServerlessBackend serves one endpoint and records writes.
type fakeServerlessBackend struct {
	mu            sync.Mutex
	requests      []recordedRequest
	configVersion string
	patchStatus   int
}

func (f *fakeServerlessBackend) handler(t *testing.T) http.HandlerFunc {
	service := map[string]interface{}{
		"id": 7, "uuid": "svc-uuid-1234", "name": "Old Name", "endpoint_key": "abc123xyz",
		"is_enabled": true, "template_id": 3, "gpu_type_id": 1, "gpu_count": 1, "memory": 32,
		"endpoint_port": 8000, "health_check_path": "/health", "min_replicas": 2, "max_replicas": 4,
		"max_concurrent_requests": 1, "idle_timeout_seconds": 60, "cold_start_timeout_seconds": 300,
		"request_timeout_seconds": 600, "image_pull_policy": "cached", "autoscaling_policy_code": nil,
		"environment_variables_map": map[string]string{"HF_TOKEN": "secret"},
	}
	if f.configVersion != "" {
		service["config_version"] = f.configVersion
	}

	return func(w http.ResponseWriter, r *http.Request) {
		var body map[string]interface{}
		if raw, _ := io.ReadAll(r.Body); len(raw) > 0 {
			if err := json.Unmarshal(raw, &body); err != nil {
				t.Errorf("bad json body: %v", err)
			}
		}
		f.mu.Lock()
		f.requests = append(f.requests, recordedRequest{r.Method, r.URL.Path, r.URL.RawQuery, r.Header.Get("If-Match"), body})
		f.mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/serverless":
			json.NewEncoder(w).Encode(map[string]interface{}{"data": []interface{}{service}})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/serverless/svc-uuid-1234":
			json.NewEncoder(w).Encode(map[string]interface{}{"data": service, "replicas": []interface{}{}})
		case r.Method == http.MethodPatch && r.URL.Path == "/v1/serverless/svc-uuid-1234":
			if f.patchStatus != 0 {
				w.WriteHeader(f.patchStatus)
				json.NewEncoder(w).Encode(map[string]string{"message": "The endpoint changed since you read it."})
				return
			}
			json.NewEncoder(w).Encode(map[string]interface{}{"status": "success", "data": service})
		case r.Method == http.MethodPut && r.URL.Path == "/v1/serverless/svc-uuid-1234":
			json.NewEncoder(w).Encode(map[string]interface{}{"status": "success", "data": service})
		default:
			w.WriteHeader(http.StatusNotFound)
			json.NewEncoder(w).Encode(map[string]string{"message": "not found"})
		}
	}
}

func (f *fakeServerlessBackend) writes() []recordedRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []recordedRequest
	for _, r := range f.requests {
		if r.Method != http.MethodGet {
			out = append(out, r)
		}
	}
	return out
}

// runServerlessUpdate runs the real update RunE on a fresh command, so flag
// "changed" state does not leak between tests.
func runServerlessUpdate(t *testing.T, backend *fakeServerlessBackend, flags map[string]string) error {
	t.Helper()
	server := httptest.NewServer(backend.handler(t))
	t.Cleanup(server.Close)
	t.Setenv("GPULAB_API_KEY", "test-key")
	t.Setenv("GPULAB_API_URL", server.URL)

	cmd := &cobra.Command{Use: "update", RunE: serverlessUpdateCmd.RunE}
	addServerlessWriteFlags(cmd, false)
	cmd.Flags().BoolVar(&serverlessForceUpdate, "force", false, "")
	for name, value := range flags {
		if err := cmd.Flags().Set(name, value); err != nil {
			t.Fatalf("set --%s: %v", name, err)
		}
	}
	return cmd.RunE(cmd, []string{"svc-uuid-1234"})
}

func TestServerlessUpdateSendsOnlyChangedFieldsWithIfMatch(t *testing.T) {
	backend := &fakeServerlessBackend{configVersion: "v1abc"}
	if err := runServerlessUpdate(t, backend, map[string]string{"min-replicas": "0", "name": "[UC prod] New"}); err != nil {
		t.Fatalf("update: %v", err)
	}

	writes := backend.writes()
	if len(writes) != 1 || writes[0].Method != http.MethodPatch {
		t.Fatalf("want exactly one PATCH, got %+v", writes)
	}
	want := map[string]interface{}{"min_replicas": float64(0), "name": "[UC prod] New"}
	if !reflect.DeepEqual(writes[0].Body, want) {
		t.Fatalf("PATCH body = %v, want %v (no other fields, no env)", writes[0].Body, want)
	}
	if writes[0].IfMatch != `"v1abc"` {
		t.Fatalf("If-Match = %q, want the config_version from GET", writes[0].IfMatch)
	}
}

func TestServerlessUpdateConflictIsReportedAndNotRetriedAsPut(t *testing.T) {
	backend := &fakeServerlessBackend{configVersion: "v1abc", patchStatus: http.StatusConflict}
	err := runServerlessUpdate(t, backend, map[string]string{"max-replicas": "8"})
	if err == nil || !strings.Contains(err.Error(), "changed after this command read it") || !strings.Contains(err.Error(), "--force") {
		t.Fatalf("want conflict error, got %v", err)
	}
	for _, w := range backend.writes() {
		if w.Method == http.MethodPut {
			t.Fatalf("a conflict must not fall back to a full PUT: %+v", backend.writes())
		}
	}
}

func TestServerlessUpdateForceSkipsIfMatch(t *testing.T) {
	backend := &fakeServerlessBackend{configVersion: "v1abc"}
	if err := runServerlessUpdate(t, backend, map[string]string{"notes": "x", "force": "true"}); err != nil {
		t.Fatalf("update: %v", err)
	}
	writes := backend.writes()
	if len(writes) != 1 || writes[0].Method != http.MethodPatch || writes[0].IfMatch != "" {
		t.Fatalf("want PATCH without If-Match, got %+v", writes)
	}
}

func TestServerlessUpdateFallsBackToPutOnOldBackends(t *testing.T) {
	backend := &fakeServerlessBackend{} // no config_version → no PATCH support
	if err := runServerlessUpdate(t, backend, map[string]string{"min-replicas": "0"}); err != nil {
		t.Fatalf("update: %v", err)
	}
	writes := backend.writes()
	if len(writes) != 1 || writes[0].Method != http.MethodPut {
		t.Fatalf("want one PUT, got %+v", writes)
	}
	if writes[0].Body["min_replicas"] != float64(0) || writes[0].Body["max_replicas"] != float64(4) || writes[0].Body["name"] != "Old Name" {
		t.Fatalf("PUT must carry the full config with the change applied: %v", writes[0].Body)
	}
}

func TestServerlessUpdateWithNoFlagsChangesNothing(t *testing.T) {
	backend := &fakeServerlessBackend{configVersion: "v1abc"}
	if err := runServerlessUpdate(t, backend, nil); err == nil || !strings.Contains(err.Error(), "nothing to update") {
		t.Fatalf("want nothing-to-update error, got %v", err)
	}
	if len(backend.writes()) != 0 {
		t.Fatalf("no write expected, got %+v", backend.writes())
	}
}

func TestNormalizeIdleWindow(t *testing.T) {
	cases := map[string]string{"7d": "7d", "1d12h": "36h", "36h": "36h", "90m": "90m", "2h30m": "150m", "14d": "14d", "7d30m": "169h", "6d22h30m": "9990m"}
	for in, want := range cases {
		got, err := normalizeIdleWindow(in)
		if err != nil || got != want {
			t.Fatalf("%q: got %q, %v; want %q", in, got, err, want)
		}
	}
	for _, bad := range []string{"", "x", "5m", "36d", "-1h"} {
		if _, err := normalizeIdleWindow(bad); err == nil {
			t.Fatalf("%q: want error", bad)
		}
	}
}

func TestListContainersFilteredSendsQueryAndRenameSendsPatch(t *testing.T) {
	var got []recordedRequest
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]interface{}
		if raw, _ := io.ReadAll(r.Body); len(raw) > 0 {
			json.Unmarshal(raw, &body)
		}
		got = append(got, recordedRequest{r.Method, r.URL.Path, r.URL.RawQuery, "", body})
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodPatch {
			json.NewEncoder(w).Encode(map[string]interface{}{"uuid": "abc", "server_name": "new"})
			return
		}
		json.NewEncoder(w).Encode([]map[string]interface{}{{
			"uuid": "abc", "server_name": "x", "host": "5a9dc7b10c8d40a",
			"gpu_last_active_at": "2026-12-16T10:00:00+00:00", "gpus": []map[string]interface{}{{"gpu_uuid": "GPU-0f1e2d3c-aaaa"}},
		}})
	}))
	defer server.Close()
	client := api.NewClient(server.URL, "k", false)

	containers, err := client.ListContainersFiltered(api.ContainerListFilter{Status: "running,healthy", Owner: "me", Idle: "7d", Template: "My Tpl"})
	if err != nil {
		t.Fatal(err)
	}
	if got[0].Query != "idle=7d&owner=me&status=running%2Chealthy&template=My+Tpl" {
		t.Fatalf("query = %q", got[0].Query)
	}
	if containers[0].Host != "5a9dc7b10c8d40a" || shortGPUUUIDs(containers[0].GPUs) != "0f1e2d3c" || !strings.HasSuffix(lastActiveLabel(containers[0]), " ago") {
		t.Fatalf("columns: host=%q gpus=%q last=%q", containers[0].Host, shortGPUUUIDs(containers[0].GPUs), lastActiveLabel(containers[0]))
	}

	if _, err := client.ListContainers(); err != nil || got[1].Query != "" {
		t.Fatalf("plain ls must send no filters: %q %v", got[1].Query, err)
	}

	if _, err := client.RenameContainer("abc", "new"); err != nil {
		t.Fatal(err)
	}
	last := got[len(got)-1]
	if last.Method != http.MethodPatch || last.Path != "/v1/containers/abc" || !reflect.DeepEqual(last.Body, map[string]interface{}{"name": "new"}) {
		t.Fatalf("rename request = %+v", last)
	}
}

func TestLastActiveLabel(t *testing.T) {
	if got := lastActiveLabel(api.Container{}); got != "-" {
		t.Fatalf("untracked = %q", got)
	}
	if got := lastActiveLabel(api.Container{GPUUsageTrackedSince: "2026-12-01T00:00:00Z"}); got != "never" {
		t.Fatalf("tracked, never active = %q", got)
	}
}
