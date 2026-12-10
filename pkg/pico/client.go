// Copyright (c) Kusari <https://www.kusari.dev/>
// SPDX-License-Identifier: MIT

package pico

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/kusaridev/kusari-cli/v2/pkg/auth"
	"github.com/kusaridev/kusari-cli/v2/pkg/useragent"
)

// APIError is returned by the client when the Pico API responds with a 4xx or 5xx status.
// Callers can use errors.As to branch on StatusCode (e.g. 404 not found, 409 conflict).
type APIError struct {
	StatusCode int
	Body       string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("API request failed with status %d: %s", e.StatusCode, e.Body)
}

// IsNotFound reports whether err is, or wraps, an API 404.
func IsNotFound(err error) bool {
	var apiErr *APIError
	return errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusNotFound
}

// Client handles HTTP requests to the Kusari Pico API.
type Client struct {
	baseURL    string
	httpClient *http.Client
}

// NewClient creates a new Pico API client.
// baseURL is the full tenant endpoint URL (e.g., "https://demo.api.us.kusari.cloud").
func NewClient(baseURL string) *Client {
	return &Client{
		baseURL: baseURL,
		httpClient: &http.Client{
			Timeout:   90 * time.Second,
			Transport: useragent.NewTransport(nil),
		},
	}
}

// makeRequest makes an HTTP request to the Pico API with authentication.
// Params with empty values are omitted from the query string.
func (c *Client) makeRequest(ctx context.Context, method, path string, params map[string]string, body interface{}) ([]byte, error) {
	// Load access token
	token, err := auth.LoadToken("kusari")
	if err != nil {
		return nil, fmt.Errorf("failed to load auth token: %w", err)
	}

	// Check token expiry
	if err := auth.CheckTokenExpiry(token); err != nil {
		return nil, fmt.Errorf("token expired: %w", err)
	}

	// Build URL
	reqURL := c.baseURL + path
	if len(params) > 0 {
		values := url.Values{}
		for k, v := range params {
			if v != "" {
				values.Add(k, v)
			}
		}
		if len(values) > 0 {
			reqURL += "?" + values.Encode()
		}
	}

	// Prepare request body
	var reqBody io.Reader
	if body != nil {
		jsonData, err := json.Marshal(body)
		if err != nil {
			return nil, fmt.Errorf("failed to marshal request body: %w", err)
		}
		reqBody = bytes.NewBuffer(jsonData)
	}

	// Create request
	req, err := http.NewRequestWithContext(ctx, method, reqURL, reqBody)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}

	// Set headers
	req.Header.Set("Authorization", "Bearer "+token.AccessToken)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	// Make request
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("request failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	// Read response body
	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("failed to read response body: %w", err)
	}

	// Check response status
	if resp.StatusCode >= 400 {
		return nil, &APIError{StatusCode: resp.StatusCode, Body: string(respBody)}
	}

	return respBody, nil
}

// requestJSON performs an API request and returns the raw JSON response body.
func (c *Client) requestJSON(ctx context.Context, method, path string, params map[string]string, body interface{}) (json.RawMessage, error) {
	respBody, err := c.makeRequest(ctx, method, path, params, body)
	if err != nil {
		return nil, err
	}
	return json.RawMessage(respBody), nil
}

// AddPaginationParams adds page and size query params to params.
// page is included when >= 0 and size when > 0, so zero-value size means "use the API default".
func AddPaginationParams(params map[string]string, page, size int) {
	if page >= 0 {
		params["page"] = strconv.Itoa(page)
	}
	if size > 0 {
		params["size"] = strconv.Itoa(size)
	}
}

// GetVulnerabilities retrieves vulnerabilities with optional filters.
func (c *Client) GetVulnerabilities(ctx context.Context, search string, kusariScore string, page, size int) (json.RawMessage, error) {
	params := make(map[string]string)
	if search != "" {
		params["search"] = search
	}
	if kusariScore != "" {
		params["kusari_score"] = kusariScore
	}
	AddPaginationParams(params, page, size)

	return c.requestJSON(ctx, "GET", "/pico/v1/vulnerabilities", params, nil)
}

