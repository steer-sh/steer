package cmd

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"
	"github.com/steer-sh/steer-cli/internal/builtinguard/policy"
	"github.com/steer-sh/steer-cli/internal/claude"
	"github.com/steer-sh/steer-cli/internal/status"
	"github.com/steer-sh/steer-cli/internal/styles"
	"github.com/steer-sh/steer-cli/internal/tier"
	"github.com/steer-sh/steer-cli/internal/utils"
)

var removeCmd = &cobra.Command{
	Use:   "remove <hook-name-or-path>",
	Short: "Remove an individual hook",
	Long: `Remove deletes an individual hook file and re-syncs all steer-managed
artifacts:
- archives the hook file, its fixtures and its manifest entry under archive/
- removes hook file from hooks directory
- removes hook entry from steer-manifest.json
- removes associated rule line from CLAUDE.md
- re-consolidates steer-hooks.py
- removes master hook registration when no hooks remain`,
	Example: `  steer guard remove no-var-hook --force
  steer guard remove no-var-hook --reason "blocks legitimate var in shell scripts"
  steer guard remove .steer/hooks/no-var-hook.py`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		fmt.Println()
		fmt.Println(styles.MainHeader.Render("🗑️  Remove Hook"))
		fmt.Println()

		scope := currentScope()
		identifier := args[0]
		force, _ := cmd.Flags().GetBool("force")
		reason, _ := cmd.Flags().GetString("reason")

		hook, err := claude.ResolveRemoval(scope, identifier)
		if err != nil {
			// A hook in the other scope or an unowned guard file is this tier's,
			// so the other tiers' remove commands are not the reader's next step.
			if errors.Is(err, claude.ErrHookInOtherScope) || errors.Is(err, claude.ErrUnownedGuardFile) || errors.Is(err, claude.ErrNotAGuardFile) {
				return err
			}
			return fmt.Errorf("%w\n%s", err, otherTierRemoveHint(tier.Guard, identifier, scope))
		}
		// bin install puts back a built-in guard its setting leaves on, so a
		// removal would last until the next update; the setting is the switch.
		if manifest, err := claude.LoadManifest(scope); err == nil &&
			strings.EqualFold(manifest.Hooks[hook.Name].Source, claude.SourceSteer) {
			if p, ok := policy.Of(hook.Name); ok {
				return fmt.Errorf("%s is Steer's %s, which its setting keeps installed; "+
					"turn it off with: %s", hook.Name, p.Label, p.OffCommand)
			}
			return fmt.Errorf("%s is a guard Steer installs, which a setting keeps installed", hook.Name)
		}

		stray := ""
		if file := claude.StrayStemFile(scope, hook.Name); file != "" {
			stray = fmt.Sprintf("\nStays: %s has no manifest entry and stays in the store, where the master still runs it", file)
		}

		if !force {
			fmt.Println(styles.WarningBox.Render(fmt.Sprintf(
				"Hook: %s\nPath: %s\nScope: %s%s",
				hook.Name,
				hook.Path,
				scope,
				stray,
			)))
			fmt.Printf("%s ", styles.BrandText.Render("Are you sure? (y/N):"))
			reader := bufio.NewReader(os.Stdin)
			response, _ := reader.ReadString('\n')
			response = strings.TrimSpace(strings.ToLower(response))
			if response != "y" && response != "yes" {
				fmt.Println(styles.InfoBox.Render("Cancelled."))
				return nil
			}
		}

		targets, err := currentRegistrars(currentScope())
		if err != nil {
			return err
		}

		utils.Working("Removing hook and syncing managed artifacts...")
		result, err := claude.RemoveManagedHook(scope, identifier, claude.RemoveOptions{Reason: strings.TrimSpace(reason)}, targets...)
		if err != nil {
			return err
		}

		fmt.Println()
		fmt.Println(styles.SuccessBox.Render(fmt.Sprintf(
			"Removed hook: %s\nHarness: %s\nArchived: %s%s", hook.Name, harnessNames(targets), result.ArchivePath, stray)))
		printFixtureVerification(os.Stdout, result.Verification)
		return nil
	},
}

// otherTierRemoveHint names the remove command of each tier but own, with this
// identifier. Each remove command resolves its own tier only, so the identifier of
// another tier arrives as a missing fix and the bare not-found answer names no
// other place to look. Checks are archived and removed per repository, so the
// check line carries no scope.
func otherTierRemoveHint(own tier.Kind, identifier, scope string) string {
	hintScope := ""
	if scope == claude.GlobalScope {
		hintScope = scope
	}
	lines := []string{fmt.Sprintf("%s takes a %s. Each other tier has its own remove command:",
		status.RemoveCommandName(string(own)), status.ArtifactNoun(string(own)))}
	for _, t := range []tier.Kind{tier.Guard, tier.Instruction, tier.Review, tier.Check} {
		if t == own {
			continue
		}
		lineScope := hintScope
		if t == tier.Check {
			lineScope = ""
		}
		lines = append(lines, "  "+status.RemoveCommand(string(t), identifier, lineScope))
	}
	return strings.Join(lines, "\n")
}

func init() {
	guardCmd.AddCommand(removeCmd)
	removeCmd.Flags().Bool("force", false, "Skip confirmation prompt")
	removeCmd.Flags().String("reason", "", "Why the hook is removed; the archive entry keeps it")
	rootCmd.AddCommand(topLevelAlias(removeCmd))
}
