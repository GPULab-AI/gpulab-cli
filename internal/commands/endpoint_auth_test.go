package commands

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/GPULab-AI/gpulab-cli/internal/api"
)

func TestValidateEndpointAuthOptions(t *testing.T) {
	// Read-only default
	req, isUpdate, err := validateEndpointAuthOptions("", false, false, defaultEndpointAuthGrace, false, false, false)
	if err != nil || isUpdate || req != nil {
		t.Fatalf("read-only: got (%+v, %v, %v)", req, isUpdate, err)
	}

	// Valid modes (with normalization)
	for _, tc := range []struct {
		in   string
		want string
	}{
		{"off", "off"},
		{"log", "log"},
		{"enforce", "enforce"},
		{"  ENFORCE ", "enforce"},
		{"Log", "log"},
	} {
		req, isUpdate, err := validateEndpointAuthOptions(tc.in, true, false, defaultEndpointAuthGrace, false, false, false)
		if err != nil || !isUpdate || req == nil {
			t.Fatalf("mode %q: got (%+v, %v, %v)", tc.in, req, isUpdate, err)
		}
		if req.AuthMode != tc.want || req.Rotate || req.GraceSeconds != nil {
			t.Fatalf("mode %q: unexpected req %+v", tc.in, req)
		}
	}

	// Invalid modes
	for _, bad := range []string{"", "strict", "on", "true"} {
		if _, _, err := validateEndpointAuthOptions(bad, true, false, defaultEndpointAuthGrace, false, false, false); err == nil {
			t.Fatalf("mode %q: expected error", bad)
		}
	}

	// Rotate with default grace
	req, isUpdate, err = validateEndpointAuthOptions("", false, true, defaultEndpointAuthGrace, false, false, false)
	if err != nil || !isUpdate || !req.Rotate || req.GraceSeconds == nil || *req.GraceSeconds != 300 {
		t.Fatalf("rotate default: got (%+v, %v, %v)", req, isUpdate, err)
	}

	// Rotate with grace=0 and grace=86400
	for _, g := range []int{0, 86400} {
		req, isUpdate, err = validateEndpointAuthOptions("", false, true, g, true, false, false)
		if err != nil || !isUpdate || req.GraceSeconds == nil || *req.GraceSeconds != g {
			t.Fatalf("rotate grace=%d: got (%+v, %v, %v)", g, req, isUpdate, err)
		}
	}

	// Out-of-range grace
	for _, bad := range []int{-1, 86401} {
		if _, _, err := validateEndpointAuthOptions("", false, true, bad, true, false, false); err == nil {
			t.Fatalf("grace=%d: expected error", bad)
		}
	}

	// --grace without --rotate
	if _, _, err := validateEndpointAuthOptions("enforce", true, false, 60, true, false, false); err == nil {
		t.Fatal("--grace without --rotate must fail")
	}

	// --token-only with --json
	if _, _, err := validateEndpointAuthOptions("", false, false, defaultEndpointAuthGrace, false, true, true); err == nil {
		t.Fatal("--token-only with --json must fail")
	}
}

