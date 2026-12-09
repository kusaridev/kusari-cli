// Copyright (c) Kusari <https://www.kusari.dev/>
// SPDX-License-Identifier: MIT

package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/kusaridev/kusari-cli/v2/pkg/pico"
	"github.com/spf13/cobra"
)

func sboms() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "sboms",
		Short: "Query and tag SBOMs",
		Long:  "Look up SBOMs and their versions, and create, update, move, and delete the tags on versions",
	}

	cmd.AddCommand(picoSbomIDsByIdentifier())
	cmd.AddCommand(picoSbomIDsByRepo())
	cmd.AddCommand(picoSbomListVersions())
	cmd.AddCommand(picoSbomVersionListTags())
	cmd.AddCommand(picoSbomVersionCreateTag())
	cmd.AddCommand(picoSbomVersionGetTag())
	cmd.AddCommand(picoSbomVersionUpdateTag())
	cmd.AddCommand(picoSbomVersionDeleteTag())
	cmd.AddCommand(picoSbomVersionMoveTag())
	cmd.AddCommand(picoSbomFindSourceVersion())
	cmd.AddCommand(picoSbomTagDeployment())

	return cmd
}

func picoSbomListVersions() *cobra.Command {
	var opts pico.GetSbomVersionsOptions

	cmd := &cobra.Command{
		Use:   "versions <sbom-id>",
		Short: "Get versions of an SBOM",
		Long:  "Get paginated list of all historical versions of an SBOM by its ID",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			sbomID, err := parseIDArg(args[0], "SBOM")
			if err != nil {
				return err
			}

			if opts.AsOf != "" {
				if opts.AsOf, err = parseTimestampFlag("as-of", opts.AsOf); err != nil {
					return err
				}
			}

			client, err := newPicoClient()
			if err != nil {
				return err
			}

			ctx := context.Background()
			result, err := client.GetSbomVersions(ctx, sbomID, opts)
			if err != nil {
				return fmt.Errorf("failed to fetch SBOM #%d versions: %w", sbomID, err)
			}

			return printJSON(result)
		},
	}

	addPaginationFlags(cmd, &opts.Page, &opts.Size, 1000, 1000)
	cmd.Flags().StringVar(&opts.Sort, "sort", "", "Sort order (default: newest first). One of: sbom_time_desc, sbom_time_asc, sbom_type_desc, sbom_type_asc")
	cmd.Flags().StringVar(&opts.TagLabel, "sbom-tag-label", "", "SBOM tag label (default: none, ex: 'environment')")
	cmd.Flags().StringVar(&opts.TagValue, "sbom-tag-value", "", "SBOM tag value (default: none, ex: 'prod')")
	cmd.Flags().StringVar(&opts.AsOf, "as-of", "", "Report which versions were in that state at this RFC3339 instant, or 'now' (ex: '2025-01-01T00:00:00Z')")
	cmd.MarkFlagsRequiredTogether("sbom-tag-label", "sbom-tag-value")

	return cmd
}

func picoSbomVersionListTags() *cobra.Command {
	var opts pico.ListSbomVersionTagsOptions

	cmd := &cobra.Command{
		Use:   "tags <sbom-id> <version-id>",
		Short: "Get tags on an SBOM version",
		Long:  "Get paginated list of tags applied to a specific SBOM version. A tag is an interval: it applies from start_timestamp until end_timestamp, and an absent end_timestamp means it is still in effect. Ended tags are included by default; use --active to return only tags still in effect.",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			sbomID, err := parseIDArg(args[0], "SBOM")
			if err != nil {
				return err
			}

			versionID, err := parseIDArg(args[1], "version")
			if err != nil {
				return err
			}

			client, err := newPicoClient()
			if err != nil {
				return err
			}

			ctx := context.Background()
			result, err := client.ListSbomVersionTags(ctx, sbomID, versionID, opts)
			if err != nil {
				return fmt.Errorf("failed to fetch tags for SBOM #%d version #%d: %w", sbomID, versionID, err)
			}

			return printJSON(result)
		},
	}

	addPaginationFlags(cmd, &opts.Page, &opts.Size, 1000, 1000)
	cmd.Flags().StringVar(&opts.Label, "label", "", "Only return tags with this exact label, case-insensitive (default: none, ex: 'environment')")
	cmd.Flags().BoolVar(&opts.Active, "active", false, "Only return tags still in effect (no end_timestamp)")

	return cmd
}

