// Package settings owns the editable surface of ~/.steer/config.json: the one key
// table and the reviewer it resolves.
// The CLI's `steer config` reads the whole table and the dashboard's Reviewer panel
// reads its reviewer part, so a reviewer key can never exist in one editor only.
// The protection key is the CLI's alone: writing it also installs or removes a guard.
package settings

import (
	"fmt"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/steer-sh/steer-cli/internal/apikey"
	"github.com/steer-sh/steer-cli/internal/config"
	"github.com/steer-sh/steer-cli/internal/gate"
	"github.com/steer-sh/steer-cli/internal/gate/reviewers"
)

// ReviewerFlags are the flags that name the reviewer on a command line. A flag
// outranks ~/.steer/config.json, so one baked into a registration pins the reviewer
// that install named: every `steer config set` and every dashboard edit then changes
// nothing while `status` reports the new value. A registration carries none of them.
var ReviewerFlags = []string{"--provider", "--model", "--effort", "--runs"}

// The kinds of editor a key takes. Choice offers a closed set, Number takes a
// whole number in its own unit, and Text takes anything.
const (
	KindChoice = "choice"
	KindNumber = "number"
	KindText   = "text"
)

// Field is one editable key of ~/.steer/config.json. Get and Set read and write the
// stored value; Effective reads what the resolved configuration would actually use,
// which is not the same value whenever an environment variable outranks the file.
type Field struct {
	Name string
	// Label is the key's name in the reader's words, and Help is one sentence
	// saying what it does and what changing it costs.
	Label string
	Help  string
	// Kind is the editor this key takes; Unit names what a Number counts.
	Kind string
	Unit string
	// DefaultLabel is what an unset key means, in the reader's words.
	DefaultLabel string
	// Env is the environment variable that outranks this key, empty when none does.
	Env string
	// Numeric marks a key whose environment override counts only when it parses
	// above zero, the same test gate.WithEnv applies.
	Numeric bool
	// Identity marks a key the ledger stamps as part of the reviewer instrument.
	Identity bool
	Usage    string
	Get      func(config.Config) string
	Set      func(*config.Config, string) error
	// Effective renders the value the commit gate would run with. A key the gate
	// does not read leaves it nil and sets FileEffective instead.
	Effective func(gate.Config) string
	// FileEffective renders the value in force from the settings file alone.
	FileEffective func(config.Config) string
	// Inherits names the key whose value is in force while this one is unset, or
	// returns "" when none is; nil for a key that inherits nothing.
	Inherits func(config.Config) string
	// Dropped reports that a higher layer discards this key's stored value, so the
	// file does not supply what is in force; nil for a key no layer discards.
	Dropped func(config.Config) bool
	// Display renders that same value for a person: a name rather than an id, and
	// a duration rather than a count of seconds.
	Display func(gate.Config) string
	// Choices lists a KindChoice key's values, taken from the definition that owns
	// the set rather than from a copy of it.
	Choices func() []Choice
	// Suggestions are values that assist entry without limiting it. A key with
	// suggestions still accepts anything: a CLI can add a level before Steer knows
	// about it, and a list Steer refuses on would reject it on release day.
	Suggestions func(gate.Config) []string
}

// Choice is one value a KindChoice key offers: the value stored, and its name.
type Choice struct {
	Value string
	Label string
}

// Fields is the whole editable surface, in the order an editor lists it.
var Fields = append(append(append(append([]Field{}, ReviewerFields...), BranchReviewerFields...),
	BeforePRFields...), ProtectionField)

// providerChoices lists every reviewer provider a provider key offers.
func providerChoices() []Choice {
	out := []Choice{}
	for _, p := range reviewers.Providers() {
		out = append(out, Choice{Value: p.ID, Label: p.Label})
	}
	return out
}

// setProvider stores a provider name, or nothing for the default, and lists names
// when it refuses one no provider spells. The provider set
// is closed, so a typo is a write-time error rather than a review that fails open on
// every run. reviewers.FindProvider is the one reader of a name, so this can never
// accept a spelling the gate rejects. Whether the provider's other settings are
// complete is not asked here: a provider is named before its URL is.
func setProvider(dst *string, v string, names []string) error {
	if v != "" {
		if _, ok := reviewers.FindProvider(v); !ok {
			return fmt.Errorf("unknown reviewer provider %q: expected %s",
				v, strings.Join(names, ", "))
		}
	}
	*dst = v
	return nil
}

