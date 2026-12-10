// Copyright (c) Kusari <https://www.kusari.dev/>
// SPDX-License-Identifier: MIT

package cmd

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kusaridev/kusari-cli/v2/pkg/auth"
	"github.com/kusaridev/kusari-cli/v2/pkg/pico"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/oauth2"
)

// picoRequest is one request received by the fake Pico server.
type picoRequest struct {
	Method string
	Path   string
	Query  url.Values
	Body   string
}

// picoResponder decides what the fake Pico server answers; the default is 200 `{}` for everything.
type picoResponder func(r *http.Request) (status int, body string)

// fakePico points the pico commands at a fake server and stores a valid token under a temp HOME so
// the client can authenticate. The returned func reports the requests received so far.
func fakePico(t *testing.T, respond ...picoResponder) func() []picoRequest {
	t.Helper()

	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	require.NoError(t, auth.SaveToken(&oauth2.Token{
		AccessToken: "test-token",
		Expiry:      time.Now().Add(time.Hour),
	}, "kusari"))

	var (
		mu       sync.Mutex
		requests []picoRequest
	)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Server goroutine: no require here.
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		requests = append(requests, picoRequest{Method: r.Method, Path: r.URL.Path, Query: r.URL.Query(), Body: string(body)})
		mu.Unlock()

		status, resp := http.StatusOK, `{}`
		if len(respond) > 0 {
			status, resp = respond[0](r)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(resp))
	}))
	t.Cleanup(server.Close)

	orig := platformTenantEndpoint
	platformTenantEndpoint = server.URL
	t.Cleanup(func() { platformTenantEndpoint = orig })

	return func() []picoRequest {
		mu.Lock()
		defer mu.Unlock()
		return append([]picoRequest(nil), requests...)
	}
}

// runPicoCmd executes cmd with args, discarding its stdout and cobra's usage output.
func runPicoCmd(t *testing.T, cmd *cobra.Command, args ...string) error {
	t.Helper()
	_, err := runPicoCmdOutput(t, cmd, args...)
	return err
}

// runPicoCmdOutput executes cmd with args and returns what it printed to stdout, with cobra's own
// usage output discarded.
func runPicoCmdOutput(t *testing.T, cmd *cobra.Command, args ...string) (string, error) {
	t.Helper()
	cmd.SetArgs(args)
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)

	var err error
	out := captureStdout(t, func() { err = cmd.Execute() })
	return out, err
}

func TestPicoCommands_FlagsToQuery(t *testing.T) {
	tests := []struct {
		name      string
		cmd       func() *cobra.Command
		args      []string
		wantPath  string
		wantQuery url.Values
	}{
		{
			name: "sboms versions",
			cmd:  sboms,
			args: []string{"versions", "42", "--page", "1", "--size", "25", "--sort", "sbom_time_asc",
				"--sbom-tag-label", "environment", "--sbom-tag-value", "prod", "--as-of", "2025-01-01T00:00:00Z"},
			wantPath: "/pico/v2/sboms/42/versions",
			wantQuery: url.Values{
				"page":           {"1"},
				"size":           {"25"},
				"sort":           {"sbom_time_asc"},
				"sbom_tag_label": {"environment"},
				"sbom_tag_value": {"prod"},
				"as_of":          {"2025-01-01T00:00:00Z"},
			},
		},
		{
			name:     "sboms tags",
			cmd:      sboms,
			args:     []string{"tags", "7", "99", "--page", "3", "--size", "10", "--label", "environment", "--active"},
			wantPath: "/pico/v2/sboms/7/versions/99/tags",
			wantQuery: url.Values{
				"page":   {"3"},
				"size":   {"10"},
				"label":  {"environment"},
				"active": {"true"},
			},
		},
		{
			name: "sboms id-by-repo",
			cmd:  sboms,
			args: []string{"id-by-repo", "--forge", "github.com", "--org", "kusaridev", "--repo", "iac",
				"--subrepo-path", "app-code/frontend-console", "--visibility", "hidden"},
			wantPath: "/pico/v2/sboms/id/by-repo",
			wantQuery: url.Values{
				"forge":        {"github.com"},
				"org":          {"kusaridev"},
				"repo":         {"iac"},
				"subrepo_path": {"app-code/frontend-console"},
				"visibility":   {"hidden"},
			},
		},
		{
			name: "components sboms",
			cmd:  components,
			args: []string{"sboms", "12", "--page", "2", "--size", "50", "--search", "frontend*",
				"--sort", "first_ingested_desc", "--visibility", "hidden", "--lifecycle-filter", "eol",
				"--sbom-tag-label", "environment", "--sbom-tag-value", "prod", "--as-of", "2025-01-01T00:00:00Z"},
			wantPath: "/pico/v2/components/12/sboms",
			wantQuery: url.Values{
				"page":             {"2"},
				"size":             {"50"},
				"search":           {"frontend*"},
				"sort":             {"first_ingested_desc"},
				"visibility":       {"hidden"},
				"lifecycle_filter": {"eol"},
				"sbom_tag_label":   {"environment"},
				"sbom_tag_value":   {"prod"},
				"as_of":            {"2025-01-01T00:00:00Z"},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			requests := fakePico(t)

			require.NoError(t, runPicoCmd(t, tt.cmd(), tt.args...))

			got := requests()
			require.Len(t, got, 1)
			assert.Equal(t, tt.wantPath, got[0].Path)
			assert.Equal(t, tt.wantQuery, got[0].Query)
		})
	}
}

