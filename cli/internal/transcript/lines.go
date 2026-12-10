package transcript

import (
	"bufio"
	"fmt"
	"io"
	"os"
)

// EachLine hands each line of the JSONL transcript at path to fn, in file order,
// until the file ends or fn returns false. A final line without a newline is
// handed over too. The error names the transcript, for a reader to report as is.
func EachLine(path string, fn func(line []byte) bool) error {
	file, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("failed to read the transcript %s: %w", path, err)
	}
	defer file.Close()
	reader := bufio.NewReaderSize(file, 256*1024)
	for {
		line, readErr := reader.ReadBytes('\n')
		if len(line) > 0 && !fn(line) {
			return nil
		}
		if readErr == io.EOF {
			return nil
		}
		if readErr != nil {
			return fmt.Errorf("failed to read the transcript %s: %w", path, readErr)
		}
	}
}

// StreamLines hands each line of the transcript at path to step, in file order,
// adding the line's bytes, newline included, to counts.Bytes before the step
// reads it. It stops at the first error step returns and returns that error as
// is; a read error is EachLine's. Every line reaches step, a blank one too, so
// what an entry or a skip is stays the adapter's own decision.
func StreamLines(path string, counts *Counts, step func(line []byte) error) error {
	var stepErr error
	err := EachLine(path, func(line []byte) bool {
		counts.Bytes += int64(len(line))
		stepErr = step(line)
		return stepErr == nil
	})
	if err != nil {
		return err
	}
	return stepErr
}