// ProtectionField turns Steer's self-protection guard off or back on.
var ProtectionField = Field{
	Name:  "protection.self",
	Label: "Self-protection",
	Help: "Whether Steer blocks an agent from changing Steer's own hooks, settings and " +
		"registrations. Turning it off removes the guard.",
	Kind:         KindChoice,
	DefaultLabel: "on",
	Choices:      onOffChoices,
	Usage:        "Self-protection (on|off); unset means on",
	Get:          func(c config.Config) string { return c.Protection.Self },
	Set: func(c *config.Config, v string) error {
		return setOnOff(&c.Protection.Self, "protection.self", v)
	},
	FileEffective: protectionInForce,
}

func onOffChoices() []Choice {
	return []Choice{{Value: "on", Label: "On"}, {Value: "off", Label: "Off"}}
}

// setOnOff stores on, off, or nothing for the default in dst; any other value is a
// typo, which is refused rather than read as either.
func setOnOff(dst *string, name, v string) error {
	if v != "" && v != "on" && v != "off" {
		return fmt.Errorf("%s takes on or off", name)
	}
	*dst = v
	return nil
}

// protectionInForce is the self-protection value in force: off only when the file says so.
func protectionInForce(c config.Config) string {
	if c.Protection.Self == "off" {
		return "off"
	}
	return "on"
}

