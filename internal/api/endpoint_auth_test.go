package api

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestContainerAndCreateResponseUnmarshalAuthAndInternalURLs(t *testing.T) {
	containerJSON := `{
		"uuid": "ct-12345678",
		"server_name": "train-1",
		"status": "running",
		"type": "GPU",
		"public_urls": "https://ct-12345678-8080.gpulab.ai",
		"internal_urls": "http://ct-12345678-8080.internal.gpulab.ai,http://ct-12345678-3000.internal.gpulab.ai",
		"auth_mode": "enforce",
		"has_access_token": true
	}`
	var ct Container
	if err := json.Unmarshal([]byte(containerJSON), &ct); err != nil {
		t.Fatalf("unmarshal container: %v", err)
	}
	if ct.InternalURLs == nil || *ct.InternalURLs != "http://ct-12345678-8080.internal.gpulab.ai,http://ct-12345678-3000.internal.gpulab.ai" {
		t.Fatalf("InternalURLs = %v", ct.InternalURLs)
	}
	if ct.AuthMode != "enforce" || !ct.HasAccessToken {
		t.Fatalf("AuthMode=%q HasAccessToken=%v", ct.AuthMode, ct.HasAccessToken)
	}

	// Null / omitted internal_urls from older backends
	legacyJSON := `{"uuid":"ct-old","server_name":"old","status":"running","type":"GPU","internal_urls":null}`
	var legacy Container
	if err := json.Unmarshal([]byte(legacyJSON), &legacy); err != nil {
		t.Fatalf("unmarshal legacy container: %v", err)
	}
	if legacy.InternalURLs != nil || legacy.AuthMode != "" || legacy.HasAccessToken {
		t.Fatalf("unexpected legacy fields: %+v", legacy)
	}

	createJSON := `{
		"status": "success",
		"message": "creating",
		"container_id": "ct-12345678",
		"server_name": "train-1",
		"server_type": "GPU",
		"server_status": "creating",
		"access_token": "gl_tok_abc123",
		"auth_mode": "enforce",
		"auth_header": "X-GPULab-Token"
	}`
	var createResp CreateContainerResponse
	if err := json.Unmarshal([]byte(createJSON), &createResp); err != nil {
		t.Fatalf("unmarshal create response: %v", err)
	}
	if createResp.AccessToken != "gl_tok_abc123" || createResp.AuthMode != "enforce" || createResp.AuthHeader != "X-GPULab-Token" || createResp.AuthHeaderName() != "X-GPULab-Token" {
		t.Fatalf("unexpected create response: %+v", createResp)
	}

	// Legacy fallback header field and default when omitted
	legacyCreate := CreateContainerResponse{Header: "X-Custom-Token"}
	if got := legacyCreate.AuthHeaderName(); got != "X-Custom-Token" {
		t.Fatalf("AuthHeaderName legacy = %q, want X-Custom-Token", got)
	}
	if got := (&CreateContainerResponse{}).AuthHeaderName(); got != DefaultEndpointAuthHeader {
		t.Fatalf("AuthHeaderName default = %q, want %q", got, DefaultEndpointAuthHeader)
	}
}