// GetVulnerabilityByExternalID retrieves vulnerability details by external ID (CVE, GHSA, etc.).
func (c *Client) GetVulnerabilityByExternalID(ctx context.Context, externalID string) (json.RawMessage, error) {
	path := fmt.Sprintf("/pico/v1/vulnerabilities/by-external-id/%s", url.PathEscape(externalID))
	return c.requestJSON(ctx, "GET", path, nil, nil)
}

// SearchPackages searches for packages by name.
func (c *Client) SearchPackages(ctx context.Context, name, version string) (json.RawMessage, error) {
	path := fmt.Sprintf("/pico/v1/packages/search/%s", url.PathEscape(name))
	params := make(map[string]string)
	if version != "" {
		params["version"] = version
	}

	return c.requestJSON(ctx, "GET", path, params, nil)
}

// GetSoftwareList retrieves a list of software with optional search filter.
func (c *Client) GetSoftwareList(ctx context.Context, search string, page, size int) (json.RawMessage, error) {
	params := make(map[string]string)
	if search != "" {
		params["search"] = search
	}
	AddPaginationParams(params, page, size)

	return c.requestJSON(ctx, "GET", "/pico/v1/software", params, nil)
}

// GetSoftwareByID retrieves detailed information about a specific software by ID.
func (c *Client) GetSoftwareByID(ctx context.Context, softwareID int) (json.RawMessage, error) {
	path := fmt.Sprintf("/pico/v1/software/%d", softwareID)
	return c.requestJSON(ctx, "GET", path, nil, nil)
}

// GetSoftwareVulnerabilities retrieves vulnerabilities for a specific software by ID.
func (c *Client) GetSoftwareVulnerabilities(ctx context.Context, softwareID, page, size int) (json.RawMessage, error) {
	path := fmt.Sprintf("/pico/v1/software/%d/vulnerabilities", softwareID)
	params := make(map[string]string)
	AddPaginationParams(params, page, size)

	return c.requestJSON(ctx, "GET", path, params, nil)
}

// GetSoftwareVulnerabilityByID retrieves detailed information about how a specific vulnerability affects a specific software.
func (c *Client) GetSoftwareVulnerabilityByID(ctx context.Context, softwareID, vulnID int) (json.RawMessage, error) {
	path := fmt.Sprintf("/pico/v1/software/%d/vulnerabilities/%d", softwareID, vulnID)
	return c.requestJSON(ctx, "GET", path, nil, nil)
}

// GetPackagesWithLifecycle retrieves packages filtered by lifecycle status.
func (c *Client) GetPackagesWithLifecycle(ctx context.Context, params map[string]string) (json.RawMessage, error) {
	return c.requestJSON(ctx, "GET", "/pico/v1/packages/with-lifecycle", params, nil)
}

// ListComponents retrieves a list of components with optional filters.
// params keys correspond to the OpenAPI query parameters (search, status_filter, filter, sort,
// tags, exclude_tags, has_tags, page, size). Empty values are omitted.
func (c *Client) ListComponents(ctx context.Context, params map[string]string) (json.RawMessage, error) {
	return c.requestJSON(ctx, "GET", "/pico/v1/components", params, nil)
}

// CreateComponent creates a new component. displayName and meta are optional (pass "" / nil to omit).
func (c *Client) CreateComponent(ctx context.Context, name, displayName string, meta map[string]any) (json.RawMessage, error) {
	body := map[string]any{"name": name}
	if displayName != "" {
		body["display_name"] = displayName
	}
	if meta != nil {
		body["meta"] = meta
	}

	return c.requestJSON(ctx, "POST", "/pico/v1/components", nil, body)
}

// GetComponentByID retrieves a specific component by ID.
func (c *Client) GetComponentByID(ctx context.Context, compID int) (json.RawMessage, error) {
	path := fmt.Sprintf("/pico/v1/components/%d", compID)
	return c.requestJSON(ctx, "GET", path, nil, nil)
}