// ReviewerFields are the keys of the reviewer the commit gate runs, the ones the
// dashboard's Reviewer panel edits.
var ReviewerFields = []Field{
	{
		Name: "reviewer.provider", Identity: true,
		Label:        "Reviewer",
		Help:         "The CLI or API Steer runs to review a change before it commits.",
		Kind:         KindChoice,
		DefaultLabel: reviewers.ProviderLabel(""),
		Choices:      providerChoices,
		Display:      func(c gate.Config) string { return reviewers.ProviderLabel(c.ReviewerProvider) },
		Usage:        "Reviewer (" + strings.Join(reviewers.ProviderNames(), "|") + "); unset means claude-code",
		Get:          func(c config.Config) string { return c.Reviewer.Provider },
		Set: func(c *config.Config, v string) error {
			return setProvider(&c.Reviewer.Provider, v, reviewers.ProviderNames())
		},
		Effective: func(c gate.Config) string { return c.ReviewerProvider },
	},
	{
		Name: "reviewer.model", Env: "COMMIT_GATE_MODEL", Identity: true,
		Label:        "Model",
		Help:         "Which model the reviewer uses. Steer keeps no model list, so type any name the CLI or API accepts.",
		Kind:         KindText,
		DefaultLabel: "Steer default",
		Usage:        "Reviewer model; unset means Steer's default for the provider",
		Get:          func(c config.Config) string { return c.Reviewer.Model },
		Set: func(c *config.Config, v string) error {
			// No model list. A list becomes a gate that refuses the new model on the
			// day it ships.
			c.Reviewer.Model = v
			return nil
		},
		Effective: func(c gate.Config) string { return c.ReviewerModel },
	},
	{
		Name: "reviewer.effort", Env: "COMMIT_GATE_EFFORT", Identity: true,
		Label: "Reasoning effort",
		Help: "How hard the reviewer thinks. Any value is passed through, so a level " +
			"the CLI added after this Steer shipped still works.",
		Kind:         KindText,
		DefaultLabel: "Steer or provider default",
		Suggestions: func(c gate.Config) []string {
			p, ok := reviewers.FindProvider(c.ReviewerProvider)
			if !ok {
				return nil
			}
			return p.Efforts
		},
		Usage: "Reviewer reasoning effort; unset means Steer's default when the model is Steer's default too, else the provider's own",
		Get:   func(c config.Config) string { return c.Reviewer.Effort },
		Set: func(c *config.Config, v string) error {
			c.Reviewer.Effort = v
			return nil
		},
		Effective: func(c gate.Config) string {
			if c.ReviewerEffort == "" {
				return "(the provider's own)"
			}
			return c.ReviewerEffort
		},
		Display: func(c gate.Config) string {
			if c.ReviewerEffort == "" {
				return "Provider default"
			}
			return c.ReviewerEffort
		},
	},
	{
		Name: "reviewer.api.base_url", Identity: true,
		Label: "API base URL",
		Help: "Where the " + reviewers.APIProviderID + " reviewer sends each review, up to " +
			"but not including /chat/completions. The diff goes to this server. Plain http is " +
			"accepted only for this machine, a private network or a tailnet.",
		Kind:         KindText,
		DefaultLabel: "not set",
		Usage:        "Base URL of an OpenAI-compatible endpoint, for reviewer.provider " + reviewers.APIProviderID,
		Get:          func(c config.Config) string { return c.Reviewer.API.BaseURL },
		Set: func(c *config.Config, v string) error {
			if v != "" {
				if err := reviewers.CheckBaseURL(v); err != nil {
					return err
				}
			}
			c.Reviewer.API.BaseURL = v
			return nil
		},
		Effective: func(c gate.Config) string { return c.ReviewerAPIBaseURL },
	},
	{
		Name:  "reviewer.api.key_env",
		Label: "API key variable",
		Help: "The environment variable that holds the API key. Steer stores the name, " +
			"never the key; with none set it reads the key file " + apikey.SetCommand + " writes.",
		Kind:         KindText,
		DefaultLabel: "not set",
		Usage:        "Name of the environment variable holding the API key (not the key)",
		Get:          func(c config.Config) string { return c.Reviewer.API.KeyEnv },
		Set: func(c *config.Config, v string) error {
			if v != "" && !envNameRe.MatchString(v) {
				// A key pasted here would land in a file every user can read, so
				// the value is refused rather than stored.
				return fmt.Errorf("reviewer.api.key_env takes a variable name in capitals, such as OPENROUTER_API_KEY, "+
					"not the key itself; to store the key run %s", apikey.SetCommand)
			}
			c.Reviewer.API.KeyEnv = v
			return nil
		},
		Effective: func(c gate.Config) string { return c.ReviewerAPIKeyEnv },
	},
	{
		Name: "reviewer.api.tools", Identity: true,
		Label: "API file tools",
		Help: "Whether the " + reviewers.APIProviderID + " reviewer may read files of the commit " +
			"beyond the diff. Each file read is sent to the endpoint and adds a turn.",
		Kind:         KindChoice,
		DefaultLabel: "off",
		Choices: func() []Choice {
			labels := map[string]string{"off": "Off", "auto": "Auto (fall back without tools)",
				"required": "Required (fail without tools)"}
			out := []Choice{}
			for _, m := range reviewers.ToolModes {
				out = append(out, Choice{Value: m, Label: labels[m]})
			}
			return out
		},
		Usage: "File tools for reviewer.provider " + reviewers.APIProviderID + " (" +
			strings.Join(reviewers.ToolModes, "|") + "); unset means off",
		Get: func(c config.Config) string { return c.Reviewer.API.Tools },
		Set: func(c *config.Config, v string) error {
			if v != "" && !slices.Contains(reviewers.ToolModes, v) {
				return fmt.Errorf("reviewer.api.tools takes %s", strings.Join(reviewers.ToolModes, ", "))
			}
			c.Reviewer.API.Tools = v
			return nil
		},
		Effective: func(c gate.Config) string {
			if c.ReviewerAPITools == "" {
				return "off"
			}
			return c.ReviewerAPITools
		},
	},
	{
		Name: "reviewer.runs", Env: "COMMIT_GATE_RUNS", Numeric: true, Identity: true,
		Label: "Review runs",
		Help: "How many reviewers read each change. Steer runs them all, so raising " +
			"this raises the work and the cost of every review.",
		Kind:  KindNumber,
		Unit:  "run",
		Usage: "Reviewers in the panel",
		Get:   func(c config.Config) string { return IntValue(c.Reviewer.Runs) },
		Set: func(c *config.Config, v string) error {
			n, err := positiveInt(v)
			if err != nil {
				return err
			}
			c.Reviewer.Runs = n
			return nil
		},
		Effective: func(c gate.Config) string { return strconv.Itoa(c.ReviewerRuns) },
	},
	{
		Name: "reviewer.rounds", Env: "COMMIT_GATE_MAX_FIRINGS", Numeric: true,
		Label: "Blocking rounds",
		Help: "How many reviews in a row may block one commit. After the last " +
			"one the commit lands, and the fixes are reviewed again only where " +
			"reviewer.final_review is on. A lower number commits sooner and leaves " +
			"more fixes unchecked.",
		Kind:  KindNumber,
		Unit:  "round",
		Usage: fmt.Sprintf("Reviews that may block one commit, 1 to %d", gate.MaxFiringsLimit),
		Get:   func(c config.Config) string { return IntValue(c.Reviewer.Rounds) },
		Set: func(c *config.Config, v string) error {
			n, err := positiveInt(v)
			if err != nil || n > gate.MaxFiringsLimit || (v != "" && n < 1) {
				return fmt.Errorf("reviewer.rounds takes a whole number from 1 to %d, got %q",
					gate.MaxFiringsLimit, v)
			}
			c.Reviewer.Rounds = n
			return nil
		},
		Effective: func(c gate.Config) string { return strconv.Itoa(c.MaxFirings) },
	},
	{
		Name: "reviewer.final_review", Env: "COMMIT_GATE_FINAL_REVIEW",
		Label: "Final review after the limit",
		Help: "Whether the fixes made after the last blocking round get one more " +
			"review, which reports without blocking. It is the most thorough choice " +
			"and costs one more review; its findings can lead to follow-up commits.",
		Kind:         KindChoice,
		DefaultLabel: "off",
		Choices:      onOffChoices,
		Usage:        "Review once more after the last blocking round (on|off); unset means off",
		Get:          func(c config.Config) string { return c.Reviewer.FinalReview },
		Set: func(c *config.Config, v string) error {
			return setOnOff(&c.Reviewer.FinalReview, "reviewer.final_review", v)
		},
		Effective: func(c gate.Config) string {
			if c.FinalReview {
				return "on"
			}
			return "off"
		},
	},
	{
		Name: "reviewer.final_say", Env: "COMMIT_GATE_FINAL_SAY",
		Label: "Who decides on a disagreement",
		Help: "Who decides when your coding agent and the reviewer disagree about a " +
			"finding. Choose author when the agent is the stronger model. Choose reviewer " +
			"when the reviewer is: the agent must then fix each finding, or refuse it once " +
			"with evidence for the reviewer to rule on. The reviewer then also receives " +
			"your prompts from the session.",
		Kind:         KindChoice,
		DefaultLabel: "author",
		Usage:        "author or reviewer",
		Choices: func() []Choice {
			return []Choice{
				{Value: gate.FinalSayAuthor, Label: "Author: your coding agent rules on each finding"},
				{Value: gate.FinalSayReviewer, Label: "Reviewer: a finding is fixed or withdrawn"},
			}
		},
		Get: func(c config.Config) string { return c.Reviewer.FinalSay },
		Set: func(c *config.Config, v string) error {
			if v != "" && !gate.ValidFinalSay(v) {
				return fmt.Errorf("reviewer.final_say takes author or reviewer, got %q", v)
			}
			c.Reviewer.FinalSay = v
			return nil
		},
		Effective: func(c gate.Config) string { return c.FinalSay },
	},
	{
		Name: "reviewer.timeout", Env: "COMMIT_GATE_TIMEOUT", Numeric: true,
		Label: "Timeout per run",
		Help: "How long one reviewer may take. Your coding agent keeps its own, " +
			"larger clock, which only a fresh install updates.",
		Kind:  KindNumber,
		Unit:  "second",
		Usage: "Per-reviewer wall clock, in seconds",
		Get:   func(c config.Config) string { return IntValue(c.Reviewer.Timeout) },
		Set: func(c *config.Config, v string) error {
			n, err := positiveInt(v)
			if err != nil {
				return err
			}
			c.Reviewer.Timeout = n
			return nil
		},
		Effective: func(c gate.Config) string {
			return strconv.Itoa(int(c.ReviewTimeout.Seconds()))
		},
		Display: func(c gate.Config) string {
			return Duration(int(c.ReviewTimeout.Seconds()))
		},
	},
}

