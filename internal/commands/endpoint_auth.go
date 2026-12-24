package commands

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/GPULab-AI/gpulab-cli/internal/api"
	"github.com/GPULab-AI/gpulab-cli/internal/output"
	"github.com/spf13/cobra"
)

const (
	defaultEndpointAuthGrace = 300
	maxEndpointAuthGrace     = 86400
)

type endpointAuthFlags struct {
	tokenOnly bool
	mode      string
	rotate    bool
	grace     int
}

func (f *endpointAuthFlags) bind(cmd *cobra.Command) {
	cmd.Flags().BoolVar(&f.tokenOnly, "token-only", false, "Print only the raw access token (for scripting)")
	cmd.Flags().StringVar(&f.mode, "mode", "", "Set auth mode: off, log, or enforce")
	cmd.Flags().BoolVar(&f.rotate, "rotate", false, "Rotate the access token")
	cmd.Flags().IntVar(&f.grace, "grace", defaultEndpointAuthGrace, "Grace period in seconds for the previous token when rotating (0-86400)")
}

func buildEndpointAuthRequest(cmd *cobra.Command, f endpointAuthFlags, jsonOut bool) (*api.EndpointAuthUpdateRequest, bool, error) {
	return validateEndpointAuthOptions(
		f.mode,
		cmd.Flags().Changed("mode"),
		f.rotate,
		f.grace,
		cmd.Flags().Changed("grace"),
		f.tokenOnly,
		jsonOut,
	)
}

func validateEndpointAuthOptions(mode string, modeChanged, rotate bool, grace int, graceChanged, tokenOnly, jsonOut bool) (*api.EndpointAuthUpdateRequest, bool, error) {
	if tokenOnly && jsonOut {
		return nil, false, fmt.Errorf("--token-only and --json cannot be used together")
	}
	if grace < 0 || grace > maxEndpointAuthGrace {
		return nil, false, fmt.Errorf("--grace must be between 0 and %d seconds", maxEndpointAuthGrace)
	}
	if graceChanged && !rotate {
		return nil, false, fmt.Errorf("--grace can only be used with --rotate")
	}

	normalizedMode := ""
	if modeChanged || strings.TrimSpace(mode) != "" {
		normalizedMode = strings.ToLower(strings.TrimSpace(mode))
		switch normalizedMode {
		case "off", "log", "enforce":
		default:
			return nil, false, fmt.Errorf("invalid --mode %q (must be one of: off, log, enforce)", mode)
		}
	}

	if normalizedMode == "" && !rotate {
		return nil, false, nil
	}

	req := &api.EndpointAuthUpdateRequest{
		AuthMode: normalizedMode,
		Rotate:   rotate,
	}
	if rotate {
		g := grace
		req.GraceSeconds = &g
	}
	return req, true, nil
}