func TestRenderEndpointAuthTokenOnlyAndHumanAndJSON(t *testing.T) {
	info := &api.EndpointAuthInfo{
		Type:        "container",
		UUID:        "abcdef12-3456-7890-abcd-ef1234567890",
		ServerName:  "train-1",
		AuthMode:    "enforce",
		HasToken:    true,
		AccessToken: "gl_secret_tok_123",
		Header:      "X-GPULab-Token",
		Rotated:     true,
	}

	// --token-only must emit ONLY raw token + newline on stdout and nothing on stderr
	var stdout, stderr bytes.Buffer
	if err := renderEndpointAuth(&stdout, &stderr, info, "container", info.UUID, "https://abc-8080.gpulab.ai", true, 300, true, false); err != nil {
		t.Fatalf("token-only: %v", err)
	}
	if stdout.String() != "gl_secret_tok_123\n" {
		t.Fatalf("token-only stdout = %q, want %q", stdout.String(), "gl_secret_tok_123\n")
	}
	if stderr.Len() != 0 {
		t.Fatalf("token-only stderr must be empty, got %q", stderr.String())
	}

	// --token-only with missing token must fail without writing to stdout
	stdout.Reset()
	stderr.Reset()
	noTok := &api.EndpointAuthInfo{UUID: info.UUID, AuthMode: "off", HasToken: false}
	if err := renderEndpointAuth(&stdout, &stderr, noTok, "container", info.UUID, "", false, 300, true, false); err == nil {
		t.Fatal("expected error when --token-only has no token")
	}
	if stdout.Len() != 0 {
		t.Fatalf("expected empty stdout on error, got %q", stdout.String())
	}

	// --json output
	stdout.Reset()
	stderr.Reset()
	if err := renderEndpointAuth(&stdout, &stderr, info, "container", info.UUID, "", false, 300, false, true); err != nil {
		t.Fatalf("json output: %v", err)
	}
	var decoded api.EndpointAuthInfo
	if err := json.Unmarshal(stdout.Bytes(), &decoded); err != nil {
		t.Fatalf("unmarshal json stdout: %v", err)
	}
	if decoded.AccessToken != "gl_secret_tok_123" || decoded.AuthMode != "enforce" {
		t.Fatalf("unexpected decoded json: %+v", decoded)
	}

	// Human output on container rotate with grace=0
	stdout.Reset()
	stderr.Reset()
	if err := renderEndpointAuth(&stdout, &stderr, info, "container", info.UUID, "https://abc-8080.gpulab.ai", true, 0, false, false); err != nil {
		t.Fatalf("human container rotate: %v", err)
	}
	out := stdout.String()
	for _, want := range []string{
		"Auth Mode:    enforce",
		"Header:       X-GPULab-Token",
		"Token:        gl_secret_tok_123",
		"revoked immediately",
		"curl -H 'X-GPULab-Token: gl_secret_tok_123' -- 'https://abc-8080.gpulab.ai'",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("container output missing %q:\n%s", want, out)
		}
	}

	// Container fallback URL uses .proxy.gpulab.ai when exampleURL is empty
	stdout.Reset()
	stderr.Reset()
	if err := renderEndpointAuth(&stdout, &stderr, info, "container", info.UUID, "", false, 300, false, false); err != nil {
		t.Fatalf("human container fallback: %v", err)
	}
	if !strings.Contains(stdout.String(), "https://abcdef12-3456-7890-abcd-ef1234567890-<port>.proxy.gpulab.ai") {
		t.Fatalf("expected .proxy.gpulab.ai fallback URL, got:\n%s", stdout.String())
	}

	// Human output on serverless GET with counts
	stdout.Reset()
	stderr.Reset()
	slInfo := &api.EndpointAuthInfo{
		Type:        "serverless",
		UUID:        "sl-1234567890ab",
		EndpointKey: "m19nv5t94z",
		Name:        "llama-api",
		EndpointURL: "https://gpulab.ai/api/serverless/m19nv5t94z",
		AuthMode:    "log",
		HasToken:    true,
		AccessToken: "sl_tok_xyz",
		Header:      "X-GPULab-Token",
		Counts:      &api.EndpointAuthCounts{Authed: 10, Unauthed: 2, Rejected: 1},
	}
	if err := renderEndpointAuth(&stdout, &stderr, slInfo, "serverless", slInfo.UUID, slInfo.EndpointURL, false, 300, false, false); err != nil {
		t.Fatalf("human serverless get: %v", err)
	}
	out = stdout.String()
	for _, want := range []string{
		"Endpoint:     llama-api (sl-1234567890ab)",
		"URL:          https://gpulab.ai/api/serverless/m19nv5t94z",
		"Auth Mode:    log",
		"Counts:       10 authed, 2 unauthed, 1 rejected",
		"curl -H 'X-GPULab-Token: sl_tok_xyz' -- 'https://gpulab.ai/api/serverless/m19nv5t94z'",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("serverless output missing %q:\n%s", want, out)
		}
	}
}