// Duration renders a count of seconds the way a person reads a wall clock.
func Duration(seconds int) string {
	switch {
	case seconds <= 0:
		return "no limit"
	case seconds < 60:
		return fmt.Sprintf("%d %s", seconds, plural("second", seconds))
	case seconds%60 == 0:
		mins := seconds / 60
		return fmt.Sprintf("%d %s", mins, plural("minute", mins))
	}
	return fmt.Sprintf("%d minutes %d seconds", seconds/60, seconds%60)
}

// LabelOf is a key's name in the reader's words, falling back on the stored key
// so an editor can never render a blank row.
func LabelOf(f Field) string {
	if f.Label != "" {
		return f.Label
	}
	return f.Name
}

// EffectiveValue renders the value in force, from the resolved gate configuration
// or, for a key the gate does not read, from the settings file.
func EffectiveValue(f Field, cfg gate.Config, file config.Config) string {
	if f.Effective == nil {
		return f.FileEffective(file)
	}
	return f.Effective(cfg)
}

// DisplayValue is the value in force, in the reader's words.
func DisplayValue(f Field, cfg gate.Config, file config.Config) string {
	if f.Display != nil {
		return f.Display(cfg)
	}
	value := EffectiveValue(f, cfg, file)
	if value == "" && f.DefaultLabel != "" {
		return f.DefaultLabel
	}
	return value
}