func picoSbomVersionCreateTag() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "create-tag <sbom-id> <version-id> <label> <value>",
		Short: "Add a tag to an SBOM version",
		Long:  "Create a tag (label/value pair) on a specific SBOM version. The server sets the start timestamp and lowercases the label and value. Fails with 409 if the version already has the same label and value still in effect.",
		Args:  cobra.ExactArgs(4),
		RunE: func(cmd *cobra.Command, args []string) error {
			sbomID, err := parseIDArg(args[0], "SBOM")
			if err != nil {
				return err
			}

			versionID, err := parseIDArg(args[1], "version")
			if err != nil {
				return err
			}

			tagLabel := args[2]
			tagValue := args[3]
			if tagLabel == "" || tagValue == "" {
				return fmt.Errorf("label and value must not be empty")
			}

			client, err := newPicoClient()
			if err != nil {
				return err
			}

			ctx := context.Background()
			result, err := client.CreateSbomVersionTag(ctx, sbomID, versionID, tagLabel, tagValue)
			if err != nil {
				return fmt.Errorf("failed to create tag on SBOM #%d version #%d: %w", sbomID, versionID, err)
			}

			return printJSON(result)
		},
	}

	return cmd
}

// parseSbomTagIDs parses the <sbom-id> <version-id> <tag-id> positional args shared by the per-tag commands.
func parseSbomTagIDs(args []string) (sbomID, versionID, tagID int, err error) {
	if sbomID, err = parseIDArg(args[0], "SBOM"); err != nil {
		return 0, 0, 0, err
	}
	if versionID, err = parseIDArg(args[1], "version"); err != nil {
		return 0, 0, 0, err
	}
	if tagID, err = parseIDArg(args[2], "tag"); err != nil {
		return 0, 0, 0, err
	}
	return sbomID, versionID, tagID, nil
}

// parseTimestampFlag validates an RFC3339 timestamp flag value. "now" is replaced with the current UTC time.
func parseTimestampFlag(name, value string) (string, error) {
	if value == "now" {
		return time.Now().UTC().Format(time.RFC3339), nil
	}
	if _, err := time.Parse(time.RFC3339, value); err != nil {
		return "", fmt.Errorf("invalid --%s: must be RFC3339 (ex: '2025-01-01T00:00:00Z') or 'now': %w", name, err)
	}
	return value, nil
}

func picoSbomVersionGetTag() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "tag <sbom-id> <version-id> <tag-id>",
		Short: "Get a specific tag on an SBOM version",
		Long:  "Get a single tag by ID. The tag must belong to the given SBOM version.",
		Args:  cobra.ExactArgs(3),
		RunE: func(cmd *cobra.Command, args []string) error {
			sbomID, versionID, tagID, err := parseSbomTagIDs(args)
			if err != nil {
				return err
			}

			client, err := newPicoClient()
			if err != nil {
				return err
			}

			ctx := context.Background()
			result, err := client.GetSbomVersionTag(ctx, sbomID, versionID, tagID)
			if err != nil {
				return fmt.Errorf("failed to fetch tag #%d on SBOM #%d version #%d: %w", tagID, sbomID, versionID, err)
			}

			return printJSON(result)
		},
	}

	return cmd
}

