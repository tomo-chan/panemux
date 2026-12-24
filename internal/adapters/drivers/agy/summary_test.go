package agy

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"panemux/internal/cachedir"
	"panemux/internal/homedir"
	"panemux/internal/ports"
)

type Summary = ports.Summary
type SummarizeFunc = ports.SummarizeFunc

func agyTestTranscriptOutput(body string) []byte {
	return []byte("::panemux-transcript v1 " + strconv.Itoa(len(body)) + "\n" + body + "\n::end")
}

func agySummaryLine(entryType, content string, extra map[string]any) string {
	entry := map[string]any{"type": entryType, "status": "DONE", "created_at": "2026-12-24T01:02:03Z"}
	if content != "" {
		entry["content"] = content
	}
	for key, value := range extra {
		entry[key] = value
	}
	raw, err := json.Marshal(entry)
	if err != nil {
		panic(err)
	}
	return string(raw)
}

func TestAgySummarySource_ValidSessionID(t *testing.T) {
	source := Driver{}
	for _, id := range []string{agyConversationA, agyConversationB, strings.ToUpper(agyConversationC)} {
		assert.True(t, source.ValidSummarySessionID(id), id)
	}
	for _, id := range []string{
		"", "not-a-uuid", "bad id", "bad;id", "bad/id", ".hidden", "a'b", "$(x)", "a\nb",
		strings.Repeat("a", 36),
	} {
		assert.False(t, source.ValidSummarySessionID(id), id)
	}
}

func TestAgySummarySource_LogScriptValidationAndShape(t *testing.T) {
	source := Driver{}
	script, err := source.LogScript(agyConversationA, ports.LogVersion{})
	require.NoError(t, err)
	assert.Contains(t, script, "sid='"+agyConversationA+"'")
	assert.Contains(t, script, `log="$HOME/.gemini/antigravity-cli/brain/$sid/.system_generated/logs/transcript.jsonl"`)
	assert.Contains(t, script, "::panemux-transcript v1")
	assert.Contains(t, script, "head -c ")
	assert.Contains(t, script, "tail -c ")
	assert.NotContains(t, script, "{{")

	for _, id := range []string{"", "bad;id", "a'b", "a b", "../x", "$(x)", "a\nb"} {
		script, err := source.LogScript(id, ports.LogVersion{})
		assert.ErrorIs(t, err, ports.ErrInvalidSummary, id)
		assert.Empty(t, script)
	}
}

func TestRunLocal_AgySummaryLogScriptReadsOnlyTheNamedTranscript(t *testing.T) {
	home := t.TempDir()
	homedir.SetForTest(t, home)
	body := agySummaryLine("USER_INPUT", "the requested work", nil) + "\n" +
		agySummaryLine("PLANNER_RESPONSE", "the answer", nil) + "\n"
	writeAgyTranscript(t, home, agyConversationA, body)
	writeAgyTranscript(t, home, agyConversationB, agySummaryLine("USER_INPUT", "other secret", nil)+"\n")

	source := Driver{}
	script, err := source.LogScript(agyConversationA, ports.LogVersion{})
	require.NoError(t, err)
	out, err := runLocal(context.Background(), script)
	require.NoError(t, err)
	data, err := ports.ParseTranscriptOutput(out)
	require.NoError(t, err)
	assert.Equal(t, body, string(data.Head))
	assert.True(t, data.Whole)

	script, err = source.LogScript(agyConversationC, ports.LogVersion{})
	require.NoError(t, err)
	out, err = runLocal(context.Background(), script)
	require.NoError(t, err)
	_, err = ports.ParseTranscriptOutput(out)
	assert.ErrorIs(t, err, ports.ErrNoTranscript)
}

func TestRunLocal_AgySummaryLogScriptAcceptsALoginBanner(t *testing.T) {
	home := t.TempDir()
	homedir.SetForTest(t, home)
	body := agySummaryLine("USER_INPUT", "the requested work", nil) + "\n"
	writeAgyTranscript(t, home, agyConversationA, body)

	script, err := Driver{}.LogScript(agyConversationA, ports.LogVersion{})
	require.NoError(t, err)
	out, err := runLocal(context.Background(), script)
	require.NoError(t, err)
	for name, banner := range map[string]string{
		"with a newline":    "Welcome to the build host\n",
		"without a newline": "Welcome without a newline",
	} {
		t.Run(name, func(t *testing.T) {
			data, err := ports.ParseTranscriptOutput(append([]byte(banner), out...))
			require.NoError(t, err)
			assert.Equal(t, body, string(data.Head))
		})
	}
}