// StoredValue is what the file itself holds, which an override may not be in
// force. It is the empty string when the key is unset.
func StoredValue(f Field, file config.Config) string { return f.Get(file) }

func plural(word string, n int) string {
	if n == 1 {
		return word
	}
	return word + "s"
}

// envNameRe is a conventional environment variable name: capitals, digits and
// underscores. Most keys mix cases, so a pasted key fails it.
var envNameRe = regexp.MustCompile(`^[A-Z_][A-Z0-9_]{0,63}$`)

// Find names the key, refusing an unknown one by listing the surface.
func Find(name string) (Field, error) {
	for _, f := range Fields {
		if f.Name == name {
			return f, nil
		}
	}
	// A person who guesses a key setting has the key on the command line already;
	// the error names the command that keeps it out of shell history next time.
	if strings.HasPrefix(name, "reviewer.api.key") || name == "reviewer.key" || name == "reviewer.api_key" {
		return Field{}, fmt.Errorf("unknown setting %q: Steer never stores the API key in config.json; "+
			"run %s in your own terminal, or set reviewer.api.key_env to the name of a variable that holds it",
			name, apikey.SetCommand)
	}
	return Field{}, fmt.Errorf("unknown setting %q: expected one of %s",
		name, strings.Join(Names(), ", "))
}

// Names lists every key.
func Names() []string {
	names := make([]string, 0, len(Fields))
	for _, f := range Fields {
		names = append(names, f.Name)
	}
	return names
}

// NameWidth is the length of the longest key, the width a column of keys pads to.
func NameWidth() int {
	width := 0
	for _, f := range Fields {
		width = max(width, len(f.Name))
	}
	return width
}

// KeyHelp renders the key documentation an editor's help prints.
func KeyHelp() string {
	var b strings.Builder
	width := NameWidth()
	for _, f := range Fields {
		fmt.Fprintf(&b, "  %-*s %s\n", width, f.Name, f.Usage)
	}
	return strings.TrimRight(b.String(), "\n")
}

// IntValue renders a stored integer, and an unset one as the empty string: zero is
// how the file spells "no override", not a value.
func IntValue(n int) string {
	if n <= 0 {
		return ""
	}
	return strconv.Itoa(n)
}

// positiveInt parses a stored integer. An empty value clears the key, which is why 0
// is accepted where a negative number is not.
func positiveInt(v string) (int, error) {
	if v == "" {
		return 0, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("expected a whole number of seconds or runs, got %q", v)
	}
	return n, nil
}