func TestServerlessServiceUnmarshalAuthFields(t *testing.T) {
	// Real gpulab-v2 POST /api/v1/serverless returns access_token, auth_mode, auth_header at top level
	topLevelPayload := `{
		"status": "success",
		"message": "created",
		"access_token": "gl_sl_top_secret",
		"auth_mode": "enforce",
		"auth_header": "X-GPULab-Token",
		"data": {
			"id": 7,
			"uuid": "sl-uuid-123",
			"name": "llama-api",
			"endpoint_key": "m19nv5t94z",
			"endpoint_url": "https://gpulab.ai/api/serverless/m19nv5t94z",
			"auth_mode": "log",
			"has_access_token": true
		}
	}`
	var topResp ServerlessWriteResponse
	if err := json.Unmarshal([]byte(topLevelPayload), &topResp); err != nil {
		t.Fatalf("unmarshal top-level serverless response: %v", err)
	}
	if topResp.EffectiveAccessToken() != "gl_sl_top_secret" || topResp.EffectiveAuthMode() != "enforce" || topResp.EffectiveAuthHeader() != "X-GPULab-Token" {
		t.Fatalf("unexpected effective serverless fields: tok=%q mode=%q hdr=%q",
			topResp.EffectiveAccessToken(), topResp.EffectiveAuthMode(), topResp.EffectiveAuthHeader())
	}

	// Nested data fallback
	nestedPayload := `{
		"status": "success",
		"message": "created",
		"data": {
			"id": 7,
			"uuid": "sl-uuid-123",
			"name": "llama-api",
			"endpoint_key": "m19nv5t94z",
			"endpoint_url": "https://gpulab.ai/api/serverless/m19nv5t94z",
			"auth_mode": "log",
			"has_access_token": true,
			"access_token": "gl_sl_secret999"
		}
	}`
	var resp ServerlessWriteResponse
	if err := json.Unmarshal([]byte(nestedPayload), &resp); err != nil {
		t.Fatalf("unmarshal serverless response: %v", err)
	}
	if resp.EffectiveAccessToken() != "gl_sl_secret999" || resp.EffectiveAuthMode() != "log" || resp.EffectiveAuthHeader() != DefaultEndpointAuthHeader || !resp.Data.HasAccessToken {
		t.Fatalf("unexpected nested serverless auth fields: %+v", resp.Data)
	}
}

func TestContainerAuthGetAndUpdate(t *testing.T) {
	var gotMethod, gotEscapedPath, gotAPIKey string
	var gotBody []byte

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotEscapedPath = r.URL.EscapedPath()
		gotAPIKey = r.Header.Get("api-key")
		gotBody, _ = io.ReadAll(r.Body)

		if r.Method == http.MethodGet {
			w.Write([]byte(`{
				"type": "container",
				"uuid": "ct-1",
				"server_name": "train-1",
				"auth_mode": "log",
				"has_token": true,
				"access_token": "tok_get_1",
				"header": "X-GPULab-Token"
			}`))
			return
		}
		w.Write([]byte(`{
			"type": "container",
			"uuid": "ct-1",
			"server_name": "train-1",
			"auth_mode": "enforce",
			"has_token": true,
			"access_token": "tok_rot_2",
			"header": "X-GPULab-Token",
			"created": false,
			"rotated": true
		}`))
	}))
	defer srv.Close()

	client := NewClient(srv.URL, "api-key-test", false)

	// Path escaping check (slash and space must be escaped, not split path segments)
	info, err := client.GetContainerAuth("ct/1 2")
	if err != nil {
		t.Fatalf("GetContainerAuth: %v", err)
	}
	if gotMethod != http.MethodGet {
		t.Fatalf("method = %q, want GET", gotMethod)
	}
	if gotEscapedPath != "/v1/containers/ct%2F1%202/auth" {
		t.Fatalf("escaped path = %q, want /v1/containers/ct%%2F1%%202/auth", gotEscapedPath)
	}
	if gotAPIKey != "api-key-test" {
		t.Fatalf("api-key = %q", gotAPIKey)
	}
	if info.AuthMode != "log" || !info.HasToken || info.AccessToken != "tok_get_1" || info.HeaderName() != "X-GPULab-Token" {
		t.Fatalf("unexpected info: %+v", info)
	}

	// Update with grace_seconds=0 must preserve 0 in JSON payload
	graceZero := 0
	updated, err := client.UpdateContainerAuth("ct-1", &EndpointAuthUpdateRequest{
		AuthMode:     "enforce",
		Rotate:       true,
		GraceSeconds: &graceZero,
	})
	if err != nil {
		t.Fatalf("UpdateContainerAuth: %v", err)
	}
	if gotMethod != http.MethodPost || gotEscapedPath != "/v1/containers/ct-1/auth" {
		t.Fatalf("method=%q path=%q", gotMethod, gotEscapedPath)
	}
	var sent map[string]interface{}
	if err := json.Unmarshal(gotBody, &sent); err != nil {
		t.Fatalf("unmarshal sent body: %v", err)
	}
	if sent["auth_mode"] != "enforce" || sent["rotate"] != true {
		t.Fatalf("unexpected payload: %+v", sent)
	}
	graceVal, ok := sent["grace_seconds"]
	if !ok || graceVal != float64(0) {
		t.Fatalf("grace_seconds missing or wrong: %+v", sent)
	}
	if !updated.Rotated || updated.AccessToken != "tok_rot_2" {
		t.Fatalf("unexpected updated info: %+v", updated)
	}

	// Update with mode only must omit rotate and grace_seconds
	_, err = client.UpdateContainerAuth("ct-1", &EndpointAuthUpdateRequest{AuthMode: "off"})
	if err != nil {
		t.Fatalf("UpdateContainerAuth mode-only: %v", err)
	}
	sent = nil
	if err := json.Unmarshal(gotBody, &sent); err != nil {
		t.Fatalf("unmarshal mode-only body: %v", err)
	}
	if sent["auth_mode"] != "off" {
		t.Fatalf("auth_mode = %v", sent["auth_mode"])
	}
	if _, hasRotate := sent["rotate"]; hasRotate {
		t.Fatalf("rotate should be omitted when false: %+v", sent)
	}
	if _, hasGrace := sent["grace_seconds"]; hasGrace {
		t.Fatalf("grace_seconds should be omitted when nil: %+v", sent)
	}
}

