package webgather

import (
	"strings"
	"time"
)

// ParsePublishedAt parses dates declared by feeds or source-page metadata.
// The zero value indicates missing or invalid publisher metadata.
func ParsePublishedAt(value string) time.Time {
	value = strings.TrimSpace(value)
	for _, layout := range []string{time.RFC1123Z, time.RFC1123, time.RFC3339, time.DateOnly} {
		if parsed, err := time.Parse(layout, value); err == nil {
			return parsed.UTC()
		}
	}
	return time.Time{}
}