// The summary reader keeps USER_INPUT content and PLANNER_RESPONSE content
// only. Planner thinking, tool calls, tool output in GENERIC rows, system
// rows and malformed lines never enter the excerpt.
func TestAgySummarySource_ExcerptKeepsOnlyConversationText(t *testing.T) {
	body := strings.Join([]string{
		agySummaryLine("USER_INPUT", "Fix the flaky test", nil),
		agySummaryLine("PLANNER_RESPONSE", "I found the race.", map[string]any{
			"thinking":   "secret-thinking",
			"tool_calls": []any{map[string]any{"name": "run_command", "args": "secret-tool-call"}},
		}),
		agySummaryLine("GENERIC", "secret-tool-output", nil),
		agySummaryLine("SYSTEM_MESSAGE", "secret-system", nil),
		agySummaryLine("ERROR_MESSAGE", "secret-error", nil),
		`{"type":"USER_INPUT","content":[{"type":"text","text":"first part"},` +
			`{"type":"tool_result","content":"secret-result"},` +
			`{"type":"text","text":"second part"}]}`,
		"not json",
		`{"type":"PLANNER_RESPONSE","content":"  "}`,
	}, "\n") + "\n"

	excerpt, ok, err := Driver{}.Excerpt(agyTestTranscriptOutput(body), agyConversationA)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Contains(t, excerpt, "[user] Fix the flaky test")
	assert.Contains(t, excerpt, "[assistant] I found the race.")
	assert.Contains(t, excerpt, "first part\nsecond part")
	for _, hidden := range []string{
		"secret-thinking", "secret-tool-call", "secret-tool-output", "secret-system", "secret-error", "secret-result",
	} {
		assert.NotContains(t, excerpt, hidden)
	}
}

func TestAgySummarySource_ExcerptUnreadableAndBrokenOutput(t *testing.T) {
	source := Driver{}
	body := agySummaryLine("GENERIC", "tool output only", nil) + "\n" +
		agySummaryLine("SYSTEM_MESSAGE", "system only", nil) + "\n"
	excerpt, ok, err := source.Excerpt(agyTestTranscriptOutput(body), agyConversationA)
	require.NoError(t, err)
	assert.False(t, ok)
	assert.Empty(t, excerpt)

	for name, out := range map[string][]byte{
		"garbled": []byte("garbled"),
		"none":    []byte("::panemux-transcript none\n"),
	} {
		t.Run(name, func(t *testing.T) {
			excerpt, ok, err := source.Excerpt(out, agyConversationA)
			require.EqualError(t, err, "agy conversation log could not be read")
			assert.False(t, ok)
			assert.Empty(t, excerpt)
		})
	}
}

func TestBuildAgySummaryExcerpt_DropsCutLinesAtBothEnds(t *testing.T) {
	first := agySummaryLine("USER_INPUT", "first instruction", nil)
	answer := agySummaryLine("PLANNER_RESPONSE", "recent answer", nil)
	data := ports.TranscriptData{
		Head: []byte(first + "\n" + `{"type":"USER_INPUT","content":"cut head secret"`),
		Tail: []byte(`"cut tail secret"}
` + answer + "\n"),
	}

	excerpt, ok := buildAgySummaryExcerpt(data)
	require.True(t, ok)
	assert.Contains(t, excerpt, "first instruction")
	assert.Contains(t, excerpt, "recent answer")
	assert.NotContains(t, excerpt, "cut head secret")
	assert.NotContains(t, excerpt, "cut tail secret")
}

// processRunning reports whether pid is a process that has not exited. An
// exited child nobody has reaped yet still answers signal 0, so on Linux its
// state in /proc is read as well.
func processRunning(pid int) bool {
	if err := syscall.Kill(pid, 0); err != nil {
		return false
	}
	if runtime.GOOS != "linux" {
		return true
	}
	stat, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "stat"))
	if err != nil {
		return false
	}
	fields := strings.Fields(string(stat[strings.LastIndexByte(string(stat), ')')+1:]))
	return len(fields) > 0 && fields[0] != "Z"
}

func writeExecutable(t *testing.T, path, script string) {
	t.Helper()
	require.NoError(t, os.WriteFile(path, []byte(script), 0o700)) //nolint:gosec // test fixture: an executable stand-in
}