func TestServerlessAuthGetAndUpdate(t *testing.T) {
	var gotMethod, gotEscapedPath string
	var gotBody []byte

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotEscapedPath = r.URL.EscapedPath()
		gotBody, _ = io.ReadAll(r.Body)

		if r.Method == http.MethodGet {
			w.Write([]byte(`{
				"type": "serverless",
				"uuid": "sl-uuid-1",
				"endpoint_key": "m19nv5t94z",
				"name": "llama-api",
				"endpoint_url": "https://gpulab.ai/api/serverless/m19nv5t94z",
				"auth_mode": "enforce",
				"has_token": true,
				"access_token": "sl_tok_123",
				"counts": {"authed": 42, "unauthed": 3, "rejected": 1},
				"header": "X-GPULab-Token"
			}`))
			return
		}
		w.Write([]byte(`{
			"type": "serverless",
			"uuid": "sl-uuid-1",
			"endpoint_key": "m19nv5t94z",
			"name": "llama-api",
			"endpoint_url": "https://gpulab.ai/api/serverless/m19nv5t94z",
			"auth_mode": "enforce",
			"has_token": true,
			"access_token": "sl_tok_456",
			"counts": {"authed": 42, "unauthed": 3, "rejected": 1},
			"header": "X-GPULab-Token",
			"created": false,
			"rotated": true
		}`))
	}))
	defer srv.Close()

	client := NewClient(srv.URL, "api-key-test", false)

	info, err := client.GetServerlessAuth("sl/key?x")
	if err != nil {
		t.Fatalf("GetServerlessAuth: %v", err)
	}
	if gotMethod != http.MethodGet || gotEscapedPath != "/v1/serverless/sl%2Fkey%3Fx/auth" {
		t.Fatalf("method=%q escapedPath=%q", gotMethod, gotEscapedPath)
	}
	if info.Counts == nil || info.Counts.Authed != 42 || info.Counts.Unauthed != 3 || info.Counts.Rejected != 1 {
		t.Fatalf("unexpected counts: %+v", info.Counts)
	}
	if info.EndpointKey != "m19nv5t94z" || info.EndpointURL != "https://gpulab.ai/api/serverless/m19nv5t94z" {
		t.Fatalf("unexpected endpoint metadata: %+v", info)
	}

	grace := 600
	updated, err := client.UpdateServerlessAuth("sl-uuid-1", &EndpointAuthUpdateRequest{
		Rotate:       true,
		GraceSeconds: &grace,
	})
	if err != nil {
		t.Fatalf("UpdateServerlessAuth: %v", err)
	}
	if gotMethod != http.MethodPost || gotEscapedPath != "/v1/serverless/sl-uuid-1/auth" {
		t.Fatalf("method=%q path=%q", gotMethod, gotEscapedPath)
	}
	var sent map[string]interface{}
	if err := json.Unmarshal(gotBody, &sent); err != nil {
		t.Fatalf("unmarshal body: %v", err)
	}
	if sent["rotate"] != true || sent["grace_seconds"] != float64(600) {
		t.Fatalf("unexpected payload: %+v", sent)
	}
	if _, hasMode := sent["auth_mode"]; hasMode {
		t.Fatalf("auth_mode should be omitted when empty: %+v", sent)
	}
	if !updated.Rotated || updated.AccessToken != "sl_tok_456" {
		t.Fatalf("unexpected updated info: %+v", updated)
	}
}

