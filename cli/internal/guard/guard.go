// Package guard holds the master-hook runtime: the Python that normalizes a
// harness payload into per-file virtual edits, runs every installed guard over
// each, and answers in the harness's native deny contract.
//
// The runtime is spliced into the generated master hook rather than shipped as
// its own file, because a guard installation is one self-contained script.
package guard

import (
	_ "embed"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/steer-sh/steer-cli/internal/shellword"
)

// HarnessFlag is the master hook's argument naming the harness it answers to.
// Claude Code is the default, so a Claude registration carries no flag and every
// settings.json written before this runtime existed keeps working.
const HarnessFlag = "--harness"

// Invocation is the shell command that runs the master at path for harness. A
// harness runs it through a shell, so the path must be one shell word or the
// guard silently never runs.
func Invocation(path, harness string) (string, error) {
	path = filepath.ToSlash(path)
	if err := shellword.Encodable(path); err != nil {
		return "", fmt.Errorf("cannot register the guard master: %w", err)
	}
	return fmt.Sprintf("python3 %s %s %s", shellword.Quote(path), HarnessFlag, harness), nil
}

//go:embed runtime.py
var runtimeSource string

// RuntimeSource is the Python the generated master embeds. It declares no
// imports: ast, datetime, hashlib, io, json, os, shlex, stat and sys come from
// the master's import block.
func RuntimeSource() string {
	return strings.TrimRight(runtimeSource, "\n") + "\n"
}

// RequiredImports are the modules RuntimeSource assumes are already imported.
func RequiredImports() []string {
	return []string{"import ast", "import datetime", "import hashlib", "import io", "import json", "import os", "import shlex", "import stat", "import sys"}
}