func picoSbomVersionUpdateTag() *cobra.Command {
	var (
		tagLabel string
		tagValue string
		start    string
		end      string
		reopen   bool
	)

	cmd := &cobra.Command{
		Use:   "update-tag <sbom-id> <version-id> <tag-id>",
		Short: "Update a tag on an SBOM version",
		Long: `Partially update a tag. Only the flags provided are written; everything else keeps its stored value.

To end a tag (stop it applying while keeping its history), set --end. Use '--end now' to end it at the current time.
To re-open a closed tag, pass --reopen. --end must be after the tag's start timestamp and must not be in the future.
Label and value are lowercased by the server. Fails with 409 if the change would leave the version carrying the same label and value open twice at once.`,
		Args: cobra.ExactArgs(3),
		RunE: func(cmd *cobra.Command, args []string) error {
			sbomID, versionID, tagID, err := parseSbomTagIDs(args)
			if err != nil {
				return err
			}

			labelSet := cmd.Flags().Changed("label")
			valueSet := cmd.Flags().Changed("value")
			startSet := cmd.Flags().Changed("start")
			endSet := cmd.Flags().Changed("end")

			body := map[string]any{}
			if labelSet {
				if tagLabel == "" {
					return fmt.Errorf("--label must not be empty")
				}
				body["tag_label"] = tagLabel
			}
			if valueSet {
				if tagValue == "" {
					return fmt.Errorf("--value must not be empty")
				}
				body["tag_value"] = tagValue
			}
			if startSet {
				ts, err := parseTimestampFlag("start", start)
				if err != nil {
					return err
				}
				body["start_timestamp"] = ts
			}
			if endSet {
				ts, err := parseTimestampFlag("end", end)
				if err != nil {
					return err
				}
				body["end_timestamp"] = ts
			}
			if reopen {
				body["end_timestamp"] = nil
			}
			// Cobra guarantees at least one flag was passed, but --reopen=false passes that check
			// while changing nothing; refuse rather than send an empty PATCH.
			if len(body) == 0 {
				return fmt.Errorf("no changes requested")
			}

			client, err := newPicoClient()
			if err != nil {
				return err
			}

			ctx := context.Background()
			result, err := client.UpdateSbomVersionTag(ctx, sbomID, versionID, tagID, body)
			if err != nil {
				return fmt.Errorf("failed to update tag #%d on SBOM #%d version #%d: %w", tagID, sbomID, versionID, err)
			}

			return printJSON(result)
		},
	}

	cmd.Flags().StringVar(&tagLabel, "label", "", "New tag label (ex: 'environment')")
	cmd.Flags().StringVar(&tagValue, "value", "", "New tag value (ex: 'production')")
	cmd.Flags().StringVar(&start, "start", "", "New start timestamp, RFC3339 or 'now' (ex: '2025-01-01T00:00:00Z')")
	cmd.Flags().StringVar(&end, "end", "", "End timestamp to close the tag, RFC3339 or 'now' (ex: '2025-01-01T00:00:00Z')")
	cmd.Flags().BoolVar(&reopen, "reopen", false, "Clear the end timestamp so a closed tag is in effect again")
	cmd.MarkFlagsOneRequired("label", "value", "start", "end", "reopen")
	cmd.MarkFlagsMutuallyExclusive("end", "reopen")

	return cmd
}

func picoSbomVersionDeleteTag() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "delete-tag <sbom-id> <version-id> <tag-id>",
		Short: "Delete a tag on an SBOM version",
		Long:  "Permanently remove a tag, including any record that it ever applied. To stop a tag applying while keeping its history, use update-tag --end instead.",
		Args:  cobra.ExactArgs(3),
		RunE: func(cmd *cobra.Command, args []string) error {
			sbomID, versionID, tagID, err := parseSbomTagIDs(args)
			if err != nil {
				return err
			}

			client, err := newPicoClient()
			if err != nil {
				return err
			}

			ctx := context.Background()
			if err := client.DeleteSbomVersionTag(ctx, sbomID, versionID, tagID); err != nil {
				return fmt.Errorf("failed to delete tag #%d on SBOM #%d version #%d: %w", tagID, sbomID, versionID, err)
			}

			fmt.Printf("Tag %d on SBOM %d version %d deleted\n", tagID, sbomID, versionID)
			return nil
		},
	}

	return cmd
}

func picoSbomIDsByIdentifier() *cobra.Command {
	var commitSha, imageDigest string

	cmd := &cobra.Command{
		Use:   "id-by-identifier (--commit-sha <sha> | --image-digest <digest>)",
		Short: "Find SBOM and version IDs by identifier",
		Long: `Find the SBOM ID and version ID of every SBOM version matching the given identifiers.

Pass --commit-sha, --image-digest, or both; with both, a version must match both. This is an exact
lookup, so it also returns versions of hidden SBOMs. Rows are newest upload first.`,
		Example: `  # Every SBOM version uploaded with a commit:
  kusari platform sboms id-by-identifier --commit-sha "$COMMIT_SHA"

  # The image SBOM versions of a pushed image:
  kusari platform sboms id-by-identifier --image-digest "ghcr.io/acme/api@$IMAGE_DIGEST"`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			ids, err := identifierFlags(cmd, commitSha, imageDigest)
			if err != nil {
				return err
			}

			client, err := newPicoClient()
			if err != nil {
				return err
			}

			ctx := context.Background()
			result, err := client.FindSbomIDsByIdentifier(ctx, ids)
			var apiErr *pico.APIError
			if ids.ImageDigest != "" && errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusNotFound {
				return digestNoMatchError(ids)
			}
			if err != nil {
				return fmt.Errorf("failed to find SBOM IDs for %s: %w", ids, err)
			}

			return printJSON(result)
		},
	}

	cmd.Flags().StringVar(&commitSha, "commit-sha", "", "Full commit SHA recorded on the SBOM at ingestion time")
	cmd.Flags().StringVar(&imageDigest, "image-digest", "", imageDigestFlagHelp)
	cmd.MarkFlagsOneRequired("commit-sha", "image-digest")

	return cmd
}