func TestRedactDebugJSON(t *testing.T) {
	raw := []byte(`{
		"auth_mode":"enforce",
		"has_token":true,
		"access_token":"super_secret_123",
		"registry_password":"reg_pw_456",
		"data":{
			"password":"pw",
			"access_token":"nested_secret",
			"headers":{
				"X-GPULab-Token":["hdr_tok_789"],
				"Authorization":"Bearer bearer_secret_000"
			}
		}
	}`)
	redacted := redactDebugJSON(raw)
	for _, secret := range []string{"super_secret_123", "reg_pw_456", "nested_secret", `"pw"`, "hdr_tok_789", "bearer_secret_000"} {
		if strings.Contains(redacted, secret) {
			t.Fatalf("secret %q leaked in redacted output: %s", secret, redacted)
		}
	}
	if !strings.Contains(redacted, `"auth_mode":"enforce"`) || !strings.Contains(redacted, `[REDACTED]`) {
		t.Fatalf("unexpected redacted output: %s", redacted)
	}

	// Truncated / malformed JSON containing a secret must still be regex-redacted
	truncated := `{"status":"ok","access_token":"truncated_secret_xyz","rest":`
	redactedTrunc := redactDebugJSON([]byte(truncated))
	if strings.Contains(redactedTrunc, "truncated_secret_xyz") {
		t.Fatalf("truncated secret leaked: %s", redactedTrunc)
	}
	if !strings.Contains(redactedTrunc, `[REDACTED]`) {
		t.Fatalf("expected [REDACTED] in truncated payload: %s", redactedTrunc)
	}

	plain := "not json payload"
	if got := redactDebugJSON([]byte(plain)); got != plain {
		t.Fatalf("non-JSON altered: %q", got)
	}
}

func TestGetServerlessRequestStatusWithHeaders(t *testing.T) {
	var gotAPIKey, gotToken, gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAPIKey = r.Header.Get("api-key")
		gotToken = r.Header.Get("X-GPULab-Token")
		gotPath = r.URL.Path
		w.Write([]byte(`{"request_id":"req-1","status":"completed","processing":false}`))
	}))
	defer srv.Close()

	client := NewClient(srv.URL, "api-key-test", false)
	st, err := client.GetServerlessRequestStatusWithHeaders("req-1", map[string]string{
		"X-GPULab-Token": "sl_tok_status",
	})
	if err != nil {
		t.Fatalf("GetServerlessRequestStatusWithHeaders: %v", err)
	}
	if gotPath != "/serverless/requests/req-1" || gotAPIKey != "api-key-test" || gotToken != "sl_tok_status" {
		t.Fatalf("path=%q apiKey=%q tok=%q", gotPath, gotAPIKey, gotToken)
	}
	if st.RequestID != "req-1" || st.Processing {
		t.Fatalf("unexpected status: %+v", st)
	}
}