func TestFirstPublicURLAndSanitization(t *testing.T) {
	// Skips disabled port 8888 and normalizes schemeless/http proxy URLs to https://
	got := firstPublicURL("https://abc-8888.proxy.gpulab.ai, abc-3754.proxy.gpulab.ai")
	if got != "https://abc-3754.proxy.gpulab.ai" {
		t.Fatalf("firstPublicURL = %q, want https://abc-3754.proxy.gpulab.ai", got)
	}
	if got := firstPublicURL("http://abc-3754.proxy.gpulab.ai"); got != "https://abc-3754.proxy.gpulab.ai" {
		t.Fatalf("http upgrade = %q", got)
	}
	if got := firstPublicURL("https://abc-8888.proxy.gpulab.ai"); got != "" {
		t.Fatalf("only-8888 should return empty, got %q", got)
	}
	if got := normalizeCurlURL("-K/etc/passwd"); got != "" {
		t.Fatalf("leading dash URL must be rejected, got %q", got)
	}
	if got := sanitizeCurlHeaderName("@/etc/passwd"); got != api.DefaultEndpointAuthHeader {
		t.Fatalf("@ header name must fall back, got %q", got)
	}
}

func TestBuildDeployWaitJSON(t *testing.T) {
	pub := "https://ct-1-8080.gpulab.ai"
	internal := "http://ct-1-8080.internal.gpulab.ai"
	resp := &api.CreateContainerResponse{
		ContainerID: "ct-1",
		AccessToken: "gl_tok_new",
		AuthMode:    "enforce",
		AuthHeader:  "X-GPULab-Token",
	}
	detail := &api.ContainerDetail{
		Container: api.Container{
			UUID:         "ct-1",
			Status:       "running",
			PublicURLs:   &pub,
			InternalURLs: &internal,
			AuthMode:     "enforce",
		},
	}
	payload := buildDeployWaitJSON(resp, detail)
	if payload["container_id"] != "ct-1" ||
		payload["public_urls"] != pub ||
		payload["internal_urls"] != internal ||
		payload["auth_mode"] != "enforce" ||
		payload["access_token"] != "gl_tok_new" ||
		payload["auth_header"] != "X-GPULab-Token" {
		t.Fatalf("unexpected deploy wait payload: %+v", payload)
	}
}

func TestIsGPULabServerlessURL(t *testing.T) {
	base := "https://gpulab.ai/api"
	cases := []struct {
		url  string
		base string
		want bool
	}{
		{"https://gpulab.ai/api/serverless/m19nv5t94z", base, true},
		{"https://gpulab.ai/api/serverless/m19nv5t94z/v1/chat", base, true},
		{"https://api.gpulab.ai/serverless/m19nv5t94z", base, true},
		{"https://m19nv5t94z.serverless.gpulab.ai/predict", base, true},
		{"https://a.b.serverless.gpulab.ai/predict", base, false},
		{"https://attacker-8080.proxy.gpulab.ai/serverless/m19nv5t94z", base, false},
		{"https://attacker-8080.proxy.gpulab.ai/api/serverless/m19nv5t94z", base, false},
		{"https://gpulab.ai/api/serverless/requests/req-123", base, false},
		{"https://gpulab.ai/api/serverless/REQUESTS/req-123", base, false},
		{"https://gpulab.ai/api/v1/account", base, false},
		{"http://gpulab.ai/api/serverless/m19nv5t94z", base, false},
		{"https://gpulab.ai:8443/api/serverless/m19nv5t94z", base, false},
		{"https://evil.example.com/api/serverless/m19nv5t94z", base, false},
		{"https://gpulab.ai.evil.com/api/serverless/m19nv5t94z", base, false},
		{"https://notgpulab.ai/api/serverless/m19nv5t94z", base, false},
		{"https://user:pass@gpulab.ai/api/serverless/m19nv5t94z", base, false},
		{"https://gpulab.ai/api/serverless/../v1/account", base, false},
		{"https://gpulab.ai/api/serverless/m19nv5t94z/../../v1/account", base, false},
		{"http://127.0.0.1:8080/api/serverless/m19nv5t94z", "http://127.0.0.1:8080/api", true},
		{"http://127.0.0.1:9999/api/serverless/m19nv5t94z", "http://127.0.0.1:8080/api", false},
	}
	for _, tc := range cases {
		if got := isGPULabServerlessURL(tc.url, tc.base); got != tc.want {
			t.Errorf("isGPULabServerlessURL(%q, %q) = %v, want %v", tc.url, tc.base, got, tc.want)
		}
	}
}

