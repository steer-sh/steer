package transcript

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// TestStreamLinesCountsEachLineAndStopsAtTheStepError checks that every line,
// blank and unterminated ones included, reaches the step with its bytes counted,
// and that a step's error ends the read and comes back unchanged.
func TestStreamLinesCountsEachLineAndStopsAtTheStepError(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.jsonl")
	if err := os.WriteFile(path, []byte("{\"a\":1}\n\n{\"b\":2}\ntail"), 0o644); err != nil {
		t.Fatal(err)
	}

	var counts Counts
	var seen []string
	if err := StreamLines(path, &counts, func(line []byte) error {
		seen = append(seen, string(line))
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if want := []string{"{\"a\":1}\n", "\n", "{\"b\":2}\n", "tail"}; !reflect.DeepEqual(seen, want) {
		t.Errorf("lines = %q, want %q", seen, want)
	}
	if counts.Bytes != 21 {
		t.Errorf("Bytes = %d, want 21", counts.Bytes)
	}

	stop := errors.New("stop")
	counts, seen = Counts{}, nil
	err := StreamLines(path, &counts, func(line []byte) error {
		seen = append(seen, string(line))
		if len(seen) == 2 {
			return stop
		}
		return nil
	})
	if err != stop {
		t.Errorf("err = %v, want the step's error", err)
	}
	if len(seen) != 2 || counts.Bytes != 9 {
		t.Errorf("read %d lines and %d bytes, want 2 and 9", len(seen), counts.Bytes)
	}
}