// UpdateComponent updates a component's display_name and/or meta. Pass nil for fields to leave unchanged.
func (c *Client) UpdateComponent(ctx context.Context, compID int, displayName *string, meta map[string]any) error {
	body := map[string]any{}
	if displayName != nil {
		body["display_name"] = *displayName
	}
	if meta != nil {
		body["meta"] = meta
	}

	path := fmt.Sprintf("/pico/v1/components/%d", compID)
	_, err := c.makeRequest(ctx, "PATCH", path, nil, body)
	return err
}

// DeleteComponent deletes a component, unassigning any linked software first.
func (c *Client) DeleteComponent(ctx context.Context, compID int) error {
	path := fmt.Sprintf("/pico/v1/components/%d", compID)
	_, err := c.makeRequest(ctx, "DELETE", path, nil, nil)
	return err
}

// AssignSoftwareToComponent bulk-assigns the given software IDs to the component.
// The request is atomic — if any software ID does not exist, no changes are made.
func (c *Client) AssignSoftwareToComponent(ctx context.Context, compID int, softwareIDs []int) error {
	path := fmt.Sprintf("/pico/v1/components/%d/software", compID)
	body := map[string]any{"software_ids": softwareIDs}
	_, err := c.makeRequest(ctx, "POST", path, nil, body)
	return err
}

// RemoveSoftwareFromComponent removes the link between a single software and a component.
// Returns an error wrapping the API 404 if no such link exists.
func (c *Client) RemoveSoftwareFromComponent(ctx context.Context, compID, softwareID int) error {
	path := fmt.Sprintf("/pico/v1/components/%d/software/%d", compID, softwareID)
	_, err := c.makeRequest(ctx, "DELETE", path, nil, nil)
	return err
}

// GetSoftwareIDsByRepo finds software IDs by repository metadata (forge, org, repo, subrepo_path).
// subrepoPath is optional - pass empty string to query all software in the repository.
func (c *Client) GetSoftwareIDsByRepo(ctx context.Context, forge, org, repo, subrepoPath string) (json.RawMessage, error) {
	params := map[string]string{
		"forge": forge,
		"org":   org,
		"repo":  repo,
	}

	// Only include subrepo_path if it's not empty
	if subrepoPath != "" {
		params["subrepo_path"] = subrepoPath
	}

	return c.requestJSON(ctx, "GET", "/pico/v1/software/id/by-repo", params, nil)
}

// v2

// GetSbom retrieves a specific SBOM by ID, including the component it belongs to.
func (c *Client) GetSbom(ctx context.Context, sbomID int) (json.RawMessage, error) {
	path := fmt.Sprintf("/pico/v2/sboms/%d", sbomID)
	return c.requestJSON(ctx, "GET", path, nil, nil)
}

// GetSbomVersion retrieves a specific version of an SBOM.
func (c *Client) GetSbomVersion(ctx context.Context, sbomID, versionID int) (json.RawMessage, error) {
	path := fmt.Sprintf("/pico/v2/sboms/%d/versions/%d", sbomID, versionID)
	return c.requestJSON(ctx, "GET", path, nil, nil)
}

// GetSbomVersionsOptions holds the query parameters for GetSbomVersions. Empty fields are omitted.
type GetSbomVersionsOptions struct {
	Page     int
	Size     int
	Sort     string
	TagLabel string // sbom_tag_label; must be paired with TagValue
	TagValue string // sbom_tag_value
	AsOf     string // as_of, RFC3339
}

// GetSbomVersions retrieves versions of a specific SBOM by ID.
func (c *Client) GetSbomVersions(ctx context.Context, sbomID int, opts GetSbomVersionsOptions) (json.RawMessage, error) {
	path := fmt.Sprintf("/pico/v2/sboms/%d/versions", sbomID)
	params := map[string]string{
		"sort":           opts.Sort,
		"sbom_tag_label": opts.TagLabel,
		"sbom_tag_value": opts.TagValue,
		"as_of":          opts.AsOf,
	}
	AddPaginationParams(params, opts.Page, opts.Size)

	return c.requestJSON(ctx, "GET", path, params, nil)
}