// fakeAgy installs an agy stand-in on PATH. It records cwd, argv and stdin of
// each invocation and then runs action, where the shell variable count is the
// 1-based invocation number.
func fakeAgy(t *testing.T, action string) (recordRoot, home string) {
	t.Helper()
	dir := t.TempDir()
	home = filepath.Join(dir, "home")
	require.NoError(t, os.Mkdir(home, 0o700))
	cache := filepath.Join(dir, "cache")
	require.NoError(t, os.Mkdir(cache, 0o700))
	cachedir.SetForTest(t, cache)
	recordRoot = filepath.Join(dir, "record")
	countFile := filepath.Join(dir, "count")
	binDir := filepath.Join(dir, "bin")
	require.NoError(t, os.Mkdir(binDir, 0o700))
	script := `#!/bin/sh
count=1
if [ -f "$AGY_FAKE_COUNT" ]; then
	count=$(( $(cat "$AGY_FAKE_COUNT") + 1 ))
fi
printf '%s' "$count" > "$AGY_FAKE_COUNT"
{
	pwd
	if stat -c %a . >/dev/null 2>&1; then
		printf 'MODE_CWD:%s\n' "$(stat -c %a .)"
		printf 'MODE_ROOT:%s\n' "$(stat -c %a ..)"
		printf 'MODE_BASE:%s\n' "$(stat -c %a ../..)"
	else
		printf 'MODE_CWD:%s\n' "$(stat -f %Lp .)"
		printf 'MODE_ROOT:%s\n' "$(stat -f %Lp ..)"
		printf 'MODE_BASE:%s\n' "$(stat -f %Lp ../..)"
	fi
	for a in "$@"; do printf 'ARG:%s\n' "$a"; done
	echo STDIN:
	cat
} > "$AGY_FAKE_RECORD.$count"
write_transcript() {
	dir="$AGY_FAKE_HOME/.gemini/antigravity-cli/brain/$1/.system_generated/logs"
	mkdir -p "$dir" || exit 90
	transcript_json="{\"type\":\"PLANNER_RESPONSE\",\"status\":\"DONE\","
	transcript_json="${transcript_json}\"model\":\"$2\",\"content\":\"recorded\"}"
	printf '%s\n' "$transcript_json" > "$dir/transcript.jsonl" || exit 91
}
` + action + "\n"
	writeExecutable(t, filepath.Join(binDir, "agy"), script)
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("AGY_FAKE_RECORD", recordRoot)
	t.Setenv("AGY_FAKE_COUNT", countFile)
	t.Setenv("AGY_FAKE_HOME", home)
	homedir.SetForTest(t, home)
	return recordRoot, home
}

func agyRecordedText(t *testing.T, recordRoot string, invocation int) string {
	t.Helper()
	raw, err := os.ReadFile(recordRoot + "." + strconv.Itoa(invocation)) //nolint:gosec // path made by this test
	require.NoError(t, err)
	return string(raw)
}

func agySuccessfulStreamOutput(conversationID, summary string) string {
	return `printf '%s\n' '{"event":"init","conversation_id":"` + conversationID + `","init":{"cwd":"."}}'
printf '%s\n' '{"event":"step_update","step_update":{"conversation_id":"` + conversationID +
		`","step_index":0,"state":"DONE","step_type":"user_input"}}'
printf '%s\n' '{"event":"result","result":{"conversation_id":"` + conversationID +
		`","status":"SUCCESS","response":"{}",` +
		`"duration_seconds":1,"num_turns":1,"structured_output":{"summary":"` + summary + `","remaining":[" Check ",""]}}}'`
}

func agyFailingStreamErrorValue(errorJSON string) string {
	return `printf '%s\n' '{"event":"result","result":{"conversation_id":"","status":"ERROR","response":"",` +
		`"error":` + errorJSON + `,"duration_seconds":0,"num_turns":0}}'
exit 1`
}

func agyFailingStreamOutput(errorText string) string {
	encoded, _ := json.Marshal(errorText)
	return agyFailingStreamErrorValue(string(encoded))
}

func TestAgySummarizer_RunsPrintModeInPrivateTemporaryWorkspace(t *testing.T) {
	recordRoot, _ := fakeAgy(t,
		`write_transcript "`+agyConversationA+`" "`+agySummaryModel+`"
`+agySuccessfulStreamOutput(agyConversationA, " Done "))

	excerpt := "[user] whitespace tab\tnewline\nquote'\" backslash\\ non-ASCII 日\x00"
	got, err := newAgySummarizer()(context.Background(), excerpt)
	require.NoError(t, err)
	assert.Equal(t, Summary{Text: "Done", Remaining: []string{"Check"}}, got)

	text := agyRecordedText(t, recordRoot, 1)
	cwd, _, _ := strings.Cut(text, "\n")
	assert.Equal(t, "cwd", filepath.Base(cwd))
	assert.Regexp(t, `^panemux-agy-summary-[0-9]+$`, filepath.Base(filepath.Dir(cwd)))
	cache := filepath.Join(filepath.Dir(recordRoot), "cache")
	assert.Equal(t, filepath.Join(cache, "panemux", "agy-summary"), filepath.Dir(filepath.Dir(cwd)))
	assert.True(t, agySummaryWorkspacePath(cwd), "the runner's cwd is the shape collection hides")
	_, statErr := os.Stat(filepath.Dir(cwd)) //nolint:gosec // test: the path the stand-in recorded
	assert.True(t, os.IsNotExist(statErr), "the private temporary root is removed afterwards")
	for _, mode := range []string{"MODE_CWD:700\n", "MODE_ROOT:700\n", "MODE_BASE:700\n"} {
		assert.Contains(t, text, mode)
	}
	for _, fixed := range []string{
		"ARG:--disable-slash-commands\n", "ARG:--input-format\nARG:stream-json\n",
		"ARG:--output-format\nARG:stream-json\n",
		"ARG:--json-schema\nARG:" + ports.SummarySchema + "\n", "ARG:--model\nARG:" + agySummaryModel + "\n",
	} {
		assert.Contains(t, text, fixed)
	}
	argvText, stdinText, foundStdin := strings.Cut(text, "\nSTDIN:\n")
	require.True(t, foundStdin, "the stand-in records stdin: %q", text)
	assert.NotContains(t, argvText, "ARG:-p", "stream-json reads the prompt from stdin, not argv")
	assert.NotContains(t, argvText, "ARG:--print\n", "stream-json print mode does not need a prompt flag")
	assert.NotContains(t, argvText, "Conversation excerpt:", "the excerpt is not process argv")
	var input struct {
		Event   string `json:"event"`
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
	}
	require.True(t, strings.HasSuffix(stdinText, "\n"), "the input event is newline-terminated")
	inputLine := strings.TrimSuffix(stdinText, "\n")
	assert.NotContains(t, inputLine, "\n", "exactly one input event is sent")
	assert.NotContains(t, inputLine, "\x00", "JSON encoding carries NUL as an escape")
	require.NoError(t, json.Unmarshal([]byte(inputLine), &input))
	assert.Equal(t, "user", input.Event)
	assert.Equal(t, agySummaryInstruction+"\n\nConversation excerpt:\n"+excerpt, input.Message.Content)
}

