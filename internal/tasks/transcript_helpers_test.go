package tasks

import (
	"strconv"
	"strings"
)

// summarySessionID is a well-formed session ID shared by the cross-agent
// summary pipeline tests.
const summarySessionID = "0f0e0d0c-0b0a-4908-8706-050403020100"

func transcriptOutput(size int, body string) []byte {
	return []byte("::panemux-transcript v1 " + strconv.Itoa(size) + "\n" + body + "\n::end\n")
}

func lines(ls ...string) []byte {
	return []byte(strings.Join(ls, "\n") + "\n")
}

func userLine(text string) string {
	return `{"type":"user","message":{"role":"user","content":` + strconv.Quote(text) + `}}`
}

func assistantLine(text string) string {
	return `{"type":"assistant","message":{"role":"assistant","content":[{"type":"thinking","thinking":"hidden"},` +
		`{"type":"text","text":` + strconv.Quote(text) + `},` +
		`{"type":"tool_use","name":"Bash","input":{"command":"cat .env"}}]}}`
}
