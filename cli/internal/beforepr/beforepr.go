// Package beforepr owns the before-PR review gate: a guard Steer installs in the
// global store while branch_reviewer.before_pr is on, which denies an agent's gh pr
// create until steer review covered reports that HEAD needs no branch review.
//
// Its guard passes a call that may open a pull request to steer review before-pr,
// which reads it with shellsyntax and answers through Decide. It fails open: any
// failure to read the call or the answer allows it.
package beforepr

import (
	_ "embed"

	"github.com/steer-sh/steer-cli/internal/builtinguard"
	"github.com/steer-sh/steer-cli/internal/builtinguard/policy"
)

//go:embed guard.py
var guardSource []byte

const (
	// Rule is the line the guard adds to each harness's Steer Rules section.
	Rule = "never open a pull request before a branch review covers HEAD | run the steer-review skill, then gh pr create again"
	// HookVersion labels the guard's revision in the manifest.
	HookVersion = "before-pr-review-v1"
)

// Guard is the before-PR review gate's lifecycle in the global store; its id is
// policy.BeforePR's.
var Guard = builtinguard.Guard{
	Policy:      policy.BeforePR,
	Rule:        Rule,
	HookVersion: HookVersion,
	Content:     guardSource,
	OffReason:   "the before-PR review gate was turned off",
}