func TestPicoCommands_InvalidFlagsSendNoRequest(t *testing.T) {
	tests := []struct {
		name    string
		cmd     func() *cobra.Command
		args    []string
		wantErr string
	}{
		{
			name:    "sboms versions tag label without value",
			cmd:     sboms,
			args:    []string{"versions", "42", "--sbom-tag-label", "environment"},
			wantErr: "missing [sbom-tag-value]",
		},
		{
			name:    "sboms id-by-repo missing required flag",
			cmd:     sboms,
			args:    []string{"id-by-repo", "--forge", "github.com", "--org", "kusaridev"},
			wantErr: `required flag(s) "repo" not set`,
		},
		{
			name:    "components sboms invalid as-of",
			cmd:     components,
			args:    []string{"sboms", "12", "--as-of", "yesterday"},
			wantErr: "invalid --as-of",
		},
		{
			name:    "sboms versions non-numeric id",
			cmd:     sboms,
			args:    []string{"versions", "x"},
			wantErr: "invalid SBOM ID",
		},
		{
			name:    "sboms update-tag with no change flags",
			cmd:     sboms,
			args:    []string{"update-tag", "7", "99", "5"},
			wantErr: "at least one of the flags in the group [label value start end reopen] is required",
		},
		{
			name:    "sboms update-tag end and reopen together",
			cmd:     sboms,
			args:    []string{"update-tag", "7", "99", "5", "--end", "now", "--reopen"},
			wantErr: "none of the others can be",
		},
		{
			name:    "sboms update-tag reopen=false changes nothing",
			cmd:     sboms,
			args:    []string{"update-tag", "7", "99", "5", "--reopen=false"},
			wantErr: "no changes requested",
		},
		{
			name:    "sboms update-tag bad end timestamp",
			cmd:     sboms,
			args:    []string{"update-tag", "7", "99", "5", "--end", "tomorrow"},
			wantErr: "invalid --end",
		},
		{
			name:    "sboms id-by-identifier with neither identifier",
			cmd:     sboms,
			args:    []string{"id-by-identifier"},
			wantErr: "at least one of the flags in the group [commit-sha image-digest] is required",
		},
		{
			name:    "sboms move-tag empty value",
			cmd:     sboms,
			args:    []string{"move-tag", "7", "99", "environment", ""},
			wantErr: "label and value must not be empty",
		},
		{
			name:    "sboms find-source-version empty commit-time",
			cmd:     sboms,
			args:    []string{"find-source-version", "22", "902", "--commit-time", ""},
			wantErr: "invalid --commit-time",
		},
		{
			name:    "sboms find-source-version commit-time now",
			cmd:     sboms,
			args:    []string{"find-source-version", "22", "902", "--commit-time", "now"},
			wantErr: "must be the commit's committer date",
		},
		{
			name:    "sboms tag-deployment commit-sha with IDs",
			cmd:     sboms,
			args:    []string{"tag-deployment", "--commit-sha", "aaa", "42", "99", "prod"},
			wantErr: "with --commit-sha or --image-digest, pass only <value>",
		},
		{
			// The API answers both identifiers with a 400.
			name:    "sboms id-by-identifier commit-sha and image-digest together",
			cmd:     sboms,
			args:    []string{"id-by-identifier", "--commit-sha", "aaa", "--image-digest", testDigest},
			wantErr: "if any flags in the group [commit-sha image-digest] are set none of the others can be",
		},
		{
			name:    "sboms tag-deployment commit-sha and image-digest together",
			cmd:     sboms,
			args:    []string{"tag-deployment", "--commit-sha", "aaa", "--image-digest", testDigest, "prod"},
			wantErr: "if any flags in the group [commit-sha image-digest] are set none of the others can be",
		},
		{
			name:    "sboms tag-deployment image-digest not a digest",
			cmd:     sboms,
			args:    []string{"tag-deployment", "--image-digest", "ghcr.io/acme/api:latest", "prod"},
			wantErr: "pass sha256:<64 hex digits> or <image ref>@sha256:<64 hex digits>",
		},
		{
			name:    "sboms tag-deployment value alone without commit-sha",
			cmd:     sboms,
			args:    []string{"tag-deployment", "prod"},
			wantErr: "pass <sbom-id> <version-id> <value>, --commit-sha <sha> <value>, or --image-digest <digest> <value>",
		},
		{
			name:    "sboms tag-deployment name without commit-sha",
			cmd:     sboms,
			args:    []string{"tag-deployment", "42", "99", "prod", "--name", "api"},
			wantErr: "--name needs --commit-sha or --image-digest",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			requests := fakePico(t)

			err := runPicoCmd(t, tt.cmd(), tt.args...)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.wantErr)
			assert.Empty(t, requests())
		})
	}
}

