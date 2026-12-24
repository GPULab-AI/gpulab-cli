package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"
)

type Client struct {
	BaseURL    string
	APIKey     string
	HTTPClient *http.Client
	Debug      bool
}

func NewClient(baseURL, apiKey string, debug bool) *Client {
	return &Client{
		BaseURL: baseURL,
		APIKey:  apiKey,
		HTTPClient: &http.Client{
			Timeout: 120 * time.Second,
		},
		Debug: debug,
	}
}

type APIError struct {
	StatusCode int
	Message    string
	Body       string
}

func (e *APIError) Error() string {
	if e.Message != "" {
		return e.Message
	}
	return fmt.Sprintf("API error (HTTP %d): %s", e.StatusCode, e.Body)
}

func (c *Client) do(method, path string, body interface{}) ([]byte, error) {
	return c.doWithHeaders(method, path, body, nil)
}

func (c *Client) doWithHeaders(method, path string, body interface{}, headers map[string]string) ([]byte, error) {
	url := c.BaseURL + path

	var reqBody io.Reader
	if body != nil {
		jsonData, err := json.Marshal(body)
		if err != nil {
			return nil, fmt.Errorf("failed to marshal request body: %w", err)
		}
		reqBody = bytes.NewBuffer(jsonData)
	}

	req, err := http.NewRequest(method, url, reqBody)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}

	req.Header.Set("api-key", c.APIKey)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for key, value := range headers {
		req.Header.Set(key, value)
	}

	if c.Debug {
		fmt.Fprintf(os.Stderr, "[DEBUG] %s %s\n", method, url)
		if body != nil {
			jsonData, _ := json.MarshalIndent(body, "", "  ")
			fmt.Fprintf(os.Stderr, "[DEBUG] Request body: %s\n", redactDebugJSON(jsonData))
		}
	}

	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("request failed: %w", err)
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("failed to read response: %w", err)
	}

	if c.Debug {
		fmt.Fprintf(os.Stderr, "[DEBUG] Response %d: %s\n", resp.StatusCode, redactDebugJSON(respBody))
	}

	if resp.StatusCode >= 400 {
		var errResp struct {
			Message string `json:"message"`
		}
		json.Unmarshal(respBody, &errResp)
		return respBody, &APIError{
			StatusCode: resp.StatusCode,
			Message:    errResp.Message,
			Body:       string(respBody),
		}
	}

	return respBody, nil
}

// doRaw issues a request with an arbitrary body and content type (e.g. multipart
// uploads). Unlike do, it does not JSON-encode the body.
func (c *Client) doRaw(method, path, contentType string, body io.Reader) ([]byte, error) {
	url := c.BaseURL + path

	req, err := http.NewRequest(method, url, body)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}

	req.Header.Set("api-key", c.APIKey)
	req.Header.Set("Accept", "application/json")
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}

	if c.Debug {
		fmt.Fprintf(os.Stderr, "[DEBUG] %s %s (%s)\n", method, url, contentType)
	}

	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("request failed: %w", err)
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("failed to read response: %w", err)
	}

	if c.Debug {
		fmt.Fprintf(os.Stderr, "[DEBUG] Response %d (%d bytes)\n", resp.StatusCode, len(respBody))
	}

	if resp.StatusCode >= 400 {
		var errResp struct {
			Message string `json:"message"`
			Error   string `json:"error"`
		}
		json.Unmarshal(respBody, &errResp)
		message := errResp.Message
		if message == "" {
			message = errResp.Error
		}
		return respBody, &APIError{
			StatusCode: resp.StatusCode,
			Message:    message,
			Body:       string(respBody),
		}
	}

	return respBody, nil
}

