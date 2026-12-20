package claude

import (
	"encoding/json"
	"strings"
)

// transcriptCWD decodes the `"cwd":"..."` fragment grep found in a
// transcript. Anything it cannot decode as a JSON string yields "": the
// working directory is only a label and a git lookup key, and a session
// without one is still listed.
func transcriptCWD(fragment string) string {
	value, ok := strings.CutPrefix(fragment, `"cwd":`)
	if !ok {
		return ""
	}
	var cwd string
	if err := json.Unmarshal([]byte(value), &cwd); err != nil {
		return ""
	}
	return cwd
}

func firstNonZero(values ...int64) int64 {
	for _, v := range values {
		if v > 0 {
			return v
		}
	}
	return 0
}