func TestPicoCommands_FlagsToBody(t *testing.T) {
	tests := []struct {
		name       string
		cmd        func() *cobra.Command
		args       []string
		wantMethod string
		wantPath   string
		wantBody   string // JSON, or "" for no body
	}{
		{
			name:       "sboms create-tag",
			cmd:        sboms,
			args:       []string{"create-tag", "7", "99", "environment", "prod"},
			wantMethod: http.MethodPost,
			wantPath:   "/pico/v2/sboms/7/versions/99/tags",
			wantBody:   `{"tag_label":"environment","tag_value":"prod"}`,
		},
		{
			name:       "sboms update-tag reopen sends explicit null",
			cmd:        sboms,
			args:       []string{"update-tag", "7", "99", "5", "--reopen"},
			wantMethod: http.MethodPatch,
			wantPath:   "/pico/v2/sboms/7/versions/99/tags/5",
			wantBody:   `{"end_timestamp":null}`,
		},
		{
			name:       "sboms update-tag sends only the flags given",
			cmd:        sboms,
			args:       []string{"update-tag", "7", "99", "5", "--end", "2025-01-02T00:00:00Z", "--value", "staging"},
			wantMethod: http.MethodPatch,
			wantPath:   "/pico/v2/sboms/7/versions/99/tags/5",
			wantBody:   `{"end_timestamp":"2025-01-02T00:00:00Z","tag_value":"staging"}`,
		},
		{
			name:       "sboms id-by-identifier",
			cmd:        sboms,
			args:       []string{"id-by-identifier", "--commit-sha", "abc123"},
			wantMethod: http.MethodPost,
			wantPath:   "/pico/v2/sboms/id/by-identifier",
			wantBody:   `{"commit_sha":"abc123"}`,
		},
		{
			// Wrong code: sending the ref, which the API rejects, or rejecting an uppercase digest,
			// which the API accepts.
			name:       "sboms id-by-identifier image ref with uppercase digest",
			cmd:        sboms,
			args:       []string{"id-by-identifier", "--image-digest", "localhost:5000/acme/api:1.0@" + strings.ToUpper(testDigest)},
			wantMethod: http.MethodPost,
			wantPath:   "/pico/v2/sboms/id/by-identifier",
			wantBody:   `{"image_digest":"` + testDigest + `"}`,
		},
		{
			name:       "sboms tag",
			cmd:        sboms,
			args:       []string{"tag", "7", "99", "5"},
			wantMethod: http.MethodGet,
			wantPath:   "/pico/v2/sboms/7/versions/99/tags/5",
		},
		{
			name:       "sboms delete-tag",
			cmd:        sboms,
			args:       []string{"delete-tag", "7", "99", "5"},
			wantMethod: http.MethodDelete,
			wantPath:   "/pico/v2/sboms/7/versions/99/tags/5",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			requests := fakePico(t)

			require.NoError(t, runPicoCmd(t, tt.cmd(), tt.args...))

			got := requests()
			require.Len(t, got, 1)
			assert.Equal(t, tt.wantMethod, got[0].Method)
			assert.Equal(t, tt.wantPath, got[0].Path)
			if tt.wantBody == "" {
				assert.Empty(t, got[0].Body)
			} else {
				assert.JSONEq(t, tt.wantBody, got[0].Body)
			}
		})
	}
}