const imageDigestFlagHelp = "Registry digest of the image's manifest or multi-arch index, as the push reported it: sha256:<64 hex digits> or <image ref>@sha256:<64 hex digits>"

// imageDigestPattern is the only digest form the Pico API accepts, apart from the case of the hex.
var imageDigestPattern = regexp.MustCompile(`^sha256:[0-9a-fA-F]{64}$`)

// parseImageDigest returns the sha256:<hex> part of a bare digest or an <image ref>@<digest>, with the
// hex lowercased. The repository in a ref is dropped: the API matches on the digest alone.
func parseImageDigest(value string) (string, error) {
	digest := value
	if ref, d, ok := strings.Cut(value, "@"); ok && ref != "" {
		digest = d
	}
	if !imageDigestPattern.MatchString(digest) {
		return "", fmt.Errorf("invalid --image-digest %q: pass sha256:<64 hex digits> or <image ref>@sha256:<64 hex digits>", value)
	}
	return strings.ToLower(digest), nil
}

// identifierFlags builds the lookup identifiers from whichever of --commit-sha and --image-digest
// were passed, rejecting an empty or malformed value before any API call.
func identifierFlags(cmd *cobra.Command, commitSha, imageDigest string) (pico.SbomIdentifiers, error) {
	var ids pico.SbomIdentifiers
	if cmd.Flags().Changed("commit-sha") {
		if commitSha == "" {
			return ids, fmt.Errorf("--commit-sha must not be empty")
		}
		ids.CommitSha = commitSha
	}
	if cmd.Flags().Changed("image-digest") {
		digest, err := parseImageDigest(imageDigest)
		if err != nil {
			return ids, err
		}
		ids.ImageDigest = digest
	}
	return ids, nil
}

