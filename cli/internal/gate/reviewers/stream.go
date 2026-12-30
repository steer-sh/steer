package reviewers

import (
	"encoding/json"
	"strings"
)

// scanEvents decodes each line of a CLI's JSON Lines output as an E and passes each
// one that kind names a type for to visit, in order. parsed is false when no line is
// such an event.
func scanEvents[E any](stdout string, kind func(*E) string, visit func(*E)) (parsed bool) {
	for _, line := range strings.Split(stdout, "\n") {
		var event E
		if json.Unmarshal([]byte(strings.TrimSpace(line)), &event) != nil || kind(&event) == "" {
			continue
		}
		parsed = true
		visit(&event)
	}
	return parsed
}