// moveTagResponder fakes the three endpoints move-tag touches: one other version (98) holds
// environment=prod via tag 12, creating on the target yields tag 15, and PATCH answers patchStatus.
func moveTagResponder(patchStatus int, holders bool) picoResponder {
	return func(r *http.Request) (int, string) {
		switch {
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/versions"):
			if !holders {
				return http.StatusOK, `{"versions":[],"total_items":0,"total_pages":1,"current_page":0}`
			}
			return http.StatusOK, `{"versions":[{"id":98,"tags":[{"id":12,"version_id":98,"tag_label":"environment","tag_value":"prod","start_timestamp":"2026-09-01T00:00:00Z"}]}],"total_items":1,"total_pages":1,"current_page":0}`
		case r.Method == http.MethodPost:
			return http.StatusCreated, `{"id":15,"version_id":99,"tag_label":"environment","tag_value":"prod","start_timestamp":"2026-09-22T10:00:00Z"}`
		case r.Method == http.MethodPatch:
			return patchStatus, `{"error":"db down"}`
		}
		return http.StatusOK, `{}`
	}
}

func TestPicoCommands_MoveTagOutput(t *testing.T) {
	t.Run("moves and reports each tag", func(t *testing.T) {
		requests := fakePico(t, moveTagResponder(http.StatusOK, true))

		out, err := runPicoCmdOutput(t, sboms(), "move-tag", "42", "99", "environment", "prod")
		require.NoError(t, err)

		assert.Contains(t, out, "Created tag 15 (environment=prod) on SBOM 42 version 99")
		assert.Contains(t, out, "Ended tag 12 (environment=prod) on SBOM 42 version 98 at 2026-09-22T10:00:00Z")
		assert.NotContains(t, out, "No other versions carried that tag")

		got := requests()
		require.Len(t, got, 3)
		assert.Equal(t, http.MethodPatch, got[2].Method)
		assert.Equal(t, "/pico/v2/sboms/42/versions/98/tags/12", got[2].Path)
		assert.JSONEq(t, `{"end_timestamp":"2026-09-22T10:00:00Z"}`, got[2].Body)
	})

	t.Run("no other holders", func(t *testing.T) {
		fakePico(t, moveTagResponder(http.StatusOK, false))

		out, err := runPicoCmdOutput(t, sboms(), "move-tag", "42", "99", "environment", "prod")
		require.NoError(t, err)

		assert.Contains(t, out, "Created tag 15")
		assert.Contains(t, out, "No other versions carried that tag")
	})

	t.Run("failure while ending reports progress, not a false all-clear", func(t *testing.T) {
		fakePico(t, moveTagResponder(http.StatusInternalServerError, true))

		out, err := runPicoCmdOutput(t, sboms(), "move-tag", "42", "99", "environment", "prod")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "ending tag #12")

		assert.Contains(t, out, "Created tag 15", "the completed step is still reported")
		assert.NotContains(t, out, "Ended tag", "nothing was ended")
		assert.NotContains(t, out, "No other versions carried that tag", "must not claim success on failure")
	})
}

