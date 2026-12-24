package api

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
)

const DefaultEndpointAuthHeader = "X-GPULab-Token"

// EndpointAuthCounts summarizes request authentication outcomes for a
// serverless endpoint.
type EndpointAuthCounts struct {
	Authed   int64 `json:"authed"`
	Unauthed int64 `json:"unauthed"`
	Rejected int64 `json:"rejected"`
}

// EndpointAuthInfo represents GET/POST /v1/containers/{uuid}/auth and
// GET/POST /v1/serverless/{id}/auth responses.
type EndpointAuthInfo struct {
	Type        string              `json:"type,omitempty"`
	UUID        string              `json:"uuid,omitempty"`
	ServerName  string              `json:"server_name,omitempty"`
	EndpointKey string              `json:"endpoint_key,omitempty"`
	Name        string              `json:"name,omitempty"`
	EndpointURL string              `json:"endpoint_url,omitempty"`
	AuthMode    string              `json:"auth_mode"`
	HasToken    bool                `json:"has_token"`
	AccessToken string              `json:"access_token,omitempty"`
	Header      string              `json:"header,omitempty"`
	Counts      *EndpointAuthCounts `json:"counts,omitempty"`
	Created     bool                `json:"created,omitempty"`
	Rotated     bool                `json:"rotated,omitempty"`
}

// HeaderName returns the auth header reported by the API, falling back to
// X-GPULab-Token when omitted.
func (info *EndpointAuthInfo) HeaderName() string {
	if info != nil && strings.TrimSpace(info.Header) != "" {
		return strings.TrimSpace(info.Header)
	}
	return DefaultEndpointAuthHeader
}

// EndpointAuthUpdateRequest is the payload for POST /v1/{containers,serverless}/{id}/auth.
type EndpointAuthUpdateRequest struct {
	AuthMode     string `json:"auth_mode,omitempty"`
	Rotate       bool   `json:"rotate,omitempty"`
	GraceSeconds *int   `json:"grace_seconds,omitempty"`
}

func (c *Client) GetContainerAuth(uuid string) (*EndpointAuthInfo, error) {
	data, err := c.Get("/v1/containers/" + url.PathEscape(uuid) + "/auth")
	if err != nil {
		return nil, err
	}
	var info EndpointAuthInfo
	if err := json.Unmarshal(data, &info); err != nil {
		return nil, fmt.Errorf("failed to parse container auth: %w", err)
	}
	return &info, nil
}

func (c *Client) UpdateContainerAuth(uuid string, req *EndpointAuthUpdateRequest) (*EndpointAuthInfo, error) {
	if req == nil {
		req = &EndpointAuthUpdateRequest{}
	}
	data, err := c.Post("/v1/containers/"+url.PathEscape(uuid)+"/auth", req)
	if err != nil {
		return nil, err
	}
	var info EndpointAuthInfo
	if err := json.Unmarshal(data, &info); err != nil {
		return nil, fmt.Errorf("failed to parse container auth: %w", err)
	}
	return &info, nil
}

func (c *Client) GetServerlessAuth(identifier string) (*EndpointAuthInfo, error) {
	data, err := c.Get("/v1/serverless/" + url.PathEscape(identifier) + "/auth")
	if err != nil {
		return nil, err
	}
	var info EndpointAuthInfo
	if err := json.Unmarshal(data, &info); err != nil {
		return nil, fmt.Errorf("failed to parse serverless auth: %w", err)
	}
	return &info, nil
}

func (c *Client) UpdateServerlessAuth(identifier string, req *EndpointAuthUpdateRequest) (*EndpointAuthInfo, error) {
	if req == nil {
		req = &EndpointAuthUpdateRequest{}
	}
	data, err := c.Post("/v1/serverless/"+url.PathEscape(identifier)+"/auth", req)
	if err != nil {
		return nil, err
	}
	var info EndpointAuthInfo
	if err := json.Unmarshal(data, &info); err != nil {
		return nil, fmt.Errorf("failed to parse serverless auth: %w", err)
	}
	return &info, nil
}