func picoSbomIDsByRepo() *cobra.Command {
	var opts pico.FindSbomIDsByRepoOptions

	cmd := &cobra.Command{
		Use:   "id-by-repo",
		Short: "Find SBOM IDs by repository",
		Long: `Find every SBOM whose upload metadata matches the given forge, org, repo, and (optional) subrepo path.

One repo can hold many SBOMs, so this returns only visible SBOMs by default; use --visibility hidden to return
only hidden ones instead. Returns a 404 error if no SBOM matches.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			client, err := newPicoClient()
			if err != nil {
				return err
			}

			ctx := context.Background()
			result, err := client.FindSbomIDsByRepo(ctx, opts)
			if err != nil {
				return fmt.Errorf("failed to find SBOM IDs for %s/%s/%s: %w", opts.Forge, opts.Org, opts.Repo, err)
			}

			return printJSON(result)
		},
	}

	cmd.Flags().StringVar(&opts.Forge, "forge", "", "Forge recorded in the SBOM's upload metadata (required, ex: 'github.com')")
	cmd.Flags().StringVar(&opts.Org, "org", "", "Organization recorded in the SBOM's upload metadata (required, ex: 'kusaridev')")
	cmd.Flags().StringVar(&opts.Repo, "repo", "", "Repo recorded in the SBOM's upload metadata (required, ex: 'iac')")
	cmd.Flags().StringVar(&opts.SubrepoPath, "subrepo-path", "", "Subrepo path recorded in the SBOM's upload metadata (default: none, ex: 'app-code/frontend-console')")
	cmd.Flags().StringVar(&opts.Visibility, "visibility", "", "Visibility filter (active|hidden, default: active)")
	for _, name := range []string{"forge", "org", "repo"} {
		if err := cmd.MarkFlagRequired(name); err != nil {
			panic(err)
		}
	}

	return cmd
}

func picoSbomVersionMoveTag() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "move-tag <sbom-id> <version-id> <label> <value>",
		Short: "Make a version the only one carrying a tag",
		Long: `Tag the given version with label=value and end that tag on every other version of the SBOM,
in one command. This is the deploy step for a CI pipeline: after a version is deployed to an
environment, move the environment tag to it.

The tags on the other versions are ended at the instant the tag on the given version started, so
the intervals meet with no gap or overlap. That timestamp comes from the server, not this machine.
If another version's tag started later than that (only possible if it was created outside this
command), it is ended at the current time instead.

Safe to rerun: if the given version already carries the tag it is left as is, and any other
versions still carrying it are ended.`,
		Example: `  # After deploying SBOM 42 version 99 to prod:
  kusari platform sboms move-tag 42 99 environment prod`,
		Args: cobra.ExactArgs(4),
		RunE: func(cmd *cobra.Command, args []string) error {
			sbomID, err := parseIDArg(args[0], "SBOM")
			if err != nil {
				return err
			}

			versionID, err := parseIDArg(args[1], "version")
			if err != nil {
				return err
			}

			tagLabel := args[2]
			tagValue := args[3]
			if tagLabel == "" || tagValue == "" {
				return fmt.Errorf("label and value must not be empty")
			}

			client, err := newPicoClient()
			if err != nil {
				return err
			}

			ctx := context.Background()
			res, moveErr := client.MoveSbomVersionTag(ctx, sbomID, versionID, tagLabel, tagValue)
			if res != nil {
				printMoveTagResult(os.Stdout, res, sbomID, moveErr != nil)
			}
			if moveErr != nil {
				return fmt.Errorf("failed to move tag %s=%s on SBOM #%d: %w", tagLabel, tagValue, sbomID, moveErr)
			}
			return nil
		},
	}

	return cmd
}

// printMoveTagResult reports each step MoveSbomVersionTag completed, one line per tag. When failed is
// true the run stopped early, so an empty Ended list means "did not get that far", not "nothing to end".
func printMoveTagResult(w io.Writer, res *pico.MoveTagResult, sbomID int, failed bool) {
	switch {
	case res.Created != nil:
		t := res.Created
		_, _ = fmt.Fprintf(w, "Created tag %d (%s=%s) on SBOM %d version %d, in effect from %s\n", t.ID, t.TagLabel, t.TagValue, sbomID, t.VersionID, t.StartTimestamp)
	case res.Existing != nil:
		t := res.Existing
		_, _ = fmt.Fprintf(w, "SBOM %d version %d already carries tag %d (%s=%s) since %s; left as is\n", sbomID, t.VersionID, t.ID, t.TagLabel, t.TagValue, t.StartTimestamp)
	}
	for _, t := range res.Ended {
		end := ""
		if t.EndTimestamp != nil {
			end = *t.EndTimestamp
		}
		_, _ = fmt.Fprintf(w, "Ended tag %d (%s=%s) on SBOM %d version %d at %s\n", t.ID, t.TagLabel, t.TagValue, sbomID, t.VersionID, end)
	}
	if !failed && len(res.Ended) == 0 && (res.Created != nil || res.Existing != nil) {
		_, _ = fmt.Fprintln(w, "No other versions carried that tag")
	}
}

func picoSbomFindSourceVersion() *cobra.Command {
	var opts pico.FindSourceSbomVersionOptions

	cmd := &cobra.Command{
		Use:   "find-source-version <image-sbom-id> <image-version-id>",
		Short: "Find the source SBOM version that was deployed with an image SBOM version",
		Long: `Print, as JSON, which version of a source SBOM pairs with the version of an image SBOM, so a
CI pipeline can tag it. A source SBOM can only be found if it shares a component with the image SBOM.

The source SBOM version is chosen by the commit recorded on the image version, if there is one. Otherwise
it gets the newest version uploaded at most 5 minutes after --commit-time, the commit's committer date. Without --commit-time, it gets the newest
version uploaded at or before the image version's upload time.`,
		Example: `  # After deploying version 99 of image SBOM 42:
  kusari platform sboms find-source-version 42 99 --commit-time 2026-10-01T12:00:00Z`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			var err error
			if opts.ImageSbomID, err = parseIDArg(args[0], "SBOM"); err != nil {
				return err
			}
			if opts.ImageVersionID, err = parseIDArg(args[1], "version"); err != nil {
				return err
			}
			if err := validateCommitTime(cmd, opts.CommitTime); err != nil {
				return err
			}

			client, err := newPicoClient()
			if err != nil {
				return err
			}

			opts.Log = cmd.ErrOrStderr()
			ctx := context.Background()
			res, err := client.FindSourceSbomVersion(ctx, opts)
			if err != nil {
				return fmt.Errorf("failed to find the source SBOM version for SBOM #%d version #%d: %w", opts.ImageSbomID, opts.ImageVersionID, err)
			}

			printValueJSON(res)
			return nil
		},
	}

	cmd.Flags().StringVar(&opts.CommitTime, "commit-time", "", "Committer date of the image's commit, RFC3339. High recommended in case commit sha doesn't find a match. (default: the image version's upload time, ex: '2026-10-01T12:00:00Z')")

	return cmd
}

// validateCommitTime checks --commit-time when it was passed. Not parseTimestampFlag: "now" would let
// a redeploy of an old commit pick up versions uploaded after it.
func validateCommitTime(cmd *cobra.Command, value string) error {
	if !cmd.Flags().Changed("commit-time") {
		return nil
	}
	if _, err := time.Parse(time.RFC3339, value); err != nil {
		return fmt.Errorf("invalid --commit-time: must be the commit's committer date, RFC3339 (ex: '2026-10-01T12:00:00Z'): %w", err)
	}
	return nil
}