// findSourceResponder fakes the lookups find-source-version makes: image SBOM 22 is in component 9,
// whose source SBOM is 14, and its version 902 was built from commit aaa. Nothing was uploaded at the
// commit, and SBOM 14's newest version by the commit time is 4790. Image SBOM 21 is in no component.
// Any other request fails the test.
func findSourceResponder(t *testing.T) picoResponder {
	return func(r *http.Request) (int, string) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/pico/v2/sboms/22":
			return http.StatusOK, `{"id":22,"name":"image","component_id":9}`
		case r.Method == http.MethodGet && r.URL.Path == "/pico/v2/sboms/21":
			return http.StatusOK, `{"id":21,"name":"other-image","component_id":null}`
		case r.Method == http.MethodGet && r.URL.Path == "/pico/v2/sboms/22/versions/902":
			return http.StatusOK, `{"id":902,"sbom_id":22,"commit_sha":"aaa","first_ingested":"2026-10-01T12:40:00Z"}`
		case r.Method == http.MethodGet && r.URL.Path == "/pico/v2/components/9/sboms":
			return http.StatusOK, `{"sboms":[{"id":22,"name":"image","sbom_type":"image"},{"id":14,"name":"web-app","sbom_type":"source"}],"total_items":2,"total_pages":1,"current_page":0}`
		case r.Method == http.MethodPost && r.URL.Path == "/pico/v2/sboms/id/by-identifier":
			return http.StatusNotFound, `{"error":"not found"}`
		case r.Method == http.MethodGet && r.URL.Path == "/pico/v2/sboms/14/versions":
			return http.StatusOK, `{"versions":[{"id":4790,"sbom_id":14,"commit_sha":"bbb"}],"total_items":1,"total_pages":1,"current_page":0}`
		}
		t.Errorf("unexpected request %s %s", r.Method, r.URL.RequestURI())
		return http.StatusInternalServerError, `{}`
	}
}

// runSbomsJSON runs an sboms subcommand that prints JSON, and returns what it printed to stdout and to
// the command's error stream. Nothing may go to the command's own output stream: pipelines read stdout
// as JSON.
func runSbomsJSON(t *testing.T, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	cmd := sboms()
	var cobraOut, cobraErr bytes.Buffer
	cmd.SetArgs(args)
	cmd.SetOut(&cobraOut)
	cmd.SetErr(&cobraErr)
	stdout = captureStdout(t, func() { err = cmd.Execute() })
	assert.Empty(t, cobraOut.String(), "log lines must go to stderr, not stdout")
	return stdout, cobraErr.String(), err
}

func TestPicoCommands_FindSourceVersion(t *testing.T) {
	requests := fakePico(t, findSourceResponder(t))

	out, log, err := runSbomsJSON(t, "find-source-version", "22", "902", "--commit-time", "2026-10-01T14:34:56+02:00")
	require.NoError(t, err)

	assert.JSONEq(t, `{"sbom_id": 14, "name": "web-app", "version_id": 4790,
		"version_found_by": "newest_before_commit", "commit_sha": "bbb",
		"message": "no version at commit aaa; using version 4790, the newest as of 2026-10-01T14:39:56+02:00 (5 minutes after the commit time)"}`, out)
	assert.Contains(t, log, "SBOM 22 is in component 9, whose source SBOM is 14")
	assert.Contains(t, log, "SBOM 14 (web-app): no version at commit aaa; using version 4790", "the message is also logged")

	got := requests()
	require.Len(t, got, 5)
	assert.Equal(t, "/pico/v2/sboms/22", got[0].Path)
	assert.Equal(t, "/pico/v2/components/9/sboms", got[1].Path)
	assert.Equal(t, "active", got[1].Query.Get("visibility"))
	assert.Equal(t, "/pico/v2/sboms/22/versions/902", got[2].Path)
	assert.Equal(t, http.MethodPost, got[3].Method)
	assert.Equal(t, "/pico/v2/sboms/id/by-identifier", got[3].Path)
	assert.JSONEq(t, `{"commit_sha":"aaa"}`, got[3].Body, "the commit comes from the image version")
	assert.Equal(t, "/pico/v2/sboms/14/versions", got[4].Path)
	assert.Equal(t, "2026-10-01T14:39:56+02:00", got[4].Query.Get("as_of"), "5 minutes after the commit time")
	assert.Equal(t, "first_ingested_desc", got[4].Query.Get("sort"))
}

func TestPicoCommands_FindSourceVersionNothingToTagPrintsNull(t *testing.T) {
	fakePico(t, findSourceResponder(t))

	out, log, err := runSbomsJSON(t, "find-source-version", "21", "901")
	require.NoError(t, err)
	assert.Equal(t, "null\n", out, "pipelines check for a literal null")
	assert.Contains(t, log, "SBOM 21 is not in a component")
}

