package cmd

import (
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"
	"github.com/steer-sh/steer-cli/internal/gate"
)

var commitGateRefuseCmd = &cobra.Command{
	Use:   "refuse SEQUENCE_ID FINDING_ID[,FINDING_ID...] {EVIDENCE | -}",
	Short: "Refuse a finding of a blocked commit, with evidence",
	Long: `refuse records why a blocked agent will not fix a finding. It applies when
reviewer.final_say is "reviewer"; the block message names the sequence and the
finding IDs, and one refusal can answer several IDs that report one defect.

The commit stays blocked. On its next retry a reviewer rules on the refusal: a
withdrawn finding is gone, and one that stands must be fixed and cannot be refused
again. EVIDENCE is a file and line, a test name, or the user's words; "-" reads it
from stdin.`,
	Example: `  steer commit-gate refuse 1a2b3c4d R1-2 "tests/test_empty.py:73 requires the label 0"
  steer commit-gate refuse 1a2b3c4d R1-2,R1-5 "zarr.py:1239 already calls it"`,
	Args: cobra.MinimumNArgs(3),
	RunE: func(cmd *cobra.Command, args []string) error {
		reason := strings.Join(args[2:], " ")
		if reason == "-" {
			raw, err := io.ReadAll(io.LimitReader(cmd.InOrStdin(), gate.MaxRefusalChars+1))
			if err != nil {
				return err
			}
			reason = string(raw)
		}
		if err := prepareState(); err != nil {
			return err
		}
		ids := strings.Split(args[1], ",")
		left, err := gate.Refuse(gateConfig(), strings.TrimPrefix(args[0], "#"), ids, reason)
		if err != nil {
			return err
		}
		fmt.Fprintf(cmd.OutOrStdout(), "Refusal recorded for %s. A reviewer rules on it when you retry the commit.\n",
			strings.Join(ids, ", "))
		if len(left) > 0 {
			fmt.Fprintf(cmd.OutOrStdout(), "Still to fix or refuse: %s.\n", strings.Join(left, ", "))
		}
		return nil
	},
}

func init() { commitGateCmd.AddCommand(commitGateRefuseCmd) }