// Values of the "result" field in tag-deployment's output.
const (
	tagResultCreated       = "created"
	tagResultAlreadyTagged = "already_tagged"
	tagResultNotTagged     = "not_tagged"
)

// tagDeploymentOutput is what tag-deployment prints on stdout. Image and Source are set as each step
// finishes, so a step that failed is left out. Source is json.RawMessage("null") when there is no
// source SBOM.
type tagDeploymentOutput struct {
	Label  string       `json:"label"`
	Value  string       `json:"value"`
	Image  *taggedImage `json:"image,omitempty"`
	Source any          `json:"source,omitempty"`
}

type taggedImage struct {
	SbomID int `json:"sbom_id"`
	// Name is set only with --commit-sha or --image-digest.
	Name            string `json:"name,omitempty"`
	VersionID       int    `json:"version_id"`
	Result          string `json:"result"`
	EndedVersionIDs []int  `json:"ended_version_ids"`
}

type taggedSource struct {
	SbomID          int    `json:"sbom_id"`
	Name            string `json:"name"`
	VersionID       int    `json:"version_id,omitempty"`
	VersionFoundBy  string `json:"version_found_by,omitempty"`
	Result          string `json:"result"`
	EndedVersionIDs []int  `json:"ended_version_ids"`
	Message         string `json:"message"`
}

// moveResult maps a MoveTagResult to its "result" value and the versions it ended the tag on.
func moveResult(res *pico.MoveTagResult) (string, []int) {
	result := tagResultAlreadyTagged
	if res.Created != nil {
		result = tagResultCreated
	}
	ended := []int{}
	for _, t := range res.Ended {
		// Ended is ordered by version, and a version can hold the tag more than once.
		if len(ended) == 0 || ended[len(ended)-1] != t.VersionID {
			ended = append(ended, t.VersionID)
		}
	}
	return result, ended
}