// tagDeploymentResponder fakes what tag-deployment calls for image SBOM 42 version 99. Version 98
// holds environment=prod, which is ended; creating the tag on 99 answers createStatus. SBOM 42 is in
// component 9, whose source SBOM 14 has no version at or before the commit time. Any other request,
// such as a tag on SBOM 14, fails the test.
func tagDeploymentResponder(t *testing.T, createStatus int) picoResponder {
	return func(r *http.Request) (int, string) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/pico/v2/sboms/42/versions":
			return http.StatusOK, `{"versions":[{"id":98,"tags":[{"id":12,"version_id":98,"tag_label":"environment","tag_value":"prod","start_timestamp":"2026-09-01T00:00:00Z"}]}],"total_items":1,"total_pages":1,"current_page":0}`
		case r.Method == http.MethodPost && r.URL.Path == "/pico/v2/sboms/42/versions/99/tags":
			return createStatus, `{"id":15,"version_id":99,"tag_label":"environment","tag_value":"prod","start_timestamp":"2026-10-01T12:30:00Z"}`
		case r.Method == http.MethodPatch && r.URL.Path == "/pico/v2/sboms/42/versions/98/tags/12":
			return http.StatusOK, `{}`
		case r.Method == http.MethodGet && r.URL.Path == "/pico/v2/sboms/42":
			return http.StatusOK, `{"id":42,"name":"app-image","component_id":9}`
		case r.Method == http.MethodGet && r.URL.Path == "/pico/v2/components/9/sboms":
			return http.StatusOK, `{"sboms":[{"id":42,"name":"app-image","sbom_type":"image"},{"id":14,"name":"app-source","sbom_type":"source"}],"total_items":2,"total_pages":1,"current_page":0}`
		case r.Method == http.MethodGet && r.URL.Path == "/pico/v2/sboms/42/versions/99":
			return http.StatusOK, `{"id":99,"sbom_id":42,"commit_sha":"aaa","first_ingested":"2026-10-01T12:20:00Z"}`
		case r.Method == http.MethodPost && r.URL.Path == "/pico/v2/sboms/id/by-identifier":
			return http.StatusNotFound, `{"error":"not found"}`
		case r.Method == http.MethodGet && r.URL.Path == "/pico/v2/sboms/14/versions":
			return http.StatusOK, `{"versions":[],"total_items":0,"total_pages":0,"current_page":0}`
		}
		t.Errorf("unexpected request %s %s", r.Method, r.URL.RequestURI())
		return http.StatusInternalServerError, `{}`
	}
}

// Wrong code this catches: exiting non-zero, or leaving out the warning, when only the source SBOM
// cannot be tagged.
func TestPicoCommands_TagDeploymentSourceNotTaggedWarnsAndPasses(t *testing.T) {
	fakePico(t, tagDeploymentResponder(t, http.StatusCreated))

	out, log, err := runSbomsJSON(t, "tag-deployment", "42", "99", "prod", "--commit-time", "2026-10-01T12:00:00Z")
	require.NoError(t, err)

	assert.JSONEq(t, `{"label": "environment", "value": "prod",
		"image": {"sbom_id": 42, "version_id": 99, "result": "created", "ended_version_ids": [98]},
		"source": {"sbom_id": 14, "name": "app-source", "result": "not_tagged", "ended_version_ids": [],
			"message": "no version at commit aaa; no version at or before 2026-10-01T12:05:00Z (5 minutes after the commit time), so there is no version to tag"}}`, out)
	assert.Contains(t, log, "Created tag 15 (environment=prod) on SBOM 42 version 99")
	assert.Contains(t, log, "warning: Source SBOM 14 (app-source) was not tagged environment=prod: no version at commit aaa; no version at or before 2026-10-01T12:05:00Z (5 minutes after the commit time), so there is no version to tag.\n")
}

// Wrong code this catches: going on to find and tag the source SBOM after the image tag failed, or
// ignoring --label and moving environment=<value>.
func TestPicoCommands_TagDeploymentImageFailureLeavesSourceAlone(t *testing.T) {
	requests := fakePico(t, tagDeploymentResponder(t, http.StatusInternalServerError))

	out, _, err := runSbomsJSON(t, "tag-deployment", "42", "99", "eu-west", "--label", "region")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to move tag region=eu-west on SBOM #42")

	assert.JSONEq(t, `{"label": "region", "value": "eu-west"}`, out, "the failed image step is left out")
	got := requests()
	require.Len(t, got, 2, "only the image listing and the failed create")
	assert.Equal(t, "region", got[0].Query.Get("sbom_tag_label"))
	assert.Equal(t, http.MethodPost, got[1].Method)
	assert.JSONEq(t, `{"tag_label":"region","tag_value":"eu-west"}`, got[1].Body)
}

