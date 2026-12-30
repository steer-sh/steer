// Package policy declares how Steer treats each guard it ships in its binary: how
// a message names it, the command that turns it off, whether a user can sleep it
// and whether its blocks enter the firing audit. It imports nothing, so the
// master generator, the CLI and the readers all look a guard up by its id.
package policy

import "sync"

// Policy is one built-in guard's treatment.
type Policy struct {
	// HookName is the guard's id in the store.
	HookName string
	// Label names the guard in prose, as in "Steer's <Label>" or "<Label> cannot be
	// installed".
	Label string
	// OffCommand is the command the user runs to turn the guard off. It starts with
	// "steer ", which a block footer replaces with the executable it names.
	OffCommand string
	// Sleepable reports whether the user can sleep the guard for a session.
	Sleepable bool
	// Audited reports whether the guard's block rows enter the firing audit queue.
	Audited bool
}

// SelfProtection is the guard that keeps an agent off Steer's own files and
// settings. It never sleeps, and its blocks are audited.
var SelfProtection = Policy{
	HookName:   "steer-self-protection",
	Label:      "self-protection",
	OffCommand: "steer config set protection.self off",
	Audited:    true,
}

// BeforePR is the guard that holds an agent's gh pr create until a branch review
// covers HEAD. The user can sleep it, and its blocks stay out of the firing audit:
// each one is the gate working as configured.
var BeforePR = Policy{
	HookName:   "steer-before-pr-review",
	Label:      "before-PR review gate",
	OffCommand: "steer config set branch_reviewer.before_pr off",
	Sleepable:  true,
}

var (
	mu       sync.RWMutex
	builtins = []Policy{SelfProtection, BeforePR}
)

// Of returns the policy of the built-in guard with that id, and whether there is one.
func Of(hookName string) (Policy, bool) {
	mu.RLock()
	defer mu.RUnlock()
	for _, p := range builtins {
		if p.HookName == hookName {
			return p, true
		}
	}
	return Policy{}, false
}

// All returns every built-in guard's policy, in declaration order.
func All() []Policy {
	mu.RLock()
	defer mu.RUnlock()
	return append([]Policy(nil), builtins...)
}

// Unaudited reports whether the guard with that id is one Steer ships whose blocks
// stay out of the firing audit.
func Unaudited(hookName string) bool {
	p, ok := Of(hookName)
	return ok && !p.Audited
}

// Add declares one more built-in guard until the returned function runs. Tests use
// it to stand up a guard this binary does not ship.
func Add(p Policy) (remove func()) {
	mu.Lock()
	builtins = append(builtins, p)
	mu.Unlock()
	return func() {
		mu.Lock()
		defer mu.Unlock()
		for i := len(builtins) - 1; i >= 0; i-- {
			if builtins[i].HookName == p.HookName {
				builtins = append(builtins[:i:i], builtins[i+1:]...)
				return
			}
		}
	}
}