func renderEndpointAuth(stdout, stderr io.Writer, info *api.EndpointAuthInfo, kind, targetID, exampleURL string, isUpdate bool, grace int, tokenOnly, jsonOut bool) error {
	if tokenOnly {
		if info == nil || strings.TrimSpace(info.AccessToken) == "" {
			return fmt.Errorf("no access token configured for this %s (run with --rotate or --mode log|enforce to generate one)", kind)
		}
		fmt.Fprintln(stdout, info.AccessToken)
		return nil
	}

	if jsonOut {
		data, err := json.MarshalIndent(info, "", "  ")
		if err != nil {
			return fmt.Errorf("failed to format JSON: %w", err)
		}
		fmt.Fprintln(stdout, string(data))
		return nil
	}

	displayUUID := firstNonEmpty(info.UUID, targetID)
	if isUpdate {
		subject := "Container"
		if kind == "serverless" {
			subject = "Serverless endpoint"
		}
		var msg string
		switch {
		case info.Rotated:
			msg = fmt.Sprintf("%s auth token rotated: %s", subject, shortID(displayUUID))
		case info.Created:
			msg = fmt.Sprintf("%s auth updated (token created): %s", subject, shortID(displayUUID))
		default:
			msg = fmt.Sprintf("%s auth updated: %s", subject, shortID(displayUUID))
		}
		fmt.Fprintf(stderr, "%s %s\n", output.Good("Success:"), msg)
	}

	if kind == "container" {
		if info.ServerName != "" && displayUUID != "" {
			fmt.Fprintf(stdout, "Container:    %s (%s)\n", info.ServerName, displayUUID)
		} else if displayUUID != "" {
			fmt.Fprintf(stdout, "Container:    %s\n", displayUUID)
		}
	} else {
		if info.Name != "" && displayUUID != "" {
			fmt.Fprintf(stdout, "Endpoint:     %s (%s)\n", info.Name, displayUUID)
		} else if displayUUID != "" {
			fmt.Fprintf(stdout, "Endpoint:     %s\n", displayUUID)
		}
		if info.EndpointKey != "" {
			fmt.Fprintf(stdout, "Endpoint key: %s\n", info.EndpointKey)
		}
		if info.EndpointURL != "" {
			fmt.Fprintf(stdout, "URL:          %s\n", info.EndpointURL)
		}
	}

	fmt.Fprintf(stdout, "Auth Mode:    %s\n", firstNonEmpty(info.AuthMode, "off"))
	fmt.Fprintf(stdout, "Header:       %s\n", info.HeaderName())
	if info.AccessToken != "" {
		fmt.Fprintf(stdout, "Token:        %s\n", info.AccessToken)
	} else {
		fmt.Fprintf(stdout, "Token:        (none)\n")
	}

	if isUpdate && info.Rotated {
		if grace == 0 {
			fmt.Fprintf(stdout, "Grace:        0s (previous token revoked immediately)\n")
		} else {
			fmt.Fprintf(stdout, "Grace:        %ds (previous token remains valid during grace window)\n", grace)
		}
	}

	if info.Counts != nil {
		fmt.Fprintf(stdout, "Counts:       %d authed, %d unauthed, %d rejected\n",
			info.Counts.Authed, info.Counts.Unauthed, info.Counts.Rejected)
	}

	if info.AccessToken != "" {
		curlURL := firstNonEmpty(exampleURL, info.EndpointURL)
		if curlURL == "" {
			if kind == "container" {
				curlURL = fmt.Sprintf("https://%s-<port>.proxy.gpulab.ai", firstNonEmpty(displayUUID, "<container-uuid>"))
			} else {
				curlURL = "https://gpulab.ai/api/serverless/<endpoint-key>"
			}
		}
		hdrName := sanitizeCurlHeaderName(info.HeaderName())
		tokVal := stripControlChars(info.AccessToken)
		safeURL := normalizeCurlURL(curlURL)
		if safeURL != "" {
			fmt.Fprintf(stdout, "\nExample:\n  curl -H %s -- %s\n",
				shellSingleQuote(hdrName+": "+tokVal),
				shellSingleQuote(safeURL))
		}
	} else if !isUpdate {
		fmt.Fprintf(stdout, "\nNo token generated yet. Run with --rotate or --mode log|enforce to create one.\n")
	}

	return nil
}

func firstPublicURL(raw string) string {
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		// Skip Jupyter port 8888 which is disabled at the public proxy.
		if strings.Contains(strings.ToLower(part), "-8888.") {
			continue
		}
		if normalized := normalizeCurlURL(part); normalized != "" {
			return normalized
		}
	}
	return ""
}

func normalizeCurlURL(raw string) string {
	clean := stripControlChars(strings.TrimSpace(raw))
	if clean == "" || strings.HasPrefix(clean, "-") {
		return ""
	}
	lower := strings.ToLower(clean)
	if strings.HasPrefix(lower, "https://") {
		return clean
	}
	if strings.HasPrefix(lower, "http://") {
		if strings.Contains(lower, ".proxy.gpulab.ai") || strings.Contains(lower, "gpulab.ai/") {
			return "https://" + clean[len("http://"):]
		}
		return clean
	}
	if !strings.Contains(clean, "://") {
		return "https://" + strings.TrimLeft(clean, "/")
	}
	return ""
}

func sanitizeCurlHeaderName(name string) string {
	clean := stripControlChars(strings.TrimSpace(name))
	if clean == "" || strings.HasPrefix(clean, "@") || strings.HasPrefix(clean, "-") {
		return api.DefaultEndpointAuthHeader
	}
	return clean
}

func stripControlChars(s string) string {
	return strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, s)
}

func firstContainerPublicURL(client *api.Client, uuid string) string {
	container, err := client.GetContainer(uuid)
	if err != nil || container == nil || container.PublicURLs == nil {
		return ""
	}
	return firstPublicURL(*container.PublicURLs)
}

func shellSingleQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "'\"'\"'") + "'"
}