func TestAgySummarizer_UnexpectedModelIsReported(t *testing.T) {
	fakeAgy(t,
		`write_transcript "`+agyConversationA+`" "gemini-helium-low"
`+agySuccessfulStreamOutput(agyConversationA, "Done"))

	got, err := newAgySummarizer()(context.Background(), "x")
	require.NoError(t, err)
	assert.Equal(t, "gemini-helium-low", got.UnexpectedModel)
	warning := Driver{}.UnexpectedModelWarning(got.UnexpectedModel)
	assert.Contains(t, warning, "gemini-helium-low")
	assert.Contains(t, warning, agySummaryModel)
	assert.NotContains(t, warning, "recorded")
}

func TestAgySummarizer_ModelRefusalFallsBackToDefaultOnce(t *testing.T) {
	modelSelectionError := `invalid model selection (--model \"flash\" --effort \"\"): ` +
		`model flash is not recognized as a known model or custom model in settings`
	recordRoot, _ := fakeAgy(t, `if [ "$count" -eq 1 ]; then
`+agyFailingStreamOutput(modelSelectionError)+`
fi
write_transcript "`+agyConversationB+`" "gemini-helium-low"
`+agySuccessfulStreamOutput(agyConversationB, "Fallback answer"))

	got, err := newAgySummarizer()(context.Background(), "x")
	require.NoError(t, err)
	assert.Equal(t, "Fallback answer", got.Text)
	assert.Equal(t, "gemini-helium-low", got.UnexpectedModel)

	first := agyRecordedText(t, recordRoot, 1)
	second := agyRecordedText(t, recordRoot, 2)
	assert.Contains(t, first, "ARG:--model\nARG:"+agySummaryModel+"\n")
	assert.NotContains(t, second, "ARG:--model\n", "the fallback uses agy's default model")
	assert.NotContains(t, second, "ARG:-p", "the fallback prompt also stays out of argv")
	assert.Contains(t, second, "STDIN:\n{\"event\":\"user\"", "the fallback prompt is one stream-json user event")
}

func TestAgySummarizer_StructuredModelRefusalFallsBackToDefault(t *testing.T) {
	recordRoot, _ := fakeAgy(t, `if [ "$count" -eq 1 ]; then
`+agyFailingStreamErrorValue(`{"code":123,"message":"Selected model is not supported in the selected location."}`)+`
fi
write_transcript "`+agyConversationB+`" "gemini-helium-low"
`+agySuccessfulStreamOutput(agyConversationB, "Fallback answer"))

	got, err := newAgySummarizer()(context.Background(), "x")
	require.NoError(t, err)
	assert.Equal(t, "Fallback answer", got.Text)
	assert.FileExists(t, recordRoot+".2", "a structured model-availability refusal retries without --model")
}

func TestAgySummarizer_StderrModelRefusalFallsBackToDefault(t *testing.T) {
	recordRoot, _ := fakeAgy(t, `if [ "$count" -eq 1 ]; then
	echo 'error: model x is not recognized as a known model or custom model in settings' >&2
	exit 1
fi
write_transcript "`+agyConversationB+`" "gemini-helium-low"
`+agySuccessfulStreamOutput(agyConversationB, "Fallback answer"))

	got, err := newAgySummarizer()(context.Background(), "x")
	require.NoError(t, err)
	assert.Equal(t, "Fallback answer", got.Text)
	assert.FileExists(t, recordRoot+".2", "a model refusal written only to stderr retries without --model")
}

