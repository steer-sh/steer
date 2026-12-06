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