// ListSbomVersionTagsOptions holds the query parameters for ListSbomVersionTags. Empty fields are omitted.
type ListSbomVersionTagsOptions struct {
	Page   int
	Size   int
	Label  string // exact (case-insensitive) label match
	Active bool   // only tags with no end_timestamp
}

// ListSbomVersionTags retrieves the tags on a specific SBOM version.
func (c *Client) ListSbomVersionTags(ctx context.Context, sbomID, versionID int, opts ListSbomVersionTagsOptions) (json.RawMessage, error) {
	path := fmt.Sprintf("/pico/v2/sboms/%d/versions/%d/tags", sbomID, versionID)
	params := map[string]string{"label": opts.Label}
	if opts.Active {
		params["active"] = "true"
	}
	AddPaginationParams(params, opts.Page, opts.Size)

	return c.requestJSON(ctx, "GET", path, params, nil)
}

// CreateSbomVersionTag adds a tag (label/value pair) to a specific SBOM version.
// The server sets version_id and start_timestamp, and lowercases label and value before storing.
func (c *Client) CreateSbomVersionTag(ctx context.Context, sbomID, versionID int, tagLabel, tagValue string) (json.RawMessage, error) {
	path := fmt.Sprintf("/pico/v2/sboms/%d/versions/%d/tags", sbomID, versionID)
	body := map[string]any{
		"tag_label": tagLabel,
		"tag_value": tagValue,
	}

	return c.requestJSON(ctx, "POST", path, nil, body)
}

// GetSbomVersionTag retrieves a single tag on a specific SBOM version.
func (c *Client) GetSbomVersionTag(ctx context.Context, sbomID, versionID, tagID int) (json.RawMessage, error) {
	path := fmt.Sprintf("/pico/v2/sboms/%d/versions/%d/tags/%d", sbomID, versionID, tagID)
	return c.requestJSON(ctx, "GET", path, nil, nil)
}

// UpdateSbomVersionTag partially updates a tag on a specific SBOM version and returns the updated tag.
// body keys correspond to V2SBOMTagUpdateRequest (tag_label, tag_value, start_timestamp, end_timestamp).
// Only keys present are written; an explicit nil end_timestamp re-opens a closed tag.
func (c *Client) UpdateSbomVersionTag(ctx context.Context, sbomID, versionID, tagID int, body map[string]any) (json.RawMessage, error) {
	path := fmt.Sprintf("/pico/v2/sboms/%d/versions/%d/tags/%d", sbomID, versionID, tagID)
	return c.requestJSON(ctx, "PATCH", path, nil, body)
}

// DeleteSbomVersionTag permanently removes a tag from a specific SBOM version, including its history.
// To stop a tag applying while keeping its history, set end_timestamp with UpdateSbomVersionTag instead.
func (c *Client) DeleteSbomVersionTag(ctx context.Context, sbomID, versionID, tagID int) error {
	path := fmt.Sprintf("/pico/v2/sboms/%d/versions/%d/tags/%d", sbomID, versionID, tagID)
	_, err := c.makeRequest(ctx, "DELETE", path, nil, nil)
	return err
}

// SbomIdentifiers are the identifiers FindSbomIDsByIdentifier looks versions up by. Empty fields are
// left out of the request. Set exactly one: the API rejects both or neither.
type SbomIdentifiers struct {
	CommitSha string `json:"commit_sha,omitempty"`
	// ImageDigest is the image's registry digest, "sha256:" and 64 hex digits; the API rejects any other form.
	ImageDigest string `json:"image_digest,omitempty"`
}

// String names the identifier for messages: "commit abc" or "image digest sha256:...".
func (ids SbomIdentifiers) String() string {
	if ids.ImageDigest != "" {
		return "image digest " + ids.ImageDigest
	}
	return "commit " + ids.CommitSha
}