func TestAgySummarizer_DoesNotFallbackForOrdinaryFailure(t *testing.T) {
	recordRoot, _ := fakeAgy(t, agyFailingStreamOutput("quota exhausted"))
	_, err := newAgySummarizer()(context.Background(), "x")
	require.EqualError(t, err, "agy could not run while summarizing")
	_, statErr := os.Stat(recordRoot + ".2")
	assert.True(t, os.IsNotExist(statErr), "only a model-selection refusal retries")
}

func agyStreamResultForTest(result string) string {
	return `{"event":"init","conversation_id":"` + agyConversationA + `","init":{"cwd":"."}}` + "\n" +
		`{"event":"step_update","step_update":{"conversation_id":"` + agyConversationA +
		`","step_index":0,"state":"DONE","step_type":"user_input"}}` + "\n" +
		"\n" +
		`{"event":"result","result":` + result + `}` + "\n"
}

func agyStreamErrorResultForTest(errorJSON string) string {
	errorField := ""
	if errorJSON != "" {
		errorField = `"error":` + errorJSON + `,`
	}
	return agyStreamResultForTest(`{"conversation_id":"","status":"ERROR","response":"",` +
		errorField + `"duration_seconds":0,"num_turns":0}`)
}

const (
	thinkingLevelError        = `"INVALID_ARGUMENT (code 400): Thinking level is unsupported: THINKING_LEVEL_LOW"`
	locationRefusal           = "Selected model is not supported in the selected location."
	locationRefusalJSON       = `"Selected model is not supported in the selected location."`
	unknownModelStderr        = "error: model x is not recognized as a known model or custom model in settings"
	separateInvalidAndMode    = `{"status":"invalid_argument","message":"bad input","mode":"default"}`
	structuredInvalidArgument = `{"status":"INVALID_ARGUMENT",` +
		`"message":"Thinking level is unsupported: THINKING_LEVEL_LOW"}`
	invalidSelectionMultiline = `"invalid model selection: unavailable model\n` +
		`Available models:\n  Gemini"`
	structuredOrdinaryModelError = `{"status":"RESOURCE_EXHAUSTED",` +
		`"message":"Selected model is not supported in the selected location."}`
	structuredStderrModelRefusal = `AGY_ERROR: {"short_error":"failed to construct executor: ` +
		`unknown model key X: model not found","status":"UNKNOWN"}`
	publisherModelRefusal = `AGY_ERROR: {"short_error":"NOT_FOUND (code 404): Publisher model ` +
		`projects/p/locations/l/publishers/google/models/m was not found or your project does not ` +
		`have access to it.","retryable":false}`
)

func TestAgyModelSelectionRefused(t *testing.T) {
	for _, tt := range []struct {
		name      string
		errorJSON string
		stderr    string
		want      bool
	}{
		{"invalid selection", `"invalid model selection: unavailable model"`, "", true},
		{"multiline invalid selection", invalidSelectionMultiline, "", true},
		{"stderr noise before model refusal", "", "warning noise\n" + unknownModelStderr, true},
		{"unconfirmed mode combination", `{"code":123,"message":"Invalid model or mode combination"}`, "", false},
		{"huge structured error code", `{"code":1e9999,"message":` + locationRefusalJSON + `}`, "", true},
		{"invalid argument thinking level", thinkingLevelError, "", true},
		{"structured invalid argument", structuredInvalidArgument, "", true},
		{"array error", `["invalid model selection"]`, "", true},
		{"unknown model key", `"failed to construct executor: unknown model key X: model not found"`, "", true},
		{"model no longer available", `"the model is no longer available"`, "", true},
		{"measured location refusal", locationRefusalJSON, "", true},
		{"missing error", ``, "", false},
		{"unknown model on stderr", "", unknownModelStderr, true},
		{"structured stderr model refusal", "", structuredStderrModelRefusal, true},
		{"publisher model access refusal", "", publisherModelRefusal, true},
		{"model availability on stderr", "", "error: " + locationRefusal, true},
		{"unsupported effort for model", "", `--effort=low is not supported for model "x"`, true},
		{"quota", `"quota exhausted"`, "", false},
		{"rate limit on stderr", "", "rate limit exceeded", false},
		{"authentication on stderr", "", "authentication required", false},
		{"network on stderr", "", "network connection timed out", false},
		{"ordinary invalid argument", `"invalid_argument: bad argument"`, "", false},
		{"ordinary mode mention", "", "mode default", false},
		{"unsupported mode without model evidence", "", "mode agent is unsupported", false},
		{"separate invalid and mode fields", separateInvalidAndMode, "", false},
		{"quota overrides availability", `"invalid model selection because quota exhausted"`, "", false},
		{"authentication overrides invalid model", `"authentication error: invalid model selection"`, "", false},
		{"network overrides unknown model", "", "network error: " + unknownModelStderr, false},
		{"structured ordinary evidence vetoes retry", structuredOrdinaryModelError, "", false},
		{"stderr quota vetoes stdout model refusal", `"invalid model selection"`, "quota exhausted", false},
		{"stdout quota vetoes stderr model refusal", `"quota exhausted"`, unknownModelStderr, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			out := agyStreamErrorResultForTest(tt.errorJSON)
			assert.Equal(t, tt.want, agyModelSelectionRefused([]byte(out), []byte(tt.stderr)))
		})
	}

	success := agyStreamResultForTest(`{"conversation_id":"` + agyConversationA + `","status":"SUCCESS"}`)
	assert.False(t, agyModelSelectionRefused([]byte(success), []byte(unknownModelStderr)),
		"stderr noise never turns a successful terminal result into a model refusal")
}