// GetStream issues a GET and returns the raw response for streaming (the caller
// must close the body). Non-2xx responses are turned into an *APIError with the
// body read, so large downloads are never buffered on the success path.
func (c *Client) GetStream(path string) (*http.Response, error) {
	req, err := http.NewRequest("GET", c.BaseURL+path, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}
	req.Header.Set("api-key", c.APIKey)
	req.Header.Set("Accept", "application/octet-stream")

	if c.Debug {
		fmt.Fprintf(os.Stderr, "[DEBUG] GET %s (stream)\n", c.BaseURL+path)
	}

	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("request failed: %w", err)
	}
	if resp.StatusCode >= 400 {
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		var errResp struct {
			Message string `json:"message"`
			Error   string `json:"error"`
		}
		json.Unmarshal(body, &errResp)
		message := errResp.Message
		if message == "" {
			message = errResp.Error
		}
		return nil, &APIError{StatusCode: resp.StatusCode, Message: message, Body: string(body)}
	}
	return resp, nil
}

// PostStream posts a streaming body (e.g. a multipart upload built lazily) and
// reads the (small) response fully.
func (c *Client) PostStream(path, contentType string, body io.Reader) ([]byte, error) {
	return c.doRaw("POST", path, contentType, body)
}

func (c *Client) Get(path string) ([]byte, error) {
	return c.do("GET", path, nil)
}

// IsNotFound reports whether err is an API 404.
func IsNotFound(err error) bool {
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		return apiErr.StatusCode == 404
	}
	return false
}

func (c *Client) Post(path string, body interface{}) ([]byte, error) {
	return c.do("POST", path, body)
}

func (c *Client) Put(path string, body interface{}) ([]byte, error) {
	return c.do("PUT", path, body)
}

// Patch sends a partial update. headers may carry If-Match.
func (c *Client) Patch(path string, body interface{}, headers map[string]string) ([]byte, error) {
	return c.doWithHeaders("PATCH", path, body, headers)
}

func (c *Client) Delete(path string) ([]byte, error) {
	return c.do("DELETE", path, nil)
}

// WithTimeout returns a new client with custom timeout
func (c *Client) WithTimeout(d time.Duration) *Client {
	return &Client{
		BaseURL: c.BaseURL,
		APIKey:  c.APIKey,
		HTTPClient: &http.Client{
			Timeout: d,
		},
		Debug: c.Debug,
	}
}

var debugSecretKVRegex = regexp.MustCompile(`(?i)("?(?:access_token|previous_access_token|password|registry_password|api[_-]?key|x-gpulab-token|x-gpulab-internal-token|authorization|client_secret|private_key|secret)"?\s*[:=]\s*")([^"]+)(")`)

// redactDebugJSON masks secret fields (such as access_token, passwords, and auth
// headers) before printing payloads to --debug stderr logs. Falls back to regex
// redaction on truncated or non-JSON payloads.
func redactDebugJSON(raw []byte) string {
	var parsed interface{}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return debugSecretKVRegex.ReplaceAllString(string(raw), `${1}[REDACTED]${3}`)
	}
	if !redactDebugValue(parsed) {
		return string(raw)
	}
	out, err := json.Marshal(parsed)
	if err != nil {
		return debugSecretKVRegex.ReplaceAllString(string(raw), `${1}[REDACTED]${3}`)
	}
	return string(out)
}

func isSensitiveDebugKey(key string) bool {
	switch strings.ToLower(strings.TrimSpace(key)) {
	case "access_token",
		"previous_access_token",
		"password",
		"registry_password",
		"api_key",
		"api-key",
		"x-api-key",
		"x-gpulab-token",
		"x-gpulab-internal-token",
		"authorization",
		"token",
		"secret",
		"client_secret",
		"private_key":
		return true
	default:
		return false
	}
}

func redactDebugValue(v interface{}) bool {
	redacted := false
	switch node := v.(type) {
	case map[string]interface{}:
		for k, val := range node {
			if isSensitiveDebugKey(k) {
				switch typed := val.(type) {
				case string:
					if typed != "" {
						node[k] = "[REDACTED]"
						redacted = true
					}
					continue
				case []interface{}:
					for i, item := range typed {
						if s, ok := item.(string); ok && s != "" {
							typed[i] = "[REDACTED]"
							redacted = true
						}
					}
					continue
				}
			}
			if redactDebugValue(val) {
				redacted = true
			}
		}
	case []interface{}:
		for _, elem := range node {
			if redactDebugValue(elem) {
				redacted = true
			}
		}
	}
	return redacted
}