// Source names which layer of the precedence chain supplies the effective value.
func Source(f Field, file config.Config) string {
	if f.Env != "" {
		v := strings.TrimSpace(os.Getenv(f.Env))
		if v != "" && (!f.Numeric || positiveEnv(v)) {
			return "env " + f.Env
		}
	}
	if f.Get(file) != "" && (f.Dropped == nil || !f.Dropped(file)) {
		return "config"
	}
	if f.Inherits != nil {
		for _, parent := range ReviewerFields {
			if name := f.Inherits(file); name != "" && parent.Name == name {
				return parent.Name + " (" + Source(parent, file) + ")"
			}
		}
	}
	return "default"
}

func positiveEnv(v string) bool {
	n, err := strconv.Atoi(v)
	return err == nil && n > 0
}

// StoredLabel names a written value, and an empty one as the default it returns to.
func StoredLabel(value string) string {
	if value == "" {
		return "unset (the shipped default)"
	}
	return value
}

// BuildReviewer resolves the configured provider, warning through warn when the
// effort is one the provider does not document. The value passes through either way.
func BuildReviewer(cfg gate.Config, warn func(string)) (gate.Reviewer, error) {
	if warning := reviewers.EffortWarning(cfg.ReviewerProvider, cfg.ReviewerEffort); warning != "" && warn != nil {
		warn(warning)
	}
	return reviewers.Resolve(cfg.ReviewerProvider, ReviewerOptions(cfg))
}

// ReviewerOptions is the part of a configuration a provider builds its reviewer from.
func ReviewerOptions(cfg gate.Config) reviewers.Options {
	return reviewers.Options{
		Model:   cfg.ReviewerModelOverride,
		Effort:  cfg.ReviewerEffort,
		BaseURL: cfg.ReviewerAPIBaseURL,
		KeyEnv:  cfg.ReviewerAPIKeyEnv,
		Tools:   cfg.ReviewerAPITools,

		ToolCalls: cfg.ReviewerToolCalls,
		ToolTurns: cfg.ReviewerToolTurns,
	}
}

// ReviewerProbe reads whether the configured reviewer can run, given the error its
// resolution returned. An unresolvable provider is reported as missing with no
// executable: it names no CLI, so no review can run, and the repair is the setting
// rather than an install. An API provider's probe reads its own configuration, which
// names the setting to repair.
func ReviewerProbe(cfg gate.Config, err error) reviewers.Probe {
	if p, ok := reviewers.FindProvider(cfg.ReviewerProvider); ok && p.API {
		return reviewers.ProbeConfig(cfg.ReviewerProvider, ReviewerOptions(cfg))
	}
	if err != nil {
		return reviewers.Probe{Provider: cfg.ReviewerProvider, State: reviewers.ProbeMissing}
	}
	return reviewers.ProbeProvider(cfg.ReviewerProvider)
}

// Resolve returns the configuration with ReviewerModel and ReviewerEffort naming what
// would ACTUALLY run, beside the reviewer it resolved. An unresolvable provider yields
// the error, no reviewer, and the operator's own configured model where that label
// would have gone.
func Resolve(cfg gate.Config, warn func(string)) (gate.Config, gate.Reviewer, error) {
	reviewer, err := BuildReviewer(cfg, warn)
	if err != nil {
		if model := strings.TrimSpace(cfg.ReviewerModelOverride); model != "" {
			cfg.ReviewerModel = model
		}
		return cfg, nil, err
	}
	cfg.ReviewerModel = reviewer.ModelLabel()
	cfg.ReviewerEffort = gate.EffortOf(reviewer, cfg.ReviewerEffort)
	cfg.ReviewerEndpoint = gate.EndpointOf(reviewer)
	return cfg, reviewer, nil
}

// Preview resolves the configuration an unwritten settings edit would run under, over
// the one precedence chain rather than a copy of it.
func Preview(next config.Config, warn func(string)) (gate.Config, error) {
	cfg, _, err := Resolve(gate.WithEnv(gate.WithFile(gate.Defaults(), next)), warn)
	return cfg, err
}