// byIdentifierResponder answers the identifier lookup with rows and passes every other request to next.
func byIdentifierResponder(rows string, next picoResponder) picoResponder {
	return func(r *http.Request) (int, string) {
		if r.Method == http.MethodPost && r.URL.Path == "/pico/v2/sboms/id/by-identifier" {
			return http.StatusOK, rows
		}
		return next(r)
	}
}

// testDigest is a well-formed image digest, lowercase as the CLI sends it.
var testDigest = "sha256:" + strings.Repeat("ab", 32)

// Wrong code this catches: tagging something other than the picked version, leaving the name out of
// the JSON or the chosen version out of stderr, sending the wrong identifier, or saying "commit" for a
// digest lookup.
func TestPicoCommands_TagDeploymentByLookup(t *testing.T) {
	tests := []struct {
		name     string
		args     []string
		wantBody string
		wantLog  string
	}{
		{
			name:     "commit-sha",
			args:     []string{"--commit-sha", "aaa"},
			wantBody: `{"commit_sha":"aaa"}`,
			wantLog:  "Commit aaa: tagging image SBOM 42 (app-image) version 99\n",
		},
		{
			name:     "image-digest",
			args:     []string{"--image-digest", testDigest},
			wantBody: `{"image_digest":"` + testDigest + `"}`,
			wantLog:  "Image digest " + testDigest + ": tagging image SBOM 42 (app-image) version 99\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			requests := fakePico(t, byIdentifierResponder(
				`[{"sbom_id":42,"version_id":99,"name":"app-image","sbom_type":"image","is_hidden":false}]`,
				tagDeploymentResponder(t, http.StatusCreated)))

			out, log, err := runSbomsJSON(t, append([]string{"tag-deployment", "prod"}, tt.args...)...)
			require.NoError(t, err)

			assert.JSONEq(t, `{"label": "environment", "value": "prod",
				"image": {"sbom_id": 42, "name": "app-image", "version_id": 99, "result": "created", "ended_version_ids": [98]},
				"source": {"sbom_id": 14, "name": "app-source", "result": "not_tagged", "ended_version_ids": [],
					"message": "no version at commit aaa; no version at or before 2026-10-01T12:20:00Z, so there is no version to tag"}}`, out)
			assert.Contains(t, log, tt.wantLog)
			got := requests()
			require.NotEmpty(t, got)
			assert.JSONEq(t, tt.wantBody, got[0].Body)
		})
	}
}

// Wrong code this catches: tagging one of several image SBOMs when --name is missing, or printing
// no JSON when the pick fails.
func TestPicoCommands_TagDeploymentByCommitShaPickFailureTagsNothing(t *testing.T) {
	requests := fakePico(t, byIdentifierResponder(
		`[{"sbom_id":42,"version_id":99,"name":"ghcr.io/acme/api","sbom_type":"image","is_hidden":false},
		  {"sbom_id":43,"version_id":100,"name":"ghcr.io/acme/web","sbom_type":"image","is_hidden":false}]`,
		tagDeploymentResponder(t, http.StatusCreated)))

	out, _, err := runSbomsJSON(t, "tag-deployment", "--commit-sha", "aaa", "prod")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "pass --name")

	assert.JSONEq(t, `{"label": "environment", "value": "prod"}`, out)
	assert.Len(t, requests(), 1, "only the commit lookup")
}

// Wrong code this catches: returning the bare API 404 for a digest, which doesn't say which digest
// Pico records.
func TestPicoCommands_IDByIdentifierDigestNotFoundExplains(t *testing.T) {
	fakePico(t, func(*http.Request) (int, string) { return http.StatusNotFound, `{"error":"not found"}` })

	err := runPicoCmd(t, sboms(), "id-by-identifier", "--image-digest", testDigest)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no SBOM version has image digest "+testDigest)
	assert.Contains(t, err.Error(), "not the image ID or a platform-specific digest")
}

