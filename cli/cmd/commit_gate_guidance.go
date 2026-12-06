package cmd

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/spf13/cobra"
	"github.com/steer-sh/steer-cli/internal/claude"
	"github.com/steer-sh/steer-cli/internal/codex"
	"github.com/steer-sh/steer-cli/internal/copilot"
	"github.com/steer-sh/steer-cli/internal/gate/cc"
	"github.com/steer-sh/steer-cli/internal/harness"
)

// commitGuidance returns the commit-shape guidance for a Claude Code, Codex or
// Copilot CLI session whose commit gate is armed at either scope, and "" anywhere else.
func commitGuidance() string {
	if harness.Detect() == harness.Codex {
		if codex.CommitGateArming(harness.GlobalScope, ".").Registered || codex.CommitGateArming(harness.ProjectScope, ".").Registered {
			return strings.Replace(cc.CommitShapeGuidance, "git commit -F -", "git -C /absolute/path/to/repository commit -F -", 1) + "\nIn Codex, replace the example repository path with the absolute path of the repository you are committing. Always use git -C: nested tool payloads can omit the shell working directory."
		}
		return ""
	}
	switch harness.Detect() {
	case harness.ClaudeCode:
		if claude.CommitGateHookArmed(claude.GlobalScope).Registered ||
			claude.CommitGateHookArmed(claude.ProjectScope).Registered {
			return cc.CommitShapeGuidance
		}
	case harness.Copilot:
		// Copilot runs its own global gate file and Claude Code's project gate,
		// and reads no Claude Code global setting.
		if copilot.CommitGateArming(harness.GlobalScope).Effective() ||
			claude.CommitGateHookArmed(claude.ProjectScope).Registered {
			return cc.CommitShapeGuidance
		}
	}
	return ""
}

// hookContextReply is a SessionStart or SubagentStart reply: operator lines go to
// systemMessage and the model's context, guidance to the context alone. Copilot CLI
// reads the context only from a top-level additionalContext, which Claude Code's
// hook output does not carry. ok is false when there is nothing to say.
func hookContextReply(event string, lines []string, guidance string) (out []byte, ok bool) {
	system := strings.Join(lines, "\n")
	context := system
	if guidance != "" {
		if context != "" {
			context += "\n\n"
		}
		context += guidance
	}
	if context == "" {
		return nil, false
	}
	reply := sessionStartOutput{
		SystemMessage: system,
		HookSpecificOutput: sessionStartHookOutput{
			HookEventName:     event,
			AdditionalContext: context,
		},
	}
	if harness.Detect() == harness.Copilot {
		reply.AdditionalContext = context
	}
	out, err := json.Marshal(reply)
	return out, err == nil
}

var commitGateSubagentStartCmd = &cobra.Command{
	Use:    "subagent-start",
	Hidden: true,
	Short:  "SubagentStart hook: give a subagent the commit form the gate accepts",
	Long: `subagent-start is the plugin's SubagentStart entry point. In a Claude Code, Codex or Copilot CLI
session whose commit gate is armed it adds the commit-shape guidance to the
subagent's context, which does not inherit the session's SessionStart context.
Anywhere else it prints nothing. It always exits 0.`,
	RunE: func(cmd *cobra.Command, args []string) error {
		if out, ok := hookContextReply("SubagentStart", nil, commitGuidance()); ok {
			fmt.Println(string(out))
		}
		return nil
	},
}