func TestParseAgySummaryOutput(t *testing.T) {
	result := `{"conversation_id":"` + agyConversationA + `","status":"SUCCESS","structured_output":` +
		`{"summary":"  Fixed the race.  ","remaining":[" Run make check ","","Update docs"]}}`
	got, err := parseAgySummaryOutput([]byte(agyStreamResultForTest(result)))
	require.NoError(t, err)
	assert.Equal(t, agyConversationA, got.conversationID)
	assert.Equal(t, Summary{Text: "Fixed the race.", Remaining: []string{"Run make check", "Update docs"}}, got.summary)
}

func TestParseAgySummaryOutput_IsBounded(t *testing.T) {
	items := make([]string, 0, ports.MaxSummaryRemaining+5)
	for range ports.MaxSummaryRemaining + 5 {
		items = append(items, `"`+strings.Repeat("r", 2*ports.MaxSummaryItemBytes)+`"`)
	}
	result := `{"conversation_id":"` + agyConversationA + `","status":"SUCCESS","structured_output":{"summary":"` +
		strings.Repeat("日", ports.MaxSummaryTextBytes) + `","remaining":[` + strings.Join(items, ",") + `]}}`
	got, err := parseAgySummaryOutput([]byte(agyStreamResultForTest(result)))
	require.NoError(t, err)
	assert.LessOrEqual(t, len(got.summary.Text), ports.MaxSummaryTextBytes+len("…"))
	assert.True(t, utf8.ValidString(got.summary.Text))
	assert.Len(t, got.summary.Remaining, ports.MaxSummaryRemaining)
	assert.LessOrEqual(t, len(got.summary.Remaining[0]), ports.MaxSummaryItemBytes+len("…"))
}

func TestParseAgySummaryOutput_FixedErrors(t *testing.T) {
	validResult := `{"conversation_id":"` + agyConversationA + `","status":"SUCCESS","structured_output":` +
		`{"summary":"Done","remaining":[]}}`
	validStream := agyStreamResultForTest(validResult)
	for name, out := range map[string]string{
		"not json":              "Invalid API key",
		"malformed stream line": `{"event":"init"` + "\n" + validStream,
		"no result":             `{"event":"init","conversation_id":"` + agyConversationA + `","init":{"cwd":"."}}` + "\n",
		"second result":         validStream + validStream,
		"result wrong type":     `{"event":"result","result":[]}` + "\n",
		"status error":          agyStreamResultForTest(`{"conversation_id":"","status":"ERROR","error":"quoted secret"}`),
		"no structure":          agyStreamResultForTest(`{"conversation_id":"` + agyConversationA + `","status":"SUCCESS"}`),
		"no summary": agyStreamResultForTest(
			`{"conversation_id":"` + agyConversationA + `","status":"SUCCESS","structured_output":` +
				`{"summary":" ","remaining":[]}}`,
		),
		"missing remaining": agyStreamResultForTest(
			`{"conversation_id":"` + agyConversationA + `","status":"SUCCESS","structured_output":` +
				`{"summary":"Done"}}`,
		),
		"extra answer field": agyStreamResultForTest(
			`{"conversation_id":"` + agyConversationA + `","status":"SUCCESS","structured_output":` +
				`{"summary":"Done","remaining":[],"extra":"x"}}`,
		),
		"wrong types": agyStreamResultForTest(
			`{"conversation_id":"` + agyConversationA + `","status":"SUCCESS","structured_output":` +
				`{"summary":1,"remaining":"x"}}`,
		),
		"bad id": agyStreamResultForTest(
			`{"conversation_id":"bad;id","status":"SUCCESS","structured_output":` +
				`{"summary":"Done","remaining":[]}}`,
		),
	} {
		t.Run(name, func(t *testing.T) {
			_, err := parseAgySummaryOutput([]byte(out))
			require.Error(t, err)
			assert.NotContains(t, err.Error(), "secret")
			assert.NotContains(t, err.Error(), "API key")
		})
	}
}