func picoSbomTagDeployment() *cobra.Command {
	var label, commitTime, commitSha, imageDigest, name string

	cmd := &cobra.Command{
		Use:   "tag-deployment (<sbom-id> <version-id> | --commit-sha <sha> | --image-digest <digest>) [--name <name>] <value>",
		Short: "Tag a deployed image SBOM version, and its source SBOM version, with environment=<value> (or --label=<value>)",
		Long: `The deploy step for a CI pipeline. Moves the <label>=<value> tag (label "environment" by default)
to a deployed image SBOM version, then to the source SBOM version deployed with it.

Name the image version by its IDs, or look it up with --commit-sha, --image-digest, or both (a
version must then match both); this tags the newest matching image SBOM version. Hidden SBOMs and
other SBOM types are skipped. If several image SBOMs match, pick one with --name.

The image digest is the registry digest of the manifest or multi-arch index the push reported, not the
image ID or a platform-specific digest. It is recorded only from image SBOMs generated by waybill
v0.20.0 or later, or with waybill's --image-id given a digest.

Prints JSON on stdout and progress on stderr. Exits non-zero if the image version can't be tagged;
a source SBOM with no version to tag is only a warning.`,
		Example: `  # After deploying version 99 of image SBOM 42 to prod:
  kusari platform sboms tag-deployment 42 99 prod --commit-time 2026-10-01T12:00:00Z

  # After deploying the image built from a commit to prod:
  kusari platform sboms tag-deployment --commit-sha "$COMMIT_SHA" prod

  # The commit built several images; tag the one named ghcr.io/acme/api:
  kusari platform sboms tag-deployment --commit-sha "$COMMIT_SHA" --name acme/api prod

  # After deploying the image with the digest the push reported to prod:
  kusari platform sboms tag-deployment --image-digest "$IMAGE_DIGEST" prod`,
		Args: func(cmd *cobra.Command, args []string) error {
			if cmd.Flags().Changed("commit-sha") || cmd.Flags().Changed("image-digest") {
				if len(args) != 1 {
					return fmt.Errorf("with --commit-sha or --image-digest, pass only <value> (got %d arguments)", len(args))
				}
				return nil
			}
			if cmd.Flags().Changed("name") {
				return fmt.Errorf("--name needs --commit-sha or --image-digest")
			}
			if len(args) != 3 {
				return fmt.Errorf("pass <sbom-id> <version-id> <value>, --commit-sha <sha> <value>, or --image-digest <digest> <value> (got %d arguments)", len(args))
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			ids, err := identifierFlags(cmd, commitSha, imageDigest)
			if err != nil {
				return err
			}
			byLookup := ids != (pico.SbomIdentifiers{})
			var sbomID, versionID int
			if byLookup {
				if cmd.Flags().Changed("name") && name == "" {
					return fmt.Errorf("--name must not be empty")
				}
			} else {
				if sbomID, err = parseIDArg(args[0], "SBOM"); err != nil {
					return err
				}
				if versionID, err = parseIDArg(args[1], "version"); err != nil {
					return err
				}
			}
			value := args[len(args)-1]
			if label == "" || value == "" {
				return fmt.Errorf("label and value must not be empty")
			}
			if err := validateCommitTime(cmd, commitTime); err != nil {
				return err
			}
			// From here on errors are API errors, not usage mistakes; keep the usage text out of CI logs.
			cmd.SilenceUsage = true

			client, err := newPicoClient()
			if err != nil {
				return err
			}

			log := cmd.ErrOrStderr()
			ctx := context.Background()
			out := tagDeploymentOutput{Label: label, Value: value}
			// A pointer, so the steps filled in below are printed on every return.
			defer printValueJSON(&out)

			var imageName string
			if byLookup {
				rows, err := client.FindSbomVersionsByIdentifier(ctx, ids)
				if err != nil {
					return err
				}
				image, err := pickImage(rows, ids, name)
				if err != nil {
					return err
				}
				sbomID, versionID, imageName = image.SbomID, image.VersionID, image.Name
				desc := ids.String()
				_, _ = fmt.Fprintf(log, "%s%s: tagging image SBOM %d (%s) version %d\n", strings.ToUpper(desc[:1]), desc[1:], sbomID, imageName, versionID)
			}

			imageRes, err := client.MoveSbomVersionTag(ctx, sbomID, versionID, label, value)
			if imageRes != nil {
				printMoveTagResult(log, imageRes, sbomID, err != nil)
			}
			if err != nil {
				return fmt.Errorf("failed to move tag %s=%s on SBOM #%d: %w", label, value, sbomID, err)
			}
			out.Image = &taggedImage{SbomID: sbomID, Name: imageName, VersionID: versionID}
			out.Image.Result, out.Image.EndedVersionIDs = moveResult(imageRes)

			src, err := client.FindSourceSbomVersion(ctx, pico.FindSourceSbomVersionOptions{
				ImageSbomID: sbomID, ImageVersionID: versionID, CommitTime: commitTime, Log: log,
			})
			if err != nil {
				return fmt.Errorf("failed to find the source SBOM version for SBOM #%d version #%d: %w", sbomID, versionID, err)
			}
			if src == nil {
				out.Source = json.RawMessage("null")
				return nil
			}

			source := taggedSource{
				SbomID: src.SbomID, Name: src.Name, VersionID: src.VersionID,
				VersionFoundBy: src.VersionFoundBy, Message: src.Message,
			}
			if src.VersionID == 0 {
				source.Result, source.EndedVersionIDs = tagResultNotTagged, []int{}
				_, _ = fmt.Fprintf(log, "warning: Source SBOM %d (%s) was not tagged %s=%s: %s.\n", src.SbomID, src.Name, label, value, src.Message)
				out.Source = source
				return nil
			}

			srcRes, err := client.MoveSbomVersionTag(ctx, src.SbomID, src.VersionID, label, value)
			if srcRes != nil {
				printMoveTagResult(log, srcRes, src.SbomID, err != nil)
			}
			if err != nil {
				return fmt.Errorf("failed to move tag %s=%s on source SBOM #%d: %w", label, value, src.SbomID, err)
			}
			source.Result, source.EndedVersionIDs = moveResult(srcRes)
			out.Source = source
			return nil
		},
	}

	cmd.Flags().StringVar(&label, "label", "environment", "Tag label to move (ex: 'region')")
	cmd.Flags().StringVar(&commitTime, "commit-time", "", "Committer date of the deployed commit, RFC3339. Used to find the source SBOM version when none is at the image version's commit (default: the image version's upload time, ex: '2026-10-01T12:00:00Z')")
	cmd.Flags().StringVar(&commitSha, "commit-sha", "", "Full commit SHA recorded when the image SBOM was uploaded; tags the image SBOM version at that commit instead of taking <sbom-id> <version-id>")
	cmd.Flags().StringVar(&imageDigest, "image-digest", "", imageDigestFlagHelp+"; tags the image SBOM version with that digest instead of taking <sbom-id> <version-id>")
	cmd.Flags().StringVar(&name, "name", "", "With --commit-sha or --image-digest, the image SBOM to tag when several match: its full name, or the end of it after a '/', case-insensitive (ex: 'acme/api')")

	return cmd
}

// digestNoMatchError is the error for a lookup with an image digest that matched no version. It
// explains which digest is recorded, since a platform-specific digest or image ID never matches.
func digestNoMatchError(ids pico.SbomIdentifiers) error {
	msg := "no SBOM version has image digest " + ids.ImageDigest
	if ids.CommitSha != "" {
		msg = fmt.Sprintf("no SBOM version was uploaded with commit SHA %s and has image digest %s; pass the full SHA recorded at upload", ids.CommitSha, ids.ImageDigest)
	}
	return fmt.Errorf("%s. The digest is recorded only from image SBOMs generated by waybill v0.20.0 or later (or with waybill's --image-id given a digest), "+
		"and only for SBOMs uploaded since the Pico API began recording image digests. It is the registry digest of the manifest or multi-arch index the push reported, "+
		"not the image ID or a platform-specific digest", msg)
}

// pickImage picks the image SBOM version tag-deployment tags from rows, the versions matching ids,
// newest first. Only image versions of visible SBOMs count, and each SBOM counts once, by its newest
// such version. name, if set, must pick exactly one of those SBOMs.
func pickImage(rows []pico.SbomVersionMatch, ids pico.SbomIdentifiers, name string) (pico.SbomVersionMatch, error) {
	// where names the lookup in full, and found refers back to it in the lists of candidates.
	var where, found string
	switch {
	case ids.ImageDigest == "":
		where, found = "at commit "+ids.CommitSha, "at the commit"
	case ids.CommitSha == "":
		where, found = "with image digest "+ids.ImageDigest, "with the digest"
	default:
		where, found = fmt.Sprintf("at commit %s with image digest %s", ids.CommitSha, ids.ImageDigest), "at the commit with the digest"
	}

	if len(rows) == 0 {
		if ids.ImageDigest == "" {
			return pico.SbomVersionMatch{}, fmt.Errorf("no SBOM was uploaded with commit SHA %s; pass the full SHA recorded at upload (the lookup is exact, so a short SHA never matches)", ids.CommitSha)
		}
		return pico.SbomVersionMatch{}, digestNoMatchError(ids)
	}

	var images []pico.SbomVersionMatch
	seen := map[int]bool{}
	for _, r := range rows {
		if r.SbomType == "image" && !r.IsHidden && !seen[r.SbomID] {
			seen[r.SbomID] = true
			images = append(images, r)
		}
	}
	if len(images) == 0 {
		var list strings.Builder
		seen = map[int]bool{}
		for _, r := range rows {
			if seen[r.SbomID] {
				continue
			}
			seen[r.SbomID] = true
			visibility := "visible"
			if r.IsHidden {
				visibility = "hidden"
			}
			fmt.Fprintf(&list, "\n  %s (SBOM %d): %s, %s", r.Name, r.SbomID, r.SbomType, visibility)
		}
		return pico.SbomVersionMatch{}, fmt.Errorf("no visible image SBOM %s, so nothing was tagged. SBOMs %s (newest version's type):%s", where, found, list.String())
	}

	matches := images
	if name != "" {
		matches = filterImages(images, func(n string) bool { return strings.EqualFold(n, name) })
		if len(matches) == 0 {
			suffix := "/" + strings.ToLower(name)
			matches = filterImages(images, func(n string) bool { return strings.HasSuffix(strings.ToLower(n), suffix) })
		}
	}
	if len(matches) == 1 {
		return matches[0], nil
	}

	var list strings.Builder
	for _, r := range images {
		fmt.Fprintf(&list, "\n  %s (SBOM %d)", r.Name, r.SbomID)
	}
	switch {
	case name == "":
		return pico.SbomVersionMatch{}, fmt.Errorf("%d image SBOMs %s, so nothing was tagged; pass --name to pick one:%s", len(matches), where, list.String())
	case len(matches) == 0:
		return pico.SbomVersionMatch{}, fmt.Errorf("--name %q matches no image SBOM %s, so nothing was tagged. Image SBOMs %s:%s", name, where, found, list.String())
	default:
		return pico.SbomVersionMatch{}, fmt.Errorf("--name %q matches %d image SBOMs %s, so nothing was tagged; pass more of the name to pick one:%s", name, len(matches), where, list.String())
	}
}

func filterImages(images []pico.SbomVersionMatch, keep func(name string) bool) []pico.SbomVersionMatch {
	var out []pico.SbomVersionMatch
	for _, r := range images {
		if keep(r.Name) {
			out = append(out, r)
		}
	}
	return out
}
