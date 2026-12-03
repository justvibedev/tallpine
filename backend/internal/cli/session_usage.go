package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"tallpine.eu/tallpine/backend/internal/brand"
	"tallpine.eu/tallpine/backend/internal/httpd/apitypes"
)

type sessionUsageResponse struct {
	Models []apitypes.ModelUsagePayload `json:"models"`
}

// newSessionUsageCommand prints a session's cumulative token usage by model,
// for reading a compaction A/B test from the app instead of transcripts.
func newSessionUsageCommand(ctx *commandContext) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "usage [id]",
		Short: "Print a session's cumulative token usage by model (defaults to the current session)",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id := strings.TrimSpace(brand.Getenv("SESSION_ID"))
			if len(args) == 1 {
				id = strings.TrimSpace(args[0])
			}
			if id == "" {
				return usageError{errors.New("session id is required outside a Tallpine session (TALLPINE_SESSION_ID is not set)")}
			}
			var response sessionUsageResponse
			if err := ctx.getJSON(cmd.Context(), "sessions/"+url.PathEscape(id)+"/usage", &response); err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if asJSON {
				if response.Models == nil {
					response.Models = []apitypes.ModelUsagePayload{}
				}
				encoder := json.NewEncoder(out)
				encoder.SetIndent("", "  ")
				return encoder.Encode(response)
			}
			if len(response.Models) == 0 {
				_, err := fmt.Fprintln(out, "no token usage recorded")
				return err
			}
			table := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
			_, _ = fmt.Fprintln(table, "MODEL\tINPUT\tCACHE-WRITE\tCACHE-READ\tOUTPUT\tCREDITS\tCONTEXT\tTURNS")
			for _, m := range response.Models {
				_, _ = fmt.Fprintf(table, "%s\t%d\t%d\t%d\t%d\t%.2f\t%s\t%d\n", m.Model, m.InputTokens, m.CacheCreationTokens, m.CacheReadTokens, m.OutputTokens, m.Credits, contextCell(m.ContextPercent), m.Turns)
			}
			if err := table.Flush(); err != nil {
				return err
			}
			if creditsOnly(response.Models) {
				_, err := fmt.Fprintln(out, "Kiro reports credits, not tokens: the token columns stay 0 and CONTEXT is the share of the context window in use now.")
				return err
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "Print machine-readable JSON")
	return cmd
}

// contextCell prints how full the context window is, or "-" when the agent did
// not report it.
func contextCell(percent *float64) string {
	if percent == nil {
		return "-"
	}
	return fmt.Sprintf("%.0f%%", *percent)
}

// creditsOnly reports usage that was billed in credits with no token counts,
// which only Kiro records.
func creditsOnly(models []apitypes.ModelUsagePayload) bool {
	credits := false
	for _, m := range models {
		if m.InputTokens+m.CacheCreationTokens+m.CacheReadTokens+m.OutputTokens > 0 {
			return false
		}
		credits = credits || m.Credits > 0
	}
	return credits
}