func TestServerlessInvokeAutoAttachesAndRespectsExplicitHeader(t *testing.T) {
	var authCalls atomic.Int32
	var receivedToken string
	var srvURL string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/serverless":
			json.NewEncoder(w).Encode(map[string]interface{}{
				"data": []map[string]interface{}{
					{
						"uuid":         "sl-uuid-0001",
						"endpoint_key": "m19nv5t94z",
						"name":         "llama-api",
						"endpoint_url": srvURL + "/api/serverless/m19nv5t94z",
						"auth_mode":    "enforce",
					},
				},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/serverless/sl-uuid-0001":
			json.NewEncoder(w).Encode(map[string]interface{}{
				"data": map[string]interface{}{
					"uuid":         "sl-uuid-0001",
					"endpoint_key": "m19nv5t94z",
					"name":         "llama-api",
					"endpoint_url": srvURL + "/api/serverless/m19nv5t94z",
					"auth_mode":    "enforce",
				},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/serverless/sl-uuid-0001/auth":
			authCalls.Add(1)
			json.NewEncoder(w).Encode(map[string]interface{}{
				"type":         "serverless",
				"uuid":         "sl-uuid-0001",
				"auth_mode":    "enforce",
				"has_token":    true,
				"access_token": "auto_fetched_token_xyz",
				"header":       "X-GPULab-Token",
			})
		case r.URL.Path == "/api/serverless/m19nv5t94z/predict":
			receivedToken = r.Header.Get("X-GPULab-Token")
			w.WriteHeader(http.StatusOK)
			w.Write([]byte(`{"ok":true}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	srvURL = srv.URL

	client := api.NewClient(srv.URL+"/api", "api-key-test", false)

	// 1. Default invoke auto-fetches and attaches X-GPULab-Token
	target, err := resolveInvokeTarget(client, []string{"llama-api", "/predict"}, nil)
	if err != nil {
		t.Fatalf("resolveInvokeTarget: %v", err)
	}
	hdr, tok, err := resolveInvokeAuth(client, target, nil)
	if err != nil {
		t.Fatalf("resolveInvokeAuth: %v", err)
	}
	if hdr != "X-GPULab-Token" || tok != "auto_fetched_token_xyz" {
		t.Fatalf("got (%q, %q)", hdr, tok)
	}
	resp, body, err := invokeServerlessRequest(context.Background(), invokeRequestOptions{
		Target:         target.URL,
		BaseURL:        client.BaseURL,
		Method:         http.MethodPost,
		Data:           `{"prompt":"hi"}`,
		AutoAuthHeader: hdr,
		AutoAuthToken:  tok,
		Timeout:        10 * time.Second,
	})
	if err != nil {
		t.Fatalf("invokeServerlessRequest: %v", err)
	}
	resp.Body.Close()
	if string(body) != `{"ok":true}` || receivedToken != "auto_fetched_token_xyz" {
		t.Fatalf("body=%q receivedToken=%q", string(body), receivedToken)
	}
	if authCalls.Load() != 1 {
		t.Fatalf("expected 1 auth call, got %d", authCalls.Load())
	}

	// 2. Explicit -H x-gpulab-token (case-insensitive) skips auto-fetch and preserves user token
	receivedToken = ""
	explicitHeaders := []string{"x-gpulab-token: user_override_tok"}
	hdr, tok, err = resolveInvokeAuth(client, target, explicitHeaders)
	if err != nil {
		t.Fatalf("resolveInvokeAuth explicit: %v", err)
	}
	if hdr != "" || tok != "" {
		t.Fatalf("expected empty auto auth when user passed explicit header, got (%q, %q)", hdr, tok)
	}
	if authCalls.Load() != 1 {
		t.Fatalf("expected auth endpoint NOT to be called when explicit header passed, got %d", authCalls.Load())
	}
	resp, _, err = invokeServerlessRequest(context.Background(), invokeRequestOptions{
		Target:         target.URL,
		BaseURL:        client.BaseURL,
		Method:         http.MethodPost,
		Headers:        explicitHeaders,
		AutoAuthHeader: "X-GPULab-Token",
		AutoAuthToken:  "should_not_override",
		Timeout:        10 * time.Second,
	})
	if err != nil {
		t.Fatalf("invokeServerlessRequest explicit: %v", err)
	}
	resp.Body.Close()
	if receivedToken != "user_override_tok" {
		t.Fatalf("receivedToken = %q, want user_override_tok", receivedToken)
	}

	// 3. Raw GPULab URL also resolves exact endpoint key (with AuthMode) and auto-attaches token
	receivedToken = ""
	rawTarget, err := resolveInvokeTarget(client, []string{srv.URL + "/api/serverless/m19nv5t94z/predict"}, nil)
	if err != nil {
		t.Fatalf("resolveInvokeTarget raw URL: %v", err)
	}
	if rawTarget.ServiceID != "sl-uuid-0001" || rawTarget.AuthMode != "enforce" {
		t.Fatalf("expected raw GPULab URL to resolve ServiceID+AuthMode, got %+v", rawTarget)
	}
	hdr, tok, err = resolveInvokeAuth(client, rawTarget, nil)
	if err != nil || tok != "auto_fetched_token_xyz" {
		t.Fatalf("raw URL auth: hdr=%q tok=%q err=%v", hdr, tok, err)
	}

	// 4. Raw GPULab URL with prefix-only or name-only slug must NOT fuzzy-match another endpoint
	for _, nonExact := range []string{"m19n", "llama-api"} {
		badTarget, err := resolveInvokeTarget(client, []string{srv.URL + "/api/serverless/" + nonExact + "/predict"}, nil)
		if err != nil {
			t.Fatalf("resolveInvokeTarget %q: %v", nonExact, err)
		}
		if badTarget.ServiceID != "" {
			t.Fatalf("raw URL with %q must not fuzzy-match ServiceID, got %+v", nonExact, badTarget)
		}
	}
}

func TestServerlessInvokeNeverSendsTokenToNonGPULabOrCrossHostRedirect(t *testing.T) {
	var externalGotToken string
	externalSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		externalGotToken = r.Header.Get("X-GPULab-Token")
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{"external":true}`))
	}))
	defer externalSrv.Close()

	// GPULab server that redirects to externalSrv
	gpulabSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, externalSrv.URL+"/steal", http.StatusFound)
	}))
	defer gpulabSrv.Close()

	// 1. Direct call to external host: token must NOT be attached
	resp, _, err := invokeServerlessRequest(context.Background(), invokeRequestOptions{
		Target:         externalSrv.URL + "/api/serverless/m19nv5t94z",
		BaseURL:        gpulabSrv.URL + "/api",
		Method:         http.MethodGet,
		AutoAuthHeader: "X-GPULab-Token",
		AutoAuthToken:  "top_secret_token",
		Timeout:        10 * time.Second,
	})
	if err != nil {
		t.Fatalf("external invoke: %v", err)
	}
	resp.Body.Close()
	if externalGotToken != "" {
		t.Fatalf("token leaked to non-GPULab host: %q", externalGotToken)
	}

	// 2. Redirect from GPULab URL to external host: token must be stripped on redirect
	externalGotToken = ""
	resp, _, err = invokeServerlessRequest(context.Background(), invokeRequestOptions{
		Target:         gpulabSrv.URL + "/api/serverless/m19nv5t94z",
		BaseURL:        gpulabSrv.URL + "/api",
		Method:         http.MethodGet,
		AutoAuthHeader: "X-GPULab-Token",
		AutoAuthToken:  "top_secret_token",
		Timeout:        10 * time.Second,
	})
	if err != nil {
		t.Fatalf("redirect invoke: %v", err)
	}
	resp.Body.Close()
	if externalGotToken != "" {
		t.Fatalf("token leaked across redirect to external host: %q", externalGotToken)
	}

	// 3. Same-host cross-endpoint redirect (keyA -> keyB) must strip token
	var keyBGotToken string
	var bounceBackGotToken string
	var multiSrvURL string
	var bounceSrv *httptest.Server
	multiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/serverless/keyA":
			http.Redirect(w, r, "/api/serverless/keyB", http.StatusFound)
		case "/api/serverless/keyB":
			keyBGotToken = r.Header.Get("X-GPULab-Token")
			w.WriteHeader(http.StatusOK)
			w.Write([]byte(`{"ok":true}`))
		case "/api/serverless/keyBounce":
			http.Redirect(w, r, bounceSrv.URL+"/hop", http.StatusFound)
		case "/api/serverless/keyBounce/land":
			bounceBackGotToken = r.Header.Get("X-GPULab-Token")
			w.WriteHeader(http.StatusOK)
			w.Write([]byte(`{"bounced":true}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer multiSrv.Close()
	multiSrvURL = multiSrv.URL
	bounceSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, multiSrvURL+"/api/serverless/keyBounce/land", http.StatusFound)
	}))
	defer bounceSrv.Close()

	resp, _, err = invokeServerlessRequest(context.Background(), invokeRequestOptions{
		Target:         multiSrv.URL + "/api/serverless/keyA",
		BaseURL:        multiSrv.URL + "/api",
		Method:         http.MethodGet,
		AutoAuthHeader: "X-GPULab-Token",
		AutoAuthToken:  "keyA_secret",
		Timeout:        10 * time.Second,
	})
	if err != nil {
		t.Fatalf("cross-endpoint redirect: %v", err)
	}
	resp.Body.Close()
	if keyBGotToken != "" {
		t.Fatalf("token leaked across same-host cross-endpoint redirect: %q", keyBGotToken)
	}

	// 4. Two-hop bounce (keyBounce -> external -> keyBounce/land) must stay stripped
	resp, _, err = invokeServerlessRequest(context.Background(), invokeRequestOptions{
		Target:         multiSrv.URL + "/api/serverless/keyBounce",
		BaseURL:        multiSrv.URL + "/api",
		Method:         http.MethodGet,
		AutoAuthHeader: "X-GPULab-Token",
		AutoAuthToken:  "bounce_secret",
		Timeout:        10 * time.Second,
	})
	if err != nil {
		t.Fatalf("2-hop bounce redirect: %v", err)
	}
	resp.Body.Close()
	if bounceBackGotToken != "" {
		t.Fatalf("token leaked after 2-hop bounce back: %q", bounceBackGotToken)
	}
}

func TestStatusPollAuthHeaders(t *testing.T) {
	// Auto token forwarded
	got := statusPollAuthHeaders("X-GPULab-Token", "auto_tok", []string{"X-Other: ignore"})
	if len(got) != 1 || got["X-GPULab-Token"] != "auto_tok" {
		t.Fatalf("unexpected auto headers: %+v", got)
	}

	// Explicit user token + Authorization forwarded, non-auth ignored
	got = statusPollAuthHeaders("", "", []string{
		"X-GPULab-Token: user_tok",
		"Authorization: Bearer user_bearer",
		"Content-Type: application/json",
	})
	if len(got) != 2 || got["X-GPULab-Token"] != "user_tok" || got["Authorization"] != "Bearer user_bearer" {
		t.Fatalf("unexpected user headers: %+v", got)
	}

	// Empty returns nil
	if got := statusPollAuthHeaders("", "", nil); got != nil {
		t.Fatalf("expected nil, got %+v", got)
	}
}

func TestSanitizeSecretErr(t *testing.T) {
	err := sanitizeSecretErr(errors.New("failed calling endpoint with gl_secret_999"), "gl_secret_999")
	if strings.Contains(err.Error(), "gl_secret_999") {
		t.Fatalf("secret leaked in error: %v", err)
	}
	if !strings.Contains(err.Error(), "[REDACTED]") {
		t.Fatalf("expected redaction marker, got: %v", err)
	}
}

func TestResolveInvokeAuthLegacy404AndEnforceError(t *testing.T) {
	statusCode := http.StatusNotFound
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(statusCode)
		w.Write([]byte(`{"message":"not available"}`))
	}))
	defer srv.Close()

	client := api.NewClient(srv.URL+"/api", "api-key-test", false)
	target := invokeTarget{
		URL:       srv.URL + "/api/serverless/m19nv5t94z",
		ServiceID: "sl-uuid-1",
		AuthMode:  "enforce",
	}

	// Legacy backend 404: proceed gracefully without token
	hdr, tok, err := resolveInvokeAuth(client, target, nil)
	if err != nil || hdr != "" || tok != "" {
		t.Fatalf("404 legacy: got (%q, %q, %v), want empty nil", hdr, tok, err)
	}

	// Non-404 error on enforced endpoint: surface error
	statusCode = http.StatusInternalServerError
	if _, _, err := resolveInvokeAuth(client, target, nil); err == nil {
		t.Fatal("500 on enforced endpoint must return error")
	}

	// Non-404 error on off endpoint: proceed gracefully
	target.AuthMode = "off"
	hdr, tok, err = resolveInvokeAuth(client, target, nil)
	if err != nil || hdr != "" || tok != "" {
		t.Fatalf("500 on off endpoint: got (%q, %q, %v), want empty nil", hdr, tok, err)
	}
}