func TestPickImage(t *testing.T) {
	image := func(sbomID, versionID int, name string) pico.SbomVersionMatch {
		return pico.SbomVersionMatch{SbomID: sbomID, VersionID: versionID, Name: name, SbomType: "image"}
	}
	tests := []struct {
		name        string
		rows        []pico.SbomVersionMatch
		ids         pico.SbomIdentifiers // default: commit aaa
		flagName    string
		wantVersion int
		wantErr     []string
	}{
		{
			// Wrong code: taking the highest or last row, counting one SBOM's two versions as two
			// SBOMs, or counting source or hidden SBOMs.
			name: "newest version of the one visible image SBOM",
			rows: []pico.SbomVersionMatch{
				{SbomID: 14, VersionID: 500, Name: "app-source", SbomType: "source"},
				image(42, 99, "app-image"),
				image(42, 98, "app-image"),
				{SbomID: 50, VersionID: 700, Name: "old-image", SbomType: "image", IsHidden: true},
			},
			wantVersion: 99,
		},
		{
			name:     "full-name match wins over a match on the end of the name",
			rows:     []pico.SbomVersionMatch{image(1, 10, "ghcr.io/acme/api"), image(2, 20, "api")},
			flagName: "API",
			// Wrong code: trying the end-of-name match first, or together with the full name.
			wantVersion: 20,
		},
		{
			name: "end of the name matches only at a slash",
			rows: []pico.SbomVersionMatch{
				image(1, 10, "api-gateway"), image(2, 20, "ghcr.io/acme/my-api"), image(3, 30, "ghcr.io/Acme/API"),
			},
			flagName: "api",
			// Wrong code: a plain suffix or substring match, which also picks my-api.
			wantVersion: 30,
		},
		{
			name:     "end-of-name match on several SBOMs lists every image SBOM",
			rows:     []pico.SbomVersionMatch{image(1, 10, "ghcr.io/acme/api"), image(2, 20, "ghcr.io/other/api"), image(3, 30, "web")},
			flagName: "api",
			wantErr:  []string{"matches 2 image SBOMs", "ghcr.io/acme/api (SBOM 1)", "ghcr.io/other/api (SBOM 2)", "web (SBOM 3)"},
		},
		{
			name:     "name is never ignored, even with one image SBOM",
			rows:     []pico.SbomVersionMatch{image(1, 10, "api-gateway")},
			flagName: "api",
			wantErr:  []string{`--name "api" matches no image SBOM`, "api-gateway (SBOM 1)"},
		},
		{
			name: "no visible image SBOM lists what is at the commit",
			rows: []pico.SbomVersionMatch{
				{SbomID: 1, VersionID: 10, Name: "app", SbomType: "unknown"},
				{SbomID: 2, VersionID: 20, Name: "old", SbomType: "image", IsHidden: true},
			},
			wantErr: []string{"no visible image SBOM", "app (SBOM 1): unknown, visible", "old (SBOM 2): image, hidden"},
		},
		{
			name:    "nothing at the commit",
			wantErr: []string{"no SBOM was uploaded with commit SHA aaa", "full SHA"},
		},
		{
			// The same image pushed to two repositories. Wrong code: picking one, or naming a commit.
			name:    "two image SBOMs with the digest",
			rows:    []pico.SbomVersionMatch{image(1, 10, "ghcr.io/acme/api"), image(2, 20, "123.dkr.ecr.us-east-1.amazonaws.com/api")},
			ids:     pico.SbomIdentifiers{ImageDigest: testDigest},
			wantErr: []string{"2 image SBOMs with image digest " + testDigest + ", so nothing was tagged; pass --name"},
		},
		{
			// Wrong code: the commit's message, which says nothing about which digest is recorded.
			name:    "nothing with the digest",
			ids:     pico.SbomIdentifiers{ImageDigest: testDigest},
			wantErr: []string{"no SBOM version has image digest " + testDigest, "waybill v0.20.0", "not the image ID or a platform-specific digest"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ids := tt.ids
			if ids == (pico.SbomIdentifiers{}) {
				ids.CommitSha = "aaa"
			}
			got, err := pickImage(tt.rows, ids, tt.flagName)
			if tt.wantErr != nil {
				require.Error(t, err)
				for _, want := range tt.wantErr {
					assert.Contains(t, err.Error(), want)
				}
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.wantVersion, got.VersionID)
		})
	}
}