func TestAgySummarizer_ExcerptByteBoundary(t *testing.T) {
	fakeAgy(t,
		`write_transcript "`+agyConversationA+`" "`+agySummaryModel+`"
`+agySuccessfulStreamOutput(agyConversationA, "Done"))
	_, err := newAgySummarizer()(context.Background(), strings.Repeat("s", maxAgyExcerptBytes+1))
	require.EqualError(t, err, "agy summary excerpt is too large")

	got, err := newAgySummarizer()(context.Background(), strings.Repeat("s", maxAgyExcerptBytes))
	require.NoError(t, err, "the exact excerpt limit is accepted")
	assert.Equal(t, "Done", got.Text)
}

func TestAgySummarizer_FixedFailures(t *testing.T) {
	t.Run("missing binary", func(t *testing.T) {
		cache := filepath.Join(t.TempDir(), "cache")
		cachedir.SetForTest(t, cache)
		t.Setenv("PATH", t.TempDir())
		_, err := newAgySummarizer()(context.Background(), "x")
		require.EqualError(t, err, "agy CLI was not found on the panemux host")
		assert.NoDirExists(t, filepath.Join(cache, "panemux", "agy-summary"),
			"a missing agy binary is reported before any summary cache directory is made")
	})
	t.Run("binary disappears before execution", func(t *testing.T) {
		binDir := t.TempDir()
		binary := filepath.Join(binDir, "agy")
		writeExecutable(t, binary, "exit 0\n")
		t.Setenv("PATH", binDir)
		cache := filepath.Join(t.TempDir(), "cache")
		dirs := agySummaryDirs{
			cacheDir: func() (string, error) { return cache, nil },
			mkdirAll: func(path string, mode os.FileMode) error {
				require.NoError(t, os.Remove(binary))
				return os.MkdirAll(path, mode)
			},
		}
		_, err := newAgySummarizerWithDirs(dirs)(context.Background(), "x")
		require.EqualError(t, err, "agy CLI was not found on the panemux host")
	})
	t.Run("malformed output", func(t *testing.T) {
		fakeAgy(t, `printf '%s' 'secret-malformed'`)
		_, err := newAgySummarizer()(context.Background(), "x")
		require.EqualError(t, err, "agy's answer was not JSON")
		assert.NotContains(t, err.Error(), "secret")
	})
	t.Run("stderr is not echoed", func(t *testing.T) {
		fakeAgy(t, `echo secret-stderr >&2
exit 1`)
		_, err := newAgySummarizer()(context.Background(), "x")
		require.EqualError(t, err, "agy could not run while summarizing")
		assert.NotContains(t, err.Error(), "secret")
	})
	t.Run("oversize output", func(t *testing.T) {
		fakeAgy(t, `dd if=/dev/zero bs=`+strconv.Itoa(maxAgyAnswerBytes+1)+` count=1 2>/dev/null`)
		_, err := newAgySummarizer()(context.Background(), "x")
		require.EqualError(t, err, "agy's answer could not be read")
	})
	t.Run("model cannot be determined", func(t *testing.T) {
		fakeAgy(t, agySuccessfulStreamOutput(agyConversationA, "Done"))
		_, err := newAgySummarizer()(context.Background(), "x")
		require.EqualError(t, err, "agy summary model could not be determined")
	})
}

func TestAgySummarizer_ContextDeadline(t *testing.T) {
	fakeAgy(t, "sleep 30")
	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	_, err := newAgySummarizer()(ctx, "x")
	require.EqualError(t, err, "agy did not finish summarizing in time")
}

func TestAgySummarizer_CacheDirectoryFailureStopsBeforeExecution(t *testing.T) {
	for name, substitute := range map[string]func(*testing.T){
		"resolution failure": func(t *testing.T) { cachedir.SetFailingForTest(t, os.ErrPermission) },
		"relative path":      func(t *testing.T) { cachedir.SetForTest(t, "relative-cache") },
	} {
		t.Run(name, func(t *testing.T) {
			recordRoot, _ := fakeAgy(t,
				`write_transcript "`+agyConversationA+`" "`+agySummaryModel+`"
`+agySuccessfulStreamOutput(agyConversationA, "Done"))
			substitute(t)

			got, err := newAgySummarizer()(context.Background(), "x")

			require.EqualError(t, err, "agy summary directory could not be created")
			assert.Equal(t, Summary{}, got)
			_, statErr := os.Stat(recordRoot + ".1")
			assert.True(t, os.IsNotExist(statErr), "agy must not start when the cache directory is unavailable")
		})
	}
}