// FindSbomIDsByIdentifier returns the SBOM and version IDs for every version matching the given identifiers.
// The endpoint is a POST because the identifiers are sent in the body.
// It is an exact-identifier lookup, so it matches versions of hidden SBOMs as well as visible ones.
func (c *Client) FindSbomIDsByIdentifier(ctx context.Context, ids SbomIdentifiers) (json.RawMessage, error) {
	return c.requestJSON(ctx, "POST", "/pico/v2/sboms/id/by-identifier", nil, ids)
}

// SbomVersionMatch is one version returned by FindSbomVersionsByIdentifier. SbomType is the type of
// this version, which can differ between versions of one SBOM.
type SbomVersionMatch struct {
	SbomID    int    `json:"sbom_id"`
	VersionID int    `json:"version_id"`
	Name      string `json:"name"`
	SbomType  string `json:"sbom_type"`
	IsHidden  bool   `json:"is_hidden"`
}

// FindSbomVersionsByIdentifier returns every version matching the identifiers, hidden SBOMs included,
// newest upload first. The lookup is exact. A 404, meaning no version matched, returns no rows and no error.
func (c *Client) FindSbomVersionsByIdentifier(ctx context.Context, ids SbomIdentifiers) ([]SbomVersionMatch, error) {
	raw, err := c.FindSbomIDsByIdentifier(ctx, ids)
	if IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("finding versions at %s: %w", ids, err)
	}
	var rows []SbomVersionMatch
	if err := json.Unmarshal(raw, &rows); err != nil {
		return nil, fmt.Errorf("decoding versions at %s: %w", ids, err)
	}
	return rows, nil
}

// FindSbomIDsByRepoOptions holds the query parameters for FindSbomIDsByRepo, matched against the SBOM's
// upload metadata. Forge, Org, and Repo are required; empty optional fields are omitted.
type FindSbomIDsByRepoOptions struct {
	Forge       string
	Org         string
	Repo        string
	SubrepoPath string
	Visibility  string // "active" (server default, visible SBOMs only) or "hidden" (hidden SBOMs only)
}

// FindSbomIDsByRepo returns every SBOM matching the given repository metadata.
func (c *Client) FindSbomIDsByRepo(ctx context.Context, opts FindSbomIDsByRepoOptions) (json.RawMessage, error) {
	params := map[string]string{
		"forge":        opts.Forge,
		"org":          opts.Org,
		"repo":         opts.Repo,
		"subrepo_path": opts.SubrepoPath,
		"visibility":   opts.Visibility,
	}

	return c.requestJSON(ctx, "GET", "/pico/v2/sboms/id/by-repo", params, nil)
}

// ListComponentSbomsOptions holds the query parameters for ListComponentSboms. Empty fields are omitted.
type ListComponentSbomsOptions struct {
	Page            int
	Size            int
	Search          string
	Sort            string
	Visibility      string
	LifecycleFilter string
	TagLabel        string // sbom_tag_label; must be paired with TagValue
	TagValue        string // sbom_tag_value
	AsOf            string // as_of, RFC3339
}

// ListComponentSboms retrieves the SBOMs linked to a component (v2).
func (c *Client) ListComponentSboms(ctx context.Context, compID int, opts ListComponentSbomsOptions) (json.RawMessage, error) {
	path := fmt.Sprintf("/pico/v2/components/%d/sboms", compID)
	params := map[string]string{
		"search":           opts.Search,
		"sort":             opts.Sort,
		"visibility":       opts.Visibility,
		"lifecycle_filter": opts.LifecycleFilter,
		"sbom_tag_label":   opts.TagLabel,
		"sbom_tag_value":   opts.TagValue,
		"as_of":            opts.AsOf,
	}
	AddPaginationParams(params, opts.Page, opts.Size)

	return c.requestJSON(ctx, "GET", path, params, nil)
}