func TestAgySummarizer_DirectoryFailuresStopBeforeExecution(t *testing.T) {
	for _, stage := range []string{"cache root", "temporary root", "private cwd"} {
		t.Run(stage, func(t *testing.T) {
			recordRoot, _ := fakeAgy(t, "exit 99")
			root := filepath.Join(t.TempDir(), "private-summary")
			cache := filepath.Join(t.TempDir(), "cache")
			dirs := agySummaryDirs{
				cacheDir: func() (string, error) { return cache, nil },
				mkdirAll: func(path string, mode os.FileMode) error {
					if stage == "cache root" {
						return &os.PathError{Op: "mkdir", Path: "/workspace/private/secret", Err: os.ErrPermission}
					}
					return os.MkdirAll(path, mode)
				},
				mkdirTemp: func(_, _ string) (string, error) {
					if stage == "temporary root" {
						return "", &os.PathError{Op: "mkdir", Path: "/workspace/private/secret", Err: os.ErrPermission}
					}
					return root, os.Mkdir(root, 0o700)
				},
				mkdir: func(_ string, _ os.FileMode) error {
					return &os.PathError{Op: "mkdir", Path: "/workspace/private/secret", Err: os.ErrPermission}
				},
			}
			got, err := newAgySummarizerWithDirs(dirs)(context.Background(), "[user] hello")
			require.EqualError(t, err, "agy summary directory could not be created")
			assert.Equal(t, Summary{}, got)
			_, err = os.Stat(recordRoot + ".1")
			assert.True(t, os.IsNotExist(err), "agy must not start when private directory setup fails")
			_, err = os.Stat(root)
			assert.True(t, os.IsNotExist(err), "any partially prepared directory must be removed")
		})
	}
}

func TestAgySummarizer_CancellationKillsProcessGroup(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "child.pid")
	fakeAgy(t, "sleep 30 &\necho $! > '"+pidFile+"'\nwait")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	go func() {
		for ctx.Err() == nil {
			if raw, err := os.ReadFile(pidFile); err == nil && strings.HasSuffix(string(raw), "\n") {
				cancel()
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
	}()

	_, err := newAgySummarizer()(ctx, "x")
	require.EqualError(t, err, "agy did not finish summarizing in time")
	raw, err := os.ReadFile(pidFile)
	require.NoError(t, err)
	childPID, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	require.NoError(t, err)
	assert.Eventually(t, func() bool { return !processRunning(childPID) }, 5*time.Second, 20*time.Millisecond,
		"agy's own children are killed with it")
}

func TestAgySummarizer_FallbackCancellationHasTheSameFixedError(t *testing.T) {
	secondFile := filepath.Join(t.TempDir(), "second-started")
	fakeAgy(t, `if [ "$count" -eq 1 ]; then
	printf '%s\n' '{"event":"result","result":{"conversation_id":"","status":"ERROR","error":"invalid model selection"}}'
	exit 1
fi
printf started > '`+secondFile+`'
sleep 30`)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	go func() {
		for ctx.Err() == nil {
			if _, err := os.Stat(secondFile); err == nil {
				cancel()
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
	}()

	_, err := newAgySummarizer()(ctx, "x")
	require.EqualError(t, err, "agy did not finish summarizing in time")
}

func TestBoundedAgyOutput(t *testing.T) {
	w := &boundedAgyOutput{limit: 3}
	n, err := w.Write([]byte("abcd"))
	require.NoError(t, err)
	assert.Equal(t, 4, n, "the writer reports what it was handed so output keeps draining")
	assert.Equal(t, []byte("abc"), w.Bytes())
	n, err = w.Write([]byte("ef"))
	require.NoError(t, err)
	assert.Equal(t, 2, n)
	assert.Equal(t, []byte("abc"), w.Bytes(), "bytes past the cap are never stored")
}

func TestReadAgySummaryModel_RefusesInvalidInputAndHomeFailure(t *testing.T) {
	_, err := readAgySummaryModel("bad;id")
	require.Error(t, err)

	homedir.SetFailingForTest(t, os.ErrNotExist)
	_, err = readAgySummaryModel(agyConversationA)
	require.Error(t, err)
}

func TestReadAgySummaryModel_RejectsAMissingOrInvalidModel(t *testing.T) {
	home := t.TempDir()
	homedir.SetForTest(t, home)
	writeAgyTranscript(t, home, agyConversationA, `{"type":"PLANNER_RESPONSE","model":"not a model"}`+"\n")
	_, err := readAgySummaryModel(agyConversationA)
	require.Error(t, err)

	writeAgyTranscript(t, home, agyConversationB, `{"type":"PLANNER_RESPONSE","content":"no model"}`+"\n")
	_, err = readAgySummaryModel(agyConversationB)
	require.Error(t, err)
}

func TestAgySummaryRunner(t *testing.T) {
	runner := Driver{}
	assert.Empty(t, runner.SourceVersion())
	assert.Contains(t, runner.RunnerVersion(), agySummaryInstruction)
	assert.Contains(t, runner.RunnerVersion(), agySummaryModel)
	assert.NotNil(t, runner.NewSummarizer())
}
