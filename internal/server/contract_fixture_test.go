package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/pkg/sftp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"panemux/internal/agent"
	"panemux/internal/agmsg"
	"panemux/internal/board"
	"panemux/internal/commandcenter"
	"panemux/internal/config"
	"panemux/internal/preview"
	"panemux/internal/session"
	"panemux/internal/taskevents"
	"panemux/internal/tasks"

	"panemux/internal/testcap"
)

// This file is the Go half of gate G3(c) in docs/engineering/quality-gates.md — Zod
// schema round-trips — and issue #191's item (c).
//
// The problem it closes: frontend/src/schemas/index.test.ts had 103 tests and
// not one of them saw JSON that Go produced. Every case was a hand-written
// TypeScript object, so renaming a field on a Go struct and leaving the Zod
// schema alone kept BOTH suites green, and the mismatch surfaced only when
// the dashboard failed to parse a live response in a browser.
//
// The direction is deliberately one-way: Go -> fixture -> TypeScript. This
// test captures what the real router really returned, normalizes the handful
// of machine-dependent values listed below, and rewrites the fixtures under
// testdata/api-contract/ on every run. frontend/src/schemas/contract.test.ts
// then parses each one with the schema that owns it. Because the Go suite
// runs first — in `make test`, in `make check`, and in ci.yml — a Go-side
// field rename reaches the fixture before vitest reads it, and the frontend
// test is what goes red. That is the property issue #191 asked to be
// verified by perturbation, and it only holds in that order.
//
// Rewriting rather than diffing is the other half of that choice. A golden
// test that FAILS on drift would stop at the Go suite and the frontend would
// never see the new shape — which is the failure this gate exists to catch.
// The cost is that a fixture is only as current as the last `make test`; the
// benefit is that `git status` shows the contract change as a diff a reviewer
// reads, next to the struct that caused it.

// contractFixtureDir is where the captured responses live, relative to this
// package's own directory. It sits at the repository root rather than under
// either side, because neither side owns it: Go writes it and TypeScript
// reads it. See its README.md.
const contractFixtureDir = "../../testdata/api-contract"

// Values replaced during normalization. Each one is machine-dependent or
// per-run random, so leaving it verbatim would rewrite the fixture on every
// run and turn a clean checkout dirty. Every replacement is a value, never a
// key or a type — the shape a schema validates is never touched.
const (
	// fixtureTimestamp replaces every RFC3339 value. Timestamps are wall
	// clock by construction (BoardCache.RecordStatus stamps its own, and
	// history entries carry the moment the query ran).
	fixtureTimestamp = "2026-01-01T00:00:00Z"
	// fixtureHomePath replaces the test's temp HOME. Required by
	// DEVELOPMENT.md's path-sanitization rule as much as by determinism: a
	// captured directory listing would otherwise commit a real path from
	// whichever machine last ran the suite.
	fixtureHomePath = "/tmp/sample-project"
	// fixtureEpoch replaces BoardCache.Epoch(), which is random per process.
	fixtureEpoch = "0000000000000000"
	// fixtureShell replaces whatever GET /api/detect-shell resolved to,
	// which is the shell of the machine running the suite.
	fixtureShell = "/bin/sh"
)

// contractFixture captures one response, exactly as the server emitted it.
type contractFixture struct {
	// capture returns the JSON body, plus the literal substitutions to apply
	// to it. The keys are values observed at capture time (a temp path, a
	// random epoch); nothing here is guessed ahead of the run.
	capture func(t *testing.T) (body []byte, literals map[string]string)
}

// Which optional fields a capture leaves unpopulated is NOT tracked here, and
// the first version of this file got that wrong. It carried a prose
// `optionalFieldsUnexercised` string per fixture plus a literal list of the
// fixtures carrying one, in the shape api_integration_test.go's
// documentedIntegrationGaps uses — but the two inputs were the same hand-
// written set, so the check could only ever catch a *declared* gap going
// undeclared, never an undeclared one. It duly reported full coverage while
// `open-url` never populated `port` and `workspaces` never populated
// LayoutNode's own `pane`.
//
// Optionality is declared in the Zod schemas, so the check belongs where it
// can be derived rather than asserted: frontend/src/schemas/contract.test.ts
// walks each schema against its capture and names every optional field the
// capture leaves absent, against a declared list with a reason for each.

// contractFixtures maps a fixture file name (without .json) to its capture.
// Every schema the frontend parses a server response with must appear here;
// frontend/src/schemas/contract.test.ts enforces the other direction, failing
// when a schema has no fixture.
var contractFixtures = map[string]contractFixture{
	"workspaces": {capture: func(t *testing.T) ([]byte, map[string]string) {
		e := newAPIEnv(t)
		seedRichLayout(e.cfg)

		rr := e.do(t, http.MethodGet, "/api/workspaces", "")
		require.Equal(t, http.StatusOK, rr.Code)
		return rr.Body.Bytes(), nil
	}},

	"display": {capture: func(t *testing.T) ([]byte, map[string]string) {
		e := newAPIEnv(t)
		e.cfg.Display = config.DisplayConfig{ShowHeader: true, ShowStatusBar: false}

		rr := e.do(t, http.MethodGet, "/api/display", "")
		require.Equal(t, http.StatusOK, rr.Code)
		return rr.Body.Bytes(), nil
	}},

	"detect-shell": {capture: func(t *testing.T) ([]byte, map[string]string) {
		testcap.RequireDscl(t)
		e := newAPIEnv(t)

		rr := e.do(t, http.MethodGet, "/api/detect-shell", "")
		require.Equal(t, http.StatusOK, rr.Code)

		var resp struct {
			Shell string `json:"shell"`
		}
		require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &resp))
		return rr.Body.Bytes(), map[string]string{resp.Shell: fixtureShell}
	}},

	"ssh-connections": {capture: func(t *testing.T) ([]byte, map[string]string) {
		e := newAPIEnv(t)
		e.cfg.SSHConnections = map[string]config.SSHConnection{
			"build-box": {Host: "build.invalid", User: "demo"},
			"gpu-box":   {Host: "gpu.invalid", User: "demo"},
		}

		rr := e.do(t, http.MethodGet, "/api/ssh-connections", "")
		require.Equal(t, http.StatusOK, rr.Code)
		return rr.Body.Bytes(), nil
	}},

	"config-ssh-connections": {capture: func(t *testing.T) ([]byte, map[string]string) {
		e := newAPIEnv(t)
		// One entry with every optional field and a pane using it, one that
		// is only a name taken from ~/.ssh/config, so both sides of each
		// omitted field are captured.
		writeSSHConfig(t, e.home, "Host gpu-box\n  HostName gpu.invalid\n")
		e.cfg.SSHConnections = map[string]config.SSHConnection{
			"build-box": {
				Host: "build.invalid", User: "demo", Port: 2222, Password: "fixture-secret",
				KeyFile:        "/remote/home/demo/.ssh/id_ed25519",
				KnownHostsFile: "/remote/home/demo/.ssh/known_hosts",
			},
			"gpu-box": {},
		}
		e.cfg.Workspaces = config.WorkspacesConfig{Active: "main", Items: []config.WorkspaceConfig{{
			ID: "main", Title: "Main", Layout: config.LayoutNode{Direction: "horizontal", Children: []config.LayoutChild{
				{Size: 100, Pane: &config.PaneConfig{ID: "build", Type: config.PaneTypeSSH, Connection: "build-box"}},
			}},
		}}}

		rr := e.do(t, http.MethodGet, "/api/config/ssh-connections", "")
		require.Equal(t, http.StatusOK, rr.Code)
		require.NotContains(t, rr.Body.String(), "fixture-secret")
		return rr.Body.Bytes(), nil
	}},

	"ssh-config-hosts": {capture: func(t *testing.T) ([]byte, map[string]string) {
		e := newAPIEnv(t)
		// Two hosts: one with every optional field the schema allows, one
		// with none of them, so the fixture covers both sides of `port` and
		// `identity_file` being omitted.
		writeSSHConfig(t, e.home, strings.Join([]string{
			"Host build-box",
			"  HostName build.invalid",
			"  User demo",
			"  Port 2222",
			"  IdentityFile /remote/home/demo/.ssh/id_ed25519",
			"",
			"Host gpu-box",
			"  HostName gpu.invalid",
			"  User demo",
			"",
		}, "\n"))

		rr := e.do(t, http.MethodGet, "/api/ssh-config/hosts", "")
		require.Equal(t, http.StatusOK, rr.Code)
		return rr.Body.Bytes(), nil
	}},

	"directories": {capture: func(t *testing.T) ([]byte, map[string]string) {
		e := newAPIEnv(t)
		require.NoError(t, os.MkdirAll(filepath.Join(e.home, "project", "src"), 0o750))
		require.NoError(t, os.Mkdir(filepath.Join(e.home, "notes"), 0o750))

		rr := e.do(t, http.MethodGet, "/api/directories?path="+e.home, "")
		require.Equal(t, http.StatusOK, rr.Code)
		return rr.Body.Bytes(), map[string]string{e.home: fixtureHomePath}
	}},

	"sessions": {capture: func(t *testing.T) ([]byte, map[string]string) {
		e := newAPIEnv(t)
		// Fake panes rather than real ones: a real PTY pane's reported state
		// depends on how far its shell has got, and this fixture is read by
		// a schema whose `state` is an enum. api_integration_test.go drives
		// the genuine POST /api/sessions path.
		e.mgr.Add(newWSFakeSession("pane-editor"))
		e.mgr.Add(newWSFakeSession("pane-build"))
		prime := e.do(t, http.MethodGet, "/api/sessions/pane-editor/git-info", "")
		require.Equal(t, http.StatusOK, prime.Code)

		rr := e.do(t, http.MethodGet, "/api/sessions?git_info=pane-editor", "")
		require.Equal(t, http.StatusOK, rr.Code)
		// Sorted, because this is the one capture whose order is not the
		// server's own. GetSessions returns session.Manager.List(), which
		// ranges over a map, and Go randomizes map iteration — so the two
		// panes swapped places between runs (measured: 4 of 20). Nothing
		// failed, because D10 has these files rewritten rather than diffed,
		// so an unrelated `make test-go` just left a reordered file behind,
		// and DEVELOPMENT.md's "commit the fixture diff" then carried the
		// noise into someone's branch. A fixture diff that is sometimes
		// meaningless is a weaker signal than one that is always real.
		//
		// Sorted here rather than in GetSessions: no client depends on the
		// order, so imposing one on the API would be this fixture changing
		// production behavior to suit itself.
		return sortJSONArrayByID(t, rr.Body.Bytes()), nil
	}},

	// Only the is_git:false shape is reachable hermetically; every other
	// field needs a pane whose live cwd is a real repository, which means
	// session.CWDGetter (procfs on Linux, lsof on macOS) and a `gh pr view`
	// lookup. The frontend's own declared-gap list names each missing field.
	"git-info": {capture: func(t *testing.T) ([]byte, map[string]string) {
		e := newAPIEnv(t)
		e.mgr.Add(newWSFakeSession("pane-editor"))

		rr := e.do(t, http.MethodGet, "/api/sessions/pane-editor/git-info", "")
		require.Equal(t, http.StatusOK, rr.Code)
		return rr.Body.Bytes(), nil
	}},

	// Collected through an injected collector rather than the real one: the
	// real one reports this machine's own processes and tmux sessions, which
	// differ between machines and between runs. The collection text is the
	// same line protocol the real script prints, so everything from parsing
	// onward is production code.
	"tasks": {capture: func(t *testing.T) ([]byte, map[string]string) {
		e := newAPIEnv(t)
		e.srv.api.SetTaskService(tasks.New(tasks.Options{
			Hosts: func() []string { return []string{"build-box", "gpu-box"} },
			Dial: func(name string) (tasks.Conn, error) {
				if name == "build-box" {
					return fixtureTaskConn{}, nil
				}
				return nil, errors.New("dial tcp: i/o timeout")
			},
			RunLocal: func(_ context.Context, script string) ([]byte, error) {
				switch {
				case strings.Contains(script, fixtureProbeHeader):
					return []byte(fixtureProbeHeader + "\ncli claude found\ncli codex found\n::end\n"), nil
				case strings.Contains(script, "sid='"+fixtureDaemonCodexSessionID+"'"):
					return fixtureCodexTranscript(), nil
				case strings.Contains(script, "sid='7c21e0a4'"):
					return fixtureTranscript("Add the task summaries", "Summaries are in; docs remain."), nil
				case strings.Contains(script, "sid='55f0c2b8'"):
					return fixtureTranscript("Release service-b", "Released."), nil
				}
				return []byte(fixtureLocalTaskCollection), nil
			},
			Summarizers: map[agent.ID]tasks.SummarizeFunc{agent.Claude: fixtureSummarize, agent.Codex: fixtureSummarize},
		}))
		// Summaries on (issue #258): the waiting task is summarized by the
		// poll, and the stopped one when asked, as selecting it does.
		e.cfg.TaskDashboard.Summary.Enabled = true
		// Records on one local and one remote task, so done and labels
		// appear in the capture (issue #256). A record's host must be an
		// ssh_connections key.
		e.cfg.SSHConnections = map[string]config.SSHConnection{"build-box": {Host: "build.invalid"}}
		for _, body := range []string{
			`{"host":"","agent":"claude","session_id":"7c21e0a4","done":true,"labels":["dashboard","enhancement"]}`,
			`{"host":"build-box","agent":"claude","session_id":"3d7702fe","labels":["infra"]}`,
			// A record whose task is not listed: its labels are still
			// suggestions (known_labels, issue #310), and labels that
			// differ only in case are both kept.
			`{"host":"","agent":"claude","session_id":"0b9e41aa","labels":["Docs","docs"]}`,
		} {
			rr := e.do(t, http.MethodPut, "/api/tasks/records", body)
			require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
		}

		rr := e.do(t, http.MethodGet, "/api/tasks", "")
		require.Equal(t, http.StatusOK, rr.Code)
		rr = e.do(t, http.MethodPost, "/api/tasks/summary", `{"host":"","session_id":"55f0c2b8"}`)
		require.Equal(t, http.StatusAccepted, rr.Code, rr.Body.String())
		require.Eventually(t, func() bool {
			rr = e.do(t, http.MethodGet, "/api/tasks", "")
			// Only gpu-box, which cannot be dialed, is not probed: its
			// launch and resume of claude and codex. Its failed collection
			// makes its collect of both probe_failed.
			return rr.Code == http.StatusOK && strings.Count(rr.Body.String(), `"state":"ready"`) == 3 &&
				strings.Count(rr.Body.String(), `"reason":"not_probed"`) == 4 &&
				strings.Count(rr.Body.String(), `"reason":"probe_failed"`) == 2
		}, 10*time.Second, 20*time.Millisecond, "Claude and Codex summaries become ready and the hosts are probed")
		return rr.Body.Bytes(), nil
	}},

	// A summary asked for once the poll has made it: the answer for a log
	// that has not changed is the one already made (issue #258).
	"task-summary": {capture: func(t *testing.T) ([]byte, map[string]string) {
		e := newAPIEnv(t)
		e.srv.api.SetTaskService(tasks.New(tasks.Options{
			RunLocal: func(_ context.Context, script string) ([]byte, error) {
				if strings.Contains(script, "sid='"+fixtureDaemonCodexSessionID+"'") {
					return fixtureCodexTranscript(), nil
				}
				if strings.Contains(script, "sid='7c21e0a4'") {
					return fixtureTranscript("Add the task summaries", "Summaries are in; docs remain."), nil
				}
				return []byte(fixtureLocalTaskCollection), nil
			},
			Summarizers: map[agent.ID]tasks.SummarizeFunc{agent.Claude: fixtureSummarize, agent.Codex: fixtureSummarize},
		}))
		e.cfg.TaskDashboard.Summary.Enabled = true
		require.Eventually(t, func() bool {
			rr := e.do(t, http.MethodGet, "/api/tasks", "")
			return rr.Code == http.StatusOK && strings.Contains(rr.Body.String(), `"state":"ready"`)
		}, 10*time.Second, 20*time.Millisecond, "the waiting task's summary becomes ready")

		rr := e.do(t, http.MethodPost, "/api/tasks/summary", `{"host":"","session_id":"7c21e0a4"}`)
		require.Equal(t, http.StatusAccepted, rr.Code, rr.Body.String())
		return rr.Body.Bytes(), nil
	}},

	"task-record": {capture: func(t *testing.T) ([]byte, map[string]string) {
		e := newAPIEnv(t)
		e.cfg.SSHConnections = map[string]config.SSHConnection{"build-box": {Host: "build.invalid"}}

		rr := e.do(t, http.MethodPut, "/api/tasks/records",
			`{"host":"build-box","agent":"claude","session_id":"3d7702fe","done":true,"labels":["infra","sprint-42"]}`)
		require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
		return rr.Body.Bytes(), nil
	}},

	"task-launch": {capture: func(t *testing.T) ([]byte, map[string]string) {
		e := newAPIEnv(t)
		e.srv.api.SetTaskService(fixtureLaunchService())

		rr := e.do(t, http.MethodPost, "/api/tasks",
			`{"host":"","agent":"claude","cwd":"/workspace/user/project","prompt":"Fix the flaky test","labels":["payment"]}`)
		require.Equal(t, http.StatusCreated, rr.Code, rr.Body.String())
		return rr.Body.Bytes(), nil
	}},

	// A codex task has no session ID when it starts, so its labels are held
	// until a collection finds its session (issue #264).
	"task-launch-codex": {capture: func(t *testing.T) ([]byte, map[string]string) {
		e := newAPIEnv(t)
		e.srv.api.SetTaskService(fixtureLaunchService())

		rr := e.do(t, http.MethodPost, "/api/tasks",
			`{"host":"","agent":"codex","cwd":"/workspace/user/project","prompt":"Fix the flaky test","labels":["payment"]}`)
		require.Equal(t, http.StatusCreated, rr.Code, rr.Body.String())
		return rr.Body.Bytes(), nil
	}},

	"task-resume": {capture: func(t *testing.T) ([]byte, map[string]string) {
		e := newAPIEnv(t)
		e.srv.api.SetTaskService(fixtureLaunchService())

		rr := e.do(t, http.MethodPost, "/api/tasks/resume", `{"host":"","session_id":"`+fixtureStoppedSessionID+`"}`)
		require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
		return rr.Body.Bytes(), nil
	}},

	// The board's attach (issue #283) to the waiting task's tmux session. Its
	// session ID is random, so the capture stands in for it.
	"task-attach": {capture: func(t *testing.T) ([]byte, map[string]string) {
		e := newAPIEnv(t)
		useFixtureTmuxAttach(e)

		return captureBoardSession(t, e, "/api/tasks/attach", `{"id":"local:claude:7c21e0a4"}`), nil
	}},

	// A reachable agmsg install newer than the pin preserves status and version.
	"host-agmsg": {capture: func(t *testing.T) ([]byte, map[string]string) {
		e := newAPIEnv(t)
		e.cfg.AgentBoard.Enabled = true
		root := filepath.Join(e.home, ".agents", "skills", "agmsg")
		require.NoError(t, os.MkdirAll(filepath.Join(root, "scripts"), 0700))
		require.NoError(t, os.WriteFile(filepath.Join(root, "scripts", "api.sh"), []byte("#!/bin/sh\n"), 0600))
		major, err := strconv.Atoi(strings.Split(agmsg.TestedAgmsgVersion, ".")[0])
		require.NoError(t, err)
		version := strconv.Itoa(major+1) + ".0.0\n"
		require.NoError(t, os.WriteFile(filepath.Join(root, "VERSION"), []byte(version), 0600))
		rr := e.do(t, http.MethodGet, "/api/hosts/agmsg?host=", "")
		require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
		var status struct {
			Status string `json:"status"`
		}
		require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &status))
		require.Equal(t, "newer", status.Status)
		return rr.Body.Bytes(), nil
	}},

	"host-agmsg-auto-update": {capture: func(t *testing.T) ([]byte, map[string]string) {
		e := newAPIEnv(t)
		e.cfg.AgentBoard.Enabled = true
		rr := e.do(t, http.MethodPost, "/api/hosts/agmsg/auto-update", `{"enabled":false}`)
		require.Equal(t, 200, rr.Code, rr.Body.String())
		return rr.Body.Bytes(), nil
	}},

	// The panemux host's codex permission hook (issue #396), with a
	// hooks.json it will not rewrite, so the reason is in the capture.
	"task-codex-hook": {capture: func(t *testing.T) ([]byte, map[string]string) {
		e := newAPIEnv(t)
		require.NoError(t, os.Mkdir(filepath.Join(e.home, ".codex"), 0o700))
		require.NoError(t, os.WriteFile(filepath.Join(e.home, ".codex", "hooks.json"), []byte(`{"hooks":[]}`), 0o600))

		rr := e.do(t, http.MethodGet, "/api/tasks/codex-hook?host=", "")
		require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
		return rr.Body.Bytes(), nil
	}},

	// Updating a host's codex hook by itself turned on (issue #402).
	"task-codex-hook-auto-update": {capture: func(t *testing.T) ([]byte, map[string]string) {
		e := newAPIEnv(t)
		rr := e.do(t, http.MethodPost, "/api/tasks/codex-hook/auto-update", `{"host":"","enabled":true}`)
		require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
		return rr.Body.Bytes(), nil
	}},

	// A host's tmux session name (issue #314). Its random suffix is stood in
	// for.
	"host-session-name": {capture: func(t *testing.T) ([]byte, map[string]string) {
		e := newAPIEnv(t)
		e.cfg.SSHConnections = map[string]config.SSHConnection{"build-box": {Host: "build.invalid"}}

		rr := e.do(t, http.MethodPost, "/api/hosts/session-name", `{"connection":"build-box"}`)
		require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
		var got map[string]string
		require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &got))
		require.Regexp(t, `^build-box-[0-9a-f]{8}$`, got["tmux_session"])
		return bytes.ReplaceAll(rr.Body.Bytes(), []byte(got["tmux_session"]), []byte("build-box-0123abcd")), nil
	}},

	// A host terminal (issue #314) on an ssh_tmux connection. Its session ID
	// is random, so the capture stands in for it.
	"host-terminal": {capture: func(t *testing.T) ([]byte, map[string]string) {
		e := newAPIEnv(t)
		useFixtureHostTerminal(e)

		return captureBoardSession(t, e, "/api/hosts/terminal",
			`{"connection":"build-box","type":"ssh_tmux","tmux_session":"build-box-0123abcd"}`), nil
	}},

	"auth-exchange": {capture: func(t *testing.T) ([]byte, map[string]string) {
		e := newAPIEnv(t)
		code, err := e.srv.IssueLoginCode()
		require.NoError(t, err)

		rr := e.do(t, http.MethodPost, "/api/auth/exchange", `{"code":"`+code+`"}`)
		require.Equal(t, http.StatusOK, rr.Code)
		return rr.Body.Bytes(), nil
	}},

	"session": {capture: func(t *testing.T) ([]byte, map[string]string) {
		e := newAPIEnv(t)

		rr := e.do(t, http.MethodGet, "/api/session", "")
		require.Equal(t, http.StatusOK, rr.Code)
		return rr.Body.Bytes(), nil
	}},

	"open-url": {capture: func(t *testing.T) ([]byte, map[string]string) {
		testcap.RequirePTY(t)
		e := newAPIEnv(t)
		e.createPane(t, "pane-url")

		rr := e.do(t, http.MethodPost, "/api/sessions/pane-url/open-url",
			`{"url":"http://localhost:53682/callback"}`)
		require.Equal(t, http.StatusOK, rr.Code)
		return rr.Body.Bytes(), map[string]string{e.home: fixtureHomePath}
	}},

	// A clicked path that names one file (issue #385). The fake pane's
	// working directory and the random token are stood in for.
	"preview": {capture: func(t *testing.T) ([]byte, map[string]string) {
		e := newAPIEnv(t)
		dir := fixturePreviewDir(t, e, "pane-preview")

		rr := e.do(t, http.MethodPost, "/api/sessions/pane-preview/preview", `{"path":"mockups/index.html"}`)
		require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
		var got struct {
			URL string `json:"url"`
		}
		require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &got))
		token := strings.Split(got.URL, "/")[2]
		require.Regexp(t, `^[0-9a-f]{32}$`, token)
		return rr.Body.Bytes(), map[string]string{dir: fixtureHomePath, token: "0123456789abcdef0123456789abcdef"}
	}},

	// A clicked path that two worktrees hold (issue #385).
	"preview-choose": {capture: func(t *testing.T) ([]byte, map[string]string) {
		e := newAPIEnv(t)
		dir := fixturePreviewDir(t, e, "pane-preview")

		rr := e.do(t, http.MethodPost, "/api/sessions/pane-preview/preview", `{"path":"docs/design.md"}`)
		require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
		return rr.Body.Bytes(), map[string]string{dir: fixtureHomePath}
	}},

	// A clicked localhost URL of a pane on an SSH host, relayed to a port
	// of its own (issue #387). The relay's random port is stood in for.
	"preview-url": {capture: func(t *testing.T) ([]byte, map[string]string) {
		e := newAPIEnv(t)
		dev := httptest.NewServer(http.NotFoundHandler())
		t.Cleanup(dev.Close)
		e.srv.api.SetPreviewDialer(func(session.SSHConfig) (preview.RemoteConn, error) {
			return fixturePreviewConn{addr: dev.Listener.Addr().String()}, nil
		})
		e.mgr.Add(&fixtureSSHPreviewSession{wsFakeSession: newWSFakeSession("pane-ssh")})

		rr := e.do(t, http.MethodPost, "/api/sessions/pane-ssh/preview", `{"url":"http://localhost:5173/app"}`)
		require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
		var got struct {
			URL string `json:"url"`
		}
		require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &got))
		relayed, err := url.Parse(got.URL)
		require.NoError(t, err)
		return rr.Body.Bytes(), map[string]string{":" + relayed.Port() + "/": ":49152/"}
	}},

	"board-status": {capture: func(t *testing.T) ([]byte, map[string]string) {
		e := newAPIEnv(t)
		// One pane reporting everything an agent can report, one reporting
		// only what it must, so the fixture covers both ends of a schema
		// whose fields are all optional but one.
		e.cfg.AgentBoard.Team = "panemux"
		e.cfg.SSHConnections = map[string]config.SSHConnection{"build": {}}
		e.cfg.Workspaces.Items[0].Layout = config.LayoutNode{Children: []config.LayoutChild{
			{Pane: &config.PaneConfig{ID: "pane-editor", Type: "tmux", TmuxSession: "task-7c21"}},
			{Pane: &config.PaneConfig{ID: "pane-detected", Type: "ssh", Connection: "build"}},
		}}
		e.srv.api.SetTaskService(tasks.New(tasks.Options{
			Now:      func() time.Time { return time.Date(2026, 11, 15, 2, 0, 0, 0, time.UTC) },
			RunLocal: func(context.Context, string) ([]byte, error) { return []byte(fixtureLocalTaskCollection), nil },
		}))
		_, _ = e.srv.api.TaskEventSource().CollectHostLive(context.Background(), "")
		e.cache.RecordStatus("worker@local", board.Status{State: "working"})
		e.cache.AppendMessage(board.Row{Host: "ssh:build",
			Team: "panemux",
			From: "worker",
			To:   "pane-editor@local",
			At:   time.Now()})
		e.cache.RecordStatus("pane-editor@local", board.Status{
			State:    "working",
			CWD:      "/workspace/user/project",
			Branch:   "feature/contract-fixtures",
			Repo:     "user/project",
			PRURL:    "https://example.invalid/user/project/pull/1",
			LastTool: "Edit",
			Summary:  "Adding the schema round-trip",
		})
		e.cache.RecordStatus("pane-build@local", board.Status{State: "idle"})
		e.cache.RecordParticipation("pane-editor", "local", "claude", true)
		e.cache.RecordParticipation("pane-detected", "ssh:build", "codex", false)
		e.cache.RecordParticipation("pane-shell", "local", "", false)

		rr := e.do(t, http.MethodGet, "/api/board/status", "")
		require.Equal(t, http.StatusOK, rr.Code)
		return rr.Body.Bytes(), nil
	}},

	"board-messages": {capture: func(t *testing.T) ([]byte, map[string]string) {
		e := newAPIEnv(t)
		e.cache.AppendMessage(board.Row{
			At: time.Now(), ID: "01a02760-c340-7ec7-8f18-071cce739579", Host: "local",
			Team: "panemux", From: "pane-editor", To: "pane-build",
			Body: "the build is green",
		})
		// A status row: whether a message is one is computed server-side by
		// board.IsStatusRow, and the frontend is required not to re-derive
		// it (see BoardMessageSchema's own comment), so a fixture carrying
		// only ordinary rows would leave that field's true case unproven.
		statusRow := board.Row{
			At: time.Now(), ID: "01a02760-c340-7ae0-81eb-31430e02886a", Host: "local",
			Team: "panemux", From: "pane-build", To: board.SystemID,
			Body: `{"kind":"board_status","state":"idle","summary":"waiting for review"}`,
		}
		// Asserted against board.IsStatusRow itself rather than against the
		// response body: both halves of its rule matter (addressed to
		// board.SystemID AND a body whose key is "kind", not "type"), and
		// this fixture got the second one wrong first time round, capturing
		// two ordinary rows while looking complete. Checking the row rather
		// than the JSON keeps this from also pinning the response field's
		// name — which is the contract the fixture exists to carry to the
		// frontend, and would stop there if a rename failed here first.
		_, isStatus := board.IsStatusRow(statusRow)
		require.True(t, isStatus, "the seeded row must read as a status self-report")
		e.cache.AppendMessage(statusRow)

		rr := e.do(t, http.MethodGet, "/api/board/messages", "")
		require.Equal(t, http.StatusOK, rr.Code)
		return rr.Body.Bytes(), map[string]string{e.cache.Epoch(): fixtureEpoch}
	}},

	"board-command-history": {capture: func(t *testing.T) ([]byte, map[string]string) {
		// The history is written by the Runner while it streams a query, and
		// read back by the route from the operator's own config directory —
		// so the two only meet when the Runner's HistoryPath is the path the
		// route resolves. Pointing it anywhere else would have captured the
		// empty-list shape and quietly proven nothing.
		e := newAPIEnv(t)
		runQueryThroughWS(t, e.home)

		rr := e.do(t, http.MethodGet, "/api/board/command/history", "")
		require.Equal(t, http.StatusOK, rr.Code)
		return rr.Body.Bytes(), nil
	}},

	"ws-control-frames": {capture: func(t *testing.T) ([]byte, map[string]string) {
		return captureWSControlFrames(t), nil
	}},

	"ws-board-command-frames": {capture: captureBoardCommandFrames},

	"ws-task-events-frames": {capture: captureTaskEventFrames},
}

// fixtureStoppedSessionID is the stopped session fixtureLaunchService's
// panemux host lists, which the task-resume capture resumes.
const fixtureStoppedSessionID = "5d7e3a90-1b2c-4d3e-8f40-51627384a5b6"

// fixtureLaunchService is a task service whose panemux host lists one
// stopped session and accepts every launch, with a fixed random source so
// the minted session ID is the same on every capture.
// useFixtureTmuxAttach makes e's board attaches collect
// fixtureLocalTaskCollection and attach a fake session instead of tmux.
func useFixtureTmuxAttach(e *apiEnv) {
	e.srv.api.SetTaskService(tasks.New(tasks.Options{
		RunLocal: func(context.Context, string) ([]byte, error) { return []byte(fixtureLocalTaskCollection), nil },
	}))
	e.srv.api.SetTmuxAttachFactory(func(id, _, _, _ string, _ map[string]config.SSHConnection) (session.Session, error) {
		return newWSFakeSession(id), nil
	})
}

// captureBoardSession posts body to path, which opens a board session, and
// returns the response with its random session ID stood in for.
func captureBoardSession(t *testing.T, e *apiEnv, path, body string) []byte {
	t.Helper()
	rr := e.do(t, http.MethodPost, path, body)
	require.Equal(t, http.StatusCreated, rr.Code, rr.Body.String())
	var got map[string]string
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &got))
	require.True(t, strings.HasPrefix(got["session_id"], "board-"), got["session_id"])
	return bytes.ReplaceAll(rr.Body.Bytes(), []byte(got["session_id"]), []byte("board-0123456789abcdef"))
}

// useFixtureHostTerminal gives e the ssh connection "build-box" and makes its
// host terminals fake sessions instead of ssh connections.
func useFixtureHostTerminal(e *apiEnv) {
	e.cfg.SSHConnections = map[string]config.SSHConnection{"build-box": {Host: "build.invalid"}}
	e.srv.api.SetSessionFactory(
		func(pane *config.PaneConfig, _ map[string]config.SSHConnection) (session.Session, error) {
			return newWSFakeSession(pane.ID), nil
		})
}

func fixtureLaunchService() *tasks.Service {
	return tasks.New(tasks.Options{
		Rand: strings.NewReader(strings.Repeat("panemux-contract", 8)),
		RunLocal: func(_ context.Context, script string) ([]byte, error) {
			if strings.Contains(script, "::panemux-launch") {
				return []byte("::panemux-launch ok\n"), nil
			}
			return []byte("::panemux-tasks v2\n::now 1790000000\n" +
				"::section claude/state\n::section codex/open\n::section codex/permission\n::section ps\n::section tmux\n" +
				"::section cwd\n::section env\n::section codex/rollouts\n::section claude/transcripts\n" +
				"1789999000\t" + fixtureStoppedSessionID + ".jsonl\t\"cwd\":\"/workspace/user/project\"\n::end\n"), nil
		},
	})
}

// fixtureLocalTaskCollection is one of every task shape the panemux host can
// report: waiting inside an attachable tmux session, busy outside tmux in the
// pane its environment names, a codex process that has no session yet, a
// codex session at work in a tmux session, a state file that cannot be read
// (its claude process is listed by its pid) and one whose name carries no
// pid, and a stopped claude session and codex session.
const fixtureLocalTaskCollection = `::panemux-tasks v2
::now 1790000000
::section claude/state
::file 101.json
` + `{"pid":101,"sessionId":"7c21e0a4","version":"2.1.0","cwd":"/workspace/user/panemux","status":"waiting",` +
	`"waitingFor":"input needed","statusUpdatedAt":1789999820000,"startedAt":1789997300000}
::file 102.json
` + `{"pid":102,"sessionId":"b41f9d20","cwd":"/workspace/user/panemux-docs","status":"busy",` +
	`"statusUpdatedAt":1789998920000,"startedAt":1789996400000}
::file 103.json
{"pid":
::file legacy.json
{"pid":"108"}
::section ps
100 1 -zsh
101 100 claude
102 1 claude
103 1 claude
104 1 codex
106 1 -bash
105 106 codex -c check_for_update_on_startup=false
107 1 /workspace/user/.codex/packages/app-server-daemon/bin/codex app-server --listen unix:// --managed-daemon
::section tmux
100 task-7c21
106 task-5ebcc524
::section cwd
104 /workspace/user/sample-api
::section env
102 pane-1790000000000-a1b2c
103 pane-1790000000000-d3e4f
::section claude/transcripts
1789999900	7c21e0a4.jsonl	"cwd":"/workspace/user/panemux"	2048
1789989200	55f0c2b8.jsonl	"cwd":"/workspace/user/service-b"	4096
` + fixtureCodexRows + `::end
`

// fixtureCodexRows is the codex part of fixtureLocalTaskCollection: pid 104
// holds no rollout, pid 105 is at work in a session, codex's shared daemon
// (pid 107) runs a TUI session, and one more session is stopped.
const fixtureCodexRows = "::section codex/open\n" +
	"104\t00:40\n" +
	"105\t10:00\n" +
	"105\t10:00\t1789999950 4096\tinProgress 1789999700\t" +
	`{"timestamp":"2026-09-21T23:48:20.000Z","type":"event_msg","payload":{"type":"task_started"}}` + "\t" +
	`{"timestamp":"2026-09-21T23:52:30.000Z","type":"response_item",` +
	`"payload":{"type":"function_call","id":"fc_1","name":"exec_command"}` + "\t" +
	`"cwd":"/workspace/user/sample-web"` + "\t" + `"originator":"codex-tui"` + "\t" +
	"/workspace/user/.codex/sessions/2026/09/21/" + fixtureCodexRollout + "\n" +
	"107\t2-00:00:00\n" +
	"107\t2-00:00:00\t1789999000 1024\tcompleted 1789998000\t\t\t" + `"cwd":"/workspace/user/sample-cli"` + "\t" +
	`"originator":"codex-tui"` + "\t/workspace/user/.codex/sessions/2026/09/21/rollout-2026-09-21T20-00-00-" +
	fixtureDaemonCodexSessionID + ".jsonl\n" +
	"::section codex/permission\n" +
	"::section codex/rollouts\n" +
	"1789999950\t4096\t" + fixtureCodexRollout + "\t" +
	`"cwd":"/workspace/user/sample-web"` + "\t" + `"originator":"codex-tui"` + "\n" +
	"1789980000\t2048\trollout-2026-09-21T18-00-00-" + fixtureStoppedCodexSessionID + ".jsonl\t" +
	`"cwd":"/workspace/user/sample-api"` + "\t" + `"originator":"codex-tui"` + "\n"

const fixtureCodexRollout = "rollout-2026-09-21T23-43-20-" + fixtureCodexSessionID + ".jsonl"

// The codex sessions in fixtureLocalTaskCollection: one at work, one
// stopped.
const (
	fixtureCodexSessionID        = "01a0e2b9-d054-7cc2-9278-a5e25ebcc524"
	fixtureStoppedCodexSessionID = "01a0e2bc-bdf9-71b2-867a-df8302180efe"
	fixtureDaemonCodexSessionID  = "01a0e2bd-ce26-7d81-a280-90c4de0d0046"
)

// fixtureTranscript is a conversation log as the fetch script prints it: one
// instruction and one reply.
func fixtureTranscript(instruction, reply string) []byte {
	body := `{"type":"user","message":{"role":"user","content":` + strconv.Quote(instruction) + `}}` + "\n" +
		`{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":` +
		strconv.Quote(reply) + `}]}}` + "\n"
	return []byte("::panemux-transcript v1 " + strconv.Itoa(len(body)) + "\n" + body + "\n::end\n")
}

// fixtureSummarize stands in for claude: a conversation that says it is
// released has nothing left, which makes it a done candidate.
func fixtureSummarize(_ context.Context, excerpt string) (tasks.Summary, error) {
	if strings.Contains(excerpt, "Released.") {
		return tasks.Summary{Text: "service-b was released.", Remaining: []string{}}, nil
	}
	return tasks.Summary{
		Text:      "Adding task summaries to the dashboard.",
		Remaining: []string{"Update the docs", "Run make check"},
	}, nil
}

// fixtureTaskConn is the build-box connection: one idle session in a tmux
// session whose name a pane cannot attach to, in a repository whose branch is
// left empty so that no ` + "`gh pr view`" + ` runs — the capture must not reach
// the network. pr_url, pr_number and branch are therefore declared gaps in
// frontend/src/schemas/contract.test.ts.
type fixtureTaskConn struct{}

// fixtureProbeHeader starts the agent probe script, which a host answers
// with which agent CLIs it has.
const fixtureProbeHeader = "::panemux-probe v1"

func (fixtureTaskConn) Run(_ context.Context, _ string, stdin io.Reader) ([]byte, error) {
	if stdin != nil {
		if script, err := io.ReadAll(stdin); err == nil && strings.Contains(string(script), fixtureProbeHeader) {
			// The build box has claude but not codex (issue #376).
			return []byte(fixtureProbeHeader + "\ncli claude found\ncli codex missing\n::end\n"), nil
		}
	}
	return []byte(`::panemux-tasks v2
::now 1790000000
::section claude/state
::file 3120.json
` + `{"pid":3120,"sessionId":"3d7702fe","cwd":"/remote/home/demo/infra","status":"idle",` +
		`"statusUpdatedAt":1789999280000,"startedAt":1789989200000}
::file 3130.json
{"pid":3130,"sessionId":"session 2"}
::section ps
3100 1 bash
3120 3100 claude
3130 3100 claude
::section tmux
3100 my work
::section cwd
::section env
::section codex/open
::section codex/permission
::section claude/transcripts
::section codex/rollouts
::end
`), nil
}

func (fixtureTaskConn) InspectGitContext(_ context.Context, cwd string) (session.GitContext, error) {
	return session.GitContext{Root: cwd, Repo: "infra", OriginURL: "https://github.com/example-org/infra.git"}, nil
}

func (fixtureTaskConn) Close() error { return nil }

func (fixtureTaskConn) Ping(context.Context) error { return nil }

// sortJSONArrayByID orders a JSON array of objects by their "id".
//
// The elements stay json.RawMessage and are never decoded into a struct. That
// is the whole point: decoding into a typed value and re-encoding would drop
// any key the struct does not name, so a Go field added to the response would
// vanish from the fixture — silently deleting the contract this file exists to
// carry. (internal/api's sessionInfo is unexported anyway, so there is no
// struct here to decode into.)
func sortJSONArrayByID(t *testing.T, body []byte) []byte {
	t.Helper()

	var rows []json.RawMessage
	require.NoError(t, json.Unmarshal(body, &rows))

	sort.SliceStable(rows, func(i, j int) bool { return rawJSONID(t, rows[i]) < rawJSONID(t, rows[j]) })

	out, err := json.Marshal(rows)
	require.NoError(t, err)
	return out
}

func rawJSONID(t *testing.T, row json.RawMessage) string {
	t.Helper()

	var probe struct {
		ID string `json:"id"`
	}
	require.NoError(t, json.Unmarshal(row, &probe))
	return probe.ID
}

// seedRichLayout replaces the starting single-pane layout with one that
// exercises every field PaneConfigSchema and LayoutChildSchema allow: a
// nested split, all four pane types' distinguishing fields, the optional
// per-pane header/status-bar overrides, and agent_board. A fixture built
// from the default layout would validate a schema against three fields and
// report the contract as covered.
func seedRichLayout(cfg *config.Config) {
	enabled := true
	hidden := false

	cfg.Workspaces.Items[0].Layout = config.LayoutNode{
		Direction: "horizontal",
		Children: []config.LayoutChild{
			{
				Size: 40,
				Pane: &config.PaneConfig{
					ID: "pane-editor", Type: "local", Shell: "/bin/sh",
					Cwd: "/workspace/user/project", Title: "Editor",
					ShowHeader: &enabled, ShowStatusBar: &hidden,
				},
			},
			{
				Size:      60,
				Direction: "vertical",
				Children: []config.LayoutChild{
					{Size: 50, Pane: &config.PaneConfig{
						ID: "pane-build", Type: "ssh", Connection: "build-box",
						Cwd: "/remote/home/demo", Title: "Build",
					}},
					{Size: 50, Pane: &config.PaneConfig{
						ID: "pane-logs", Type: "ssh_tmux", Connection: "build-box",
						TmuxSession: "logs", Title: "Logs",
					}},
				},
			},
		},
	}
	// Two more workspaces, each pinning one half of what #198 settled about a
	// root `pane`.
	//
	// `scratch` is the `{pane, children}` shape. normalizeLayoutNode relocates
	// a root pane only when the node has no children, so this one reaches the
	// wire exactly as written — which is why LayoutNodeSchema still declares
	// `pane`, and why renaming its json tag has to fail something. Every
	// optional key is set, so this occurrence of PaneConfigSchema covers them
	// at this path too: the frontend's optional-field walk tracks a path, not
	// a schema, so a sparse pane here would report nine gaps that are already
	// covered one level down.
	cfg.Workspaces.Items = append(cfg.Workspaces.Items, config.WorkspaceConfig{
		ID:    "scratch",
		Title: "Scratch",
		Layout: config.LayoutNode{
			Direction: "horizontal",
			Pane: &config.PaneConfig{
				ID: "pane-scratch", Type: "tmux", TmuxSession: "scratch", Title: "Scratch",
				Shell: "/bin/sh", Cwd: "/workspace/user/project", Connection: "build-box",
				ShowHeader: &enabled, ShowStatusBar: &hidden,
			},
			Children: []config.LayoutChild{
				{Size: 100, Pane: &config.PaneConfig{ID: "pane-scratch", Type: "tmux", TmuxSession: "scratch"}},
			},
		},
	})

	// `solo` is the other half: a hand-written pane-only root, the shape #198
	// was filed about. It is seeded unmigrated and captured after
	// WorkspacesView normalizes it, so the fixture holds the migration's
	// output — a root with no `pane`, a filled-in direction, and the pane in
	// the single child it means. Seeding the already-migrated shape instead
	// would capture the same bytes while proving nothing about the migration.
	cfg.Workspaces.Items = append(cfg.Workspaces.Items, config.WorkspaceConfig{
		ID:    "solo",
		Title: "Solo",
		Layout: config.LayoutNode{
			Pane: &config.PaneConfig{ID: "pane-solo", Type: "local", Title: "Solo"},
		},
	})
}

// runQueryThroughWS drives one full command center query over
// /ws/board/command, with the Runner persisting into the same history file
// GET /api/board/command/history reads. home must be the HOME the caller
// already set, since that is what DefaultHistoryFilePath resolves against.
func runQueryThroughWS(t *testing.T, home string) {
	t.Helper()

	historyPath, err := commandcenter.DefaultHistoryFilePath()
	require.NoError(t, err)
	require.Contains(t, historyPath, home,
		"the history file must resolve inside the test's own HOME, never the developer's")

	e := newWSEnvIn(t, home, newFixtureRunnerAt(t, fixtureClaudeScript(t, ""), historyPath))
	conn, _ := e.dial(t, "/ws/board/command", integrationToken)
	require.NotNil(t, conn)

	require.NoError(t, conn.WriteMessage(websocket.TextMessage, []byte(`{"prompt":"which panes are working?"}`)))
	require.Equal(t, "line", readControl(t, conn)["type"])
	require.Equal(t, "done", readControl(t, conn)["type"])
}

// captureWSControlFrames returns every JSON control frame one pane's
// lifetime produces over /ws/{sessionID}, in order: the connect status, the
// replay bracket around buffered output, pause/resume acknowledgements and
// the resumed replay, and the final status the dashboard
// learns a pane exited from.
func captureWSControlFrames(t *testing.T) []byte {
	t.Helper()

	e := newWSEnv(t, nil)
	sess := e.addFakePane(t, "pane-editor")

	sess.out <- []byte("prompt$ ")
	e.waitForBufferedOutput(t, "pane-editor")

	conn, _ := e.dial(t, "/ws/pane-editor")
	require.NotNil(t, conn)

	frames := []json.RawMessage{
		readRawControl(t, conn), // status: connected
		readRawControl(t, conn), // replay: start
	}
	msgType, _ := readFrame(t, conn) // the replayed output itself, binary
	require.Equal(t, websocket.BinaryMessage, msgType)
	frames = append(frames, readRawControl(t, conn)) // replay: end

	for _, control := range []string{"pause", "resume"} {
		require.NoError(t, conn.WriteJSON(map[string]string{"type": control}))
		ack := readRawControl(t, conn)
		require.JSONEq(t, `{"type":"`+control+`"}`, string(ack))
		frames = append(frames, ack)
	}
	frames = append(frames, readRawControl(t, conn)) // replay: start after resume
	msgType, _ = readFrame(t, conn)
	require.Equal(t, websocket.BinaryMessage, msgType)
	frames = append(frames, readRawControl(t, conn)) // replay: end

	sess.state = session.StateExited
	require.NoError(t, sess.Close())
	frames = append(frames, readRawControl(t, conn)) // status: exited

	out, err := json.Marshal(frames)
	require.NoError(t, err)
	return out
}

// captureBoardCommandFrames returns one of every server->client frame
// /ws/board/command emits: error, busy, line and done — plus the second shape
// `done` has, the one carrying `warnings`. The gate file is what makes `busy`
// reachable without a timing assumption — see
// TestWSIntegration_BoardCommandRoute_SecondConcurrentQueryIsBusy.
//
// The warning-bearing `done` needs a second connection because it needs a
// second Runner: `warnings` is only populated when that Runner's own history
// write fails, and the first one's has to succeed for the plain `done` above
// it. Capturing both is what keeps the optional field from being declared
// unexercised in frontend/src/schemas/contract.test.ts — a `warnings` key no
// capture ever populates would prove nothing about whether Go emits it.
func captureBoardCommandFrames(t *testing.T) ([]byte, map[string]string) {
	t.Helper()

	dir := t.TempDir()
	started := filepath.Join(dir, "started")
	release := filepath.Join(dir, "release")
	gate := "touch " + shellQuote(started) + "\n" +
		"while [ ! -f " + shellQuote(release) + " ]; do sleep 0.02; done\n"

	e := newWSEnv(t, newFixtureRunner(t, fixtureClaudeScript(t, gate)))
	first, _ := e.dial(t, "/ws/board/command", integrationToken)
	require.NotNil(t, first)
	second, _ := e.dial(t, "/ws/board/command", integrationToken)
	require.NotNil(t, second)

	require.NoError(t, second.WriteMessage(websocket.TextMessage, []byte("{not json")))
	frames := []json.RawMessage{readRawControl(t, second)} // error

	require.NoError(t, first.WriteMessage(websocket.TextMessage, []byte(`{"prompt":"which panes are working?"}`)))
	require.Eventually(t, func() bool {
		_, err := os.Stat(started)
		return err == nil
	}, wsReadTimeout, 10*time.Millisecond, "the first query's subprocess never started")

	require.NoError(t, second.WriteMessage(websocket.TextMessage, []byte(`{"prompt":"the impatient one"}`)))
	frames = append(frames, readRawControl(t, second)) // busy

	require.NoError(t, os.WriteFile(release, nil, 0o600))
	frames = append(frames,
		readRawControl(t, first), // line
		readRawControl(t, first), // done
	)

	warningFrame, brokenDir := captureBoardCommandDoneWithWarnings(t)
	frames = append(frames, warningFrame) // done, carrying a warning

	out, err := json.Marshal(frames)
	require.NoError(t, err)
	return out, map[string]string{brokenDir: fixtureHomePath}
}

// captureBoardCommandDoneWithWarnings runs one query whose history write
// cannot succeed, and returns the `done` frame it produced plus the temp
// directory that appears inside the warning text, for the caller to normalize
// away. A failed history write does not fail the turn — see #214 and
// commandcenter.Event's doc comment — so what the client receives is still a
// single terminal `done`, with the failure attached to it.
func captureBoardCommandDoneWithWarnings(t *testing.T) (json.RawMessage, string) {
	t.Helper()

	dir := t.TempDir()
	notADir := filepath.Join(dir, "notadir")
	require.NoError(t, os.WriteFile(notADir, []byte("not a directory\n"), 0o600))
	mcpPath := filepath.Join(dir, "mcp.json")
	require.NoError(t, os.WriteFile(mcpPath, []byte(`{"mcpServers":{}}`), 0o600))

	runner := commandcenter.NewRunner(commandcenter.RunnerConfig{
		ClaudeBin:    fixtureClaudeScript(t, ""),
		SessionPath:  filepath.Join(dir, "session.json"),
		HistoryPath:  filepath.Join(notADir, "history.jsonl"),
		AllowedTools: commandcenter.AllowedTools(),
		BuildMCPConfig: func() (string, func(), error) {
			return mcpPath, func() {}, nil
		},
	})

	e := newWSEnv(t, runner)
	conn, _ := e.dial(t, "/ws/board/command", integrationToken)
	require.NotNil(t, conn)

	require.NoError(t, conn.WriteMessage(websocket.TextMessage, []byte(`{"prompt":"which panes are working?"}`)))
	readRawControl(t, conn) // line
	frame := readRawControl(t, conn)

	// readRawControl returns whatever text frame arrived next, so without this
	// the only thing claiming the returned frame is the warning-bearing `done`
	// is the comment above the caller. A Runner that errored earlier — a
	// BuildMCPConfig or LoadSessionFile failure, a fixtureClaudeScript that
	// grew a second stream-json line — would write an `error` frame into the
	// slot the fixture documents as `done`, with the Go suite green because it
	// asserts nothing about these bytes. The same gap hides the regression this
	// capture exists to catch: Go silently dropping `warnings` writes a second
	// plain `{"type":"done"}` here and surfaces one suite and one language away,
	// as an unexercised optional in frontend/src/schemas/contract.test.ts.
	//
	// Decoded rather than substring-matched, so that `warnings` present but
	// empty fails too — `omitempty` is the only reason that shape cannot reach
	// the wire today, and it is one struct-tag edit away from being able to.
	var decoded struct {
		Type     string   `json:"type"`
		Warnings []string `json:"warnings"`
	}
	require.NoError(t, json.Unmarshal(frame, &decoded))
	require.Equal(t, "done", decoded.Type,
		"the terminal frame must be done, not an error from an earlier arm")
	require.NotEmpty(t, decoded.Warnings,
		"the whole point of this capture is the populated optional; see #214")
	return frame, dir
}

// readRawControl reads one text frame and returns it byte for byte, so the
// fixture records what the server wrote rather than a re-encoding of it.
func readRawControl(t *testing.T, conn *websocket.Conn) json.RawMessage {
	t.Helper()

	// The deadline is this function's own, not inherited. captureWSControlFrames
	// happens to survive without it — its one readFrame call sets an absolute
	// deadline the later reads reuse — but that is an accident of frame order,
	// and captureBoardCommandFrames never calls readFrame at all. Without this,
	// a regression that stops one of the four board-command frames being emitted
	// blocks here forever and the package dies on its own 10-minute timeout with
	// a goroutine dump, instead of failing in 5s naming the missing frame.
	require.NoError(t, conn.SetReadDeadline(time.Now().Add(wsReadTimeout)))
	msgType, data, err := conn.ReadMessage()
	require.NoError(t, err)
	require.Equal(t, websocket.TextMessage, msgType)
	return append(json.RawMessage(nil), data...)
}

// newFixtureRunnerAt is newFixtureRunner with the history file placed
// somewhere the caller chooses.
func newFixtureRunnerAt(t *testing.T, claudeBin, historyPath string) *commandcenter.Runner {
	t.Helper()

	dir := t.TempDir()
	mcpPath := filepath.Join(dir, "mcp.json")
	require.NoError(t, os.WriteFile(mcpPath, []byte(`{"mcpServers":{}}`), 0o600))
	require.NoError(t, os.MkdirAll(filepath.Dir(historyPath), 0o750))

	return commandcenter.NewRunner(commandcenter.RunnerConfig{
		ClaudeBin:    claudeBin,
		SessionPath:  filepath.Join(dir, "session.json"),
		HistoryPath:  historyPath,
		AllowedTools: commandcenter.AllowedTools(),
		BuildMCPConfig: func() (string, func(), error) {
			return mcpPath, func() {}, nil
		},
	})
}

// fixtureAgentTasksFixture is the fixture only the panemux_fixture_agent run
// writes (TestAPIContractFixtures_FixtureAgent, issue #377): this run's
// captures cannot hold the fixture agent, which no shipped build registers.
const fixtureAgentTasksFixture = "tasks-fixture-agent"

// TestAPIContractFixtures captures every fixture and writes it to disk. It is
// a generator, not an assertion about the previous run's output — see this
// file's header for why failing on drift would defeat the gate.
func TestAPIContractFixtures(t *testing.T) {
	require.NoError(t, os.MkdirAll(contractFixtureDir, 0o750))

	for name, fixture := range contractFixtures {
		t.Run(name, func(t *testing.T) {
			body, literals := fixture.capture(t)
			writeContractFixture(t, name, body, literals)
		})
	}
}

// Every capture must produce the same bytes every time. Nothing else can see
// this: the files are rewritten rather than diffed (D10), so a capture whose
// order wobbles succeeds silently and leaves a modified file behind for the
// next `git status` to attribute to whatever branch happened to run the suite.
// That is how `sessions` shipped map-ordered — GetSessions ranges over
// session.Manager's map, and Go randomizes that.
//
// Repetition is the detector, and its strength is worth measuring rather than
// assuming — the obvious estimate is wrong. Go does not hand out uniform
// permutations: it randomizes the starting *offset* within a bucket, so for a
// two-entry map one order comes up about seven times out of eight (measured:
// 87.6% / 12.4% over 100k iterations). n runs therefore agree by luck with
// probability ~0.876^n, not 0.5^n — at the first draft's 5 runs this caught
// the real `sessions` bug only 6 times in 12, where the uniform model
// predicted 19 in 20. At the 20 runs below it caught the same bug 18
// times in 20.
//
// So this narrows the window; it does not close it, and it is not what makes
// `sessions` correct — sorting the capture is. This is the net for the *next*
// map-ordered capture somebody adds.
func TestAPIContractFixtures_AreDeterministic(t *testing.T) {
	const runs = 20

	for name, fixture := range contractFixtures {
		t.Run(name, func(t *testing.T) {
			body, literals := fixture.capture(t)
			want := normalizedFixtureBytes(t, body, literals)

			for i := 1; i < runs; i++ {
				body, literals = fixture.capture(t)
				require.Equal(t, string(want), string(normalizedFixtureBytes(t, body, literals)),
					"capture %d of %d differs from the first; a map iteration order reached the fixture",
					i+1, runs)
			}
		})
	}
}

// The fixture directory must hold exactly the files the table names. A
// renamed capture would otherwise leave its old output behind, and the
// frontend would keep parsing a file nothing regenerates — a passing test
// over a contract that no longer exists.
//
// This one genuinely is about the directory rather than about content, so
// reading disk is right. It does depend on TestAPIContractFixtures having
// written it — `go test` runs a file's tests in declaration order, and that
// one is declared above — which is stated here because nothing enforces it:
// run under -shuffle=on, or alone via -run, a stray file from a rename would
// still be reported, but a *missing* one would only mean nobody generated it
// yet. That is the weaker half, and it is the half the frontend's own
// "reads every fixture the Go side captured" check covers from the other side.
//
//efficacy:exempt the panemux_fixture_agent run writes tasks-fixture-agent, which a revert leaves in place
func TestAPIContractFixtures_DirectoryHasNoStrayFiles(t *testing.T) {
	entries, err := os.ReadDir(contractFixtureDir)
	require.NoError(t, err)

	var found []string
	for _, entry := range entries {
		if filepath.Ext(entry.Name()) != ".json" {
			continue // README.md
		}
		found = append(found, strings.TrimSuffix(entry.Name(), ".json"))
	}
	sort.Strings(found)

	want := make([]string, 0, len(contractFixtures)+1)
	for name := range contractFixtures {
		want = append(want, name)
	}
	want = append(want, fixtureAgentTasksFixture)
	sort.Strings(want)

	assert.Equal(t, want, found,
		"every .json in %s must be produced by contractFixtures, and vice versa", contractFixtureDir)
}

// writeContractFixture normalizes and writes one captured response.
func writeContractFixture(t *testing.T, name string, body []byte, literals map[string]string) {
	t.Helper()

	out := normalizedFixtureBytes(t, body, literals)
	path := filepath.Join(contractFixtureDir, name+".json")
	require.NoError(t, os.WriteFile(path, append(out, '\n'), 0o600))
}

// normalizedFixtureBytes is exactly what lands on disk, minus the write — so
// the determinism check above compares what a reader would actually see rather
// than a separate rendering of it.
func normalizedFixtureBytes(t *testing.T, body []byte, literals map[string]string) []byte {
	t.Helper()

	decoder := json.NewDecoder(strings.NewReader(string(body)))
	// Numbers stay in the exact spelling Go emitted; decoding them as
	// float64 and re-encoding would turn a large integer into exponent
	// notation that no Go handler ever wrote.
	decoder.UseNumber()

	var decoded any
	require.NoError(t, decoder.Decode(&decoded), "the captured body must be JSON: %s", body)

	out, err := json.MarshalIndent(normalizeFixtureValue(decoded, literals), "", "  ")
	require.NoError(t, err)
	return out
}

// normalizeFixtureValue walks a decoded response and rewrites the values
// listed at the top of this file. Keys, nesting and types are never touched:
// those are the contract, and rewriting them would be rewriting the thing
// under test.
func normalizeFixtureValue(v any, literals map[string]string) any {
	switch typed := v.(type) {
	case map[string]any:
		for k, child := range typed {
			typed[k] = normalizeFixtureValue(child, literals)
		}
		return typed
	case []any:
		for i, child := range typed {
			typed[i] = normalizeFixtureValue(child, literals)
		}
		return typed
	case string:
		return normalizeFixtureString(typed, literals)
	default:
		return v
	}
}

func normalizeFixtureString(s string, literals map[string]string) string {
	// Longest key first, and sorted at all because ranging a map is the same
	// randomized order the `sessions` capture was fixed for, one layer down.
	// Inert while every capture passes a single literal, and the two most
	// likely additions already overlap by prefix: newWSEnvIn substitutes both
	// the home and the cache directory, and the latter is the former plus
	// "/.cache". Replacing
	// the shorter one first rewrites the longer one's prefix and leaves it
	// unmatchable, so with placeholders that do not happen to nest the same
	// way, one run in some fraction would write a different fixture than the
	// next — landing, under D10, as a committed file that alternates between
	// two spellings.
	froms := make([]string, 0, len(literals))
	for from := range literals {
		froms = append(froms, from)
	}
	sort.Slice(froms, func(i, j int) bool {
		if len(froms[i]) != len(froms[j]) {
			return len(froms[i]) > len(froms[j])
		}
		return froms[i] < froms[j]
	})

	for _, from := range froms {
		to := literals[from]
		if from == "" || from == to {
			continue
		}
		s = strings.ReplaceAll(s, from, to)
	}
	// Checked after the literal substitutions so a temp path is not mistaken
	// for anything else first. A string only reaches here as a timestamp if
	// it parses as one in full, so an ordinary value is never rewritten.
	if _, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return fixtureTimestamp
	}
	return s
}

// The substitution order above is latent today — every capture passes one
// literal — so it is checked directly rather than through a fixture that
// cannot yet exercise it. The pair here is the one most likely to be added
// next: newWSEnvIn substitutes both the home and the cache directory, and the
// second is the first plus "/.cache". The placeholders deliberately do NOT nest the same way the
// real paths do, which is what makes the two orders give different answers —
// with nesting placeholders both orders agree by luck and the test would pass
// against the unsorted code.
func TestNormalizeFixtureString_AppliesTheMoreSpecificLiteralFirst(t *testing.T) {
	const home = "/tmp/TestSomething123/001"
	literals := map[string]string{
		home:                 "/remote/home/demo",
		home + "/.cache":     "/tmp/sample-cache",
		"/some/other/prefix": "/unused",
	}

	// Ranging the map is randomized, so a single pass could agree by chance;
	// repeating makes a regression fail rather than flake.
	for range 20 {
		assert.Equal(t, "/tmp/sample-cache", normalizeFixtureString(home+"/.cache", literals))
		assert.Equal(t, "/remote/home/demo", normalizeFixtureString(home, literals))
	}
}

// Nothing a capture produces may carry a path from the machine that captured
// it. DEVELOPMENT.md's path-sanitization rule applies to fixtures by name, and
// a normalization rule that silently stopped matching would put a developer's
// home directory into a committed file.
//
// This re-captures rather than reading the directory, and the difference is
// the whole point. Reading disk made the subject "the files already in git",
// which for the failure above is the thing under suspicion, not the reference
// — and it only saw this run's output at all because TestAPIContractFixtures
// is declared earlier in this file and `go test` runs a file's tests in
// declaration order. Nothing stated that dependency and nothing enforced it,
// so `-run TestAPIContractFixtures_ContainNoMachinePaths` — a plausible thing
// to type while iterating on a normalization rule, which is exactly when the
// rule is broken — passed in 6ms having regenerated nothing. Demonstrated by
// dropping the `directories` capture's literal: filtered run ok, full run red.
//
//efficacy:exempt its checks moved into assertNoMachinePaths unchanged, for the fixture agent's capture
func TestAPIContractFixtures_ContainNoMachinePaths(t *testing.T) {
	for name, fixture := range contractFixtures {
		t.Run(name, func(t *testing.T) {
			body, literals := fixture.capture(t)
			assertNoMachinePaths(t, name, string(normalizedFixtureBytes(t, body, literals)))
		})
	}
}

// assertNoMachinePaths fails when written, a fixture as it is written, names
// the capturing machine's home directory or one of its temp directories.
// TestAPIContractFixtures_FixtureAgent calls it on the one fixture this file's
// table does not hold.
func assertNoMachinePaths(t *testing.T, name, written string) {
	t.Helper()
	// The real machine's home directory, deliberately: this is the one check
	// whose subject IS what os.UserHomeDir answers on the capturing machine,
	// so going through homedir.Dir() would let a substitution elsewhere in the
	// package hide the very path this is looking for.
	home, err := os.UserHomeDir() //nolint:forbidigo // the capturing machine's own home is the subject
	require.NoError(t, err)

	assert.NotContains(t, written, home, "%s carries the capturing machine's home directory", name)
	// t.TempDir() names its directories after the test
	// ("/tmp/TestAPIContractFixtures.../001"), and macOS puts them
	// under /var/folders. A bare os.TempDir() check is not usable
	// here: fixtureHomePath is itself /tmp/sample-project, which is
	// the placeholder these paths are replaced *with*.
	for _, prefix := range []string{filepath.Join(os.TempDir(), "Test"), "/var/folders/"} {
		assert.NotContains(t, written, prefix, "%s carries a temp path from the capturing machine", name)
	}
}

// captureTaskEventFrames records GET /ws/tasks/events (issue #293): a
// snapshot, and each kind of task and host frame. The panemux host answers
// fixtureLocalTaskCollection first and then the same collection with its
// waiting task busy, its outside-tmux task waiting and its codex process 104
// gone; gpu-box fails to dial. The second subscriber's snapshot therefore
// carries a waiting task outside tmux.
//
// The hosts are observed concurrently, so which frame comes when, and so
// each frame's seq, differs between runs. The frames are picked by what they
// say rather than by position, and their seq is renumbered in the order they
// are recorded: a normalization of a value, like the epoch's.
func captureTaskEventFrames(t *testing.T) ([]byte, map[string]string) {
	t.Helper()

	previous := taskEventOptions
	taskEventOptions = taskevents.Options{Interval: 10 * time.Millisecond}
	t.Cleanup(func() { taskEventOptions = previous })
	e := newWSEnv(t, nil)
	var observations atomic.Int32
	later := strings.Replace(fixtureLocalTaskCollection, `"status":"waiting"`, `"status":"busy"`, 1)
	later = strings.Replace(later, `"cwd":"/workspace/user/panemux-docs","status":"busy"`,
		`"cwd":"/workspace/user/panemux-docs","status":"waiting","waitingFor":"permission"`, 1)
	later = strings.Replace(later, "104 1 codex\n", "", 1)
	e.srv.api.SetTaskService(tasks.New(tasks.Options{
		Hosts: func() []string { return []string{"gpu-box"} },
		Dial:  func(string) (tasks.Conn, error) { return nil, errors.New("dial tcp: i/o timeout") },
		RunLocal: func(context.Context, string) ([]byte, error) {
			if observations.Add(1) == 1 {
				return []byte(fixtureLocalTaskCollection), nil
			}
			return []byte(later), nil
		},
	}))

	conn, _ := e.dial(t, "/ws/tasks/events")
	require.NotNil(t, conn)
	first := readRawControl(t, conn)

	picked, epoch := pickTaskEventFrames(t, conn)

	// A second subscriber's snapshot, once every host has answered.
	second, _ := e.dial(t, "/ws/tasks/events")
	require.NotNil(t, second)
	snapshot := readRawControl(t, second)

	// A change outside observation, made through the API, as a touch frame.
	body := strings.NewReader(`{"layout":{"direction":"horizontal","children":[]}}`)
	req := httptest.NewRequest(http.MethodPut, "/api/layout", body)
	req.Host = "127.0.0.1:8080"
	req.Header.Set("Authorization", "Bearer "+integrationToken)
	rr := httptest.NewRecorder()
	e.srv.httpSrv.Handler.ServeHTTP(rr, req)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	var touch json.RawMessage
	for touch == nil {
		raw := readRawControl(t, second)
		var shape struct{ Type string }
		require.NoError(t, json.Unmarshal(raw, &shape))
		if shape.Type == "touch" {
			touch = raw
		}
	}

	frames := append([]json.RawMessage{first, snapshot}, picked...)
	frames = append(frames, touch)
	return renumberTaskEventFrames(t, frames), map[string]string{epoch: fixtureEpoch}
}

// renumberTaskEventFrames sets each frame's seq to its position, and
// returns the frames as one JSON array.
func renumberTaskEventFrames(t *testing.T, frames []json.RawMessage) []byte {
	t.Helper()
	renumbered := make([]map[string]any, len(frames))
	for i, raw := range frames {
		require.NoError(t, json.Unmarshal(raw, &renumbered[i]))
		renumbered[i]["seq"] = i
	}
	out, err := json.Marshal(renumbered)
	require.NoError(t, err)
	return out
}

// taskEventFrameShape is what pickTaskEventFrames reads of a frame to pick it.
type taskEventFrameShape struct {
	Host *struct {
		Name   string `json:"name"`
		Status string `json:"status"`
	} `json:"host"`
	Task *struct {
		ID    string `json:"id"`
		State string `json:"state"`
	} `json:"task"`
	Type      string `json:"type"`
	Epoch     string `json:"epoch"`
	Op        string `json:"op"`
	PrevState string `json:"prev_state"`
}

// pickTaskEventFrames reads conn until it has seen one frame of each kind
// captureTaskEventFrames records, and returns them in that order with the
// stream's epoch.
func pickTaskEventFrames(t *testing.T, conn *websocket.Conn) ([]json.RawMessage, string) {
	t.Helper()
	const waitingTask = "local:claude:7c21e0a4"
	const outsideTask = "local:claude:b41f9d20"
	const goneTask = "local:codex:pid-104"
	wanted := []func(f taskEventFrameShape) bool{
		func(f taskEventFrameShape) bool {
			return f.Type == "host" && f.Host.Name == "" && f.Host.Status == "ok"
		},
		func(f taskEventFrameShape) bool {
			return f.Type == "host" && f.Host.Name == "gpu-box" && f.Host.Status == "error"
		},
		func(f taskEventFrameShape) bool {
			return f.Type == "task" && f.Op == "added" && f.Task.ID == waitingTask && f.Task.State == "wait"
		},
		func(f taskEventFrameShape) bool {
			return f.Type == "task" && f.Op == "added" && f.Task.ID == outsideTask
		},
		func(f taskEventFrameShape) bool {
			return f.Type == "task" && f.Op == "changed" && f.Task.ID == waitingTask && f.PrevState == "wait"
		},
		func(f taskEventFrameShape) bool {
			return f.Type == "task" && f.Op == "removed" && f.Task.ID == goneTask
		},
	}
	picked := make([]json.RawMessage, len(wanted))
	epoch := ""
	for remaining := len(wanted); remaining > 0; {
		raw := readRawControl(t, conn)
		var f taskEventFrameShape
		require.NoError(t, json.Unmarshal(raw, &f))
		epoch = f.Epoch
		for i, match := range wanted {
			if picked[i] == nil && match(f) {
				picked[i] = raw
				remaining--
			}
		}
	}
	return picked, epoch
}

func fixtureCodexTranscript() []byte {
	body := `{"type":"session_meta","payload":{"id":"` + fixtureDaemonCodexSessionID + `"}}` + "\n" +
		`{"type":"response_item","payload":{"type":"message","role":"user","content":[` +
		`{"type":"input_text","text":"Add task summaries"}]}}` + "\n"
	return []byte("::panemux-transcript v1 " + strconv.Itoa(len(body)) + "\n" + body + "\n::end\n")
}

// fixturePreviewDir registers a fake local pane working in a fresh directory
// that holds mockups/index.html and docs/design.md, with a second worktree,
// <dir>/worktree, holding docs/design.md too.
func fixturePreviewDir(t *testing.T, e *apiEnv, id string) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	for _, name := range []string{"mockups/index.html", "docs/design.md", "worktree/docs/design.md"} {
		path := filepath.Join(dir, filepath.FromSlash(name))
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, []byte("x"), 0o600))
	}
	e.mgr.Add(&fixturePreviewSession{
		wsFakeSession: newWSFakeSession(id), cwd: dir, worktree: filepath.Join(dir, "worktree"),
	})
	return dir
}

// fixtureSSHPreviewSession is an ssh pane made from the devbox entry.
type fixtureSSHPreviewSession struct{ *wsFakeSession }

func (s *fixtureSSHPreviewSession) Type() session.Type     { return session.TypeSSH }
func (s *fixtureSSHPreviewSession) ConnectionName() string { return "devbox" }
func (s *fixtureSSHPreviewSession) PreviewSSHConfig() session.SSHConfig {
	return session.SSHConfig{Host: "devbox.example.invalid", User: "demo", ConnectionName: "devbox"}
}

// fixturePreviewConn is the preview's connection to devbox: its loopback
// dials reach addr on this machine.
type fixturePreviewConn struct{ addr string }

func (c fixturePreviewConn) Dial(ctx context.Context, _ string) (net.Conn, error) {
	var d net.Dialer
	return d.DialContext(ctx, "tcp", c.addr)
}
func (fixturePreviewConn) SFTP() *sftp.Client         { return nil }
func (fixturePreviewConn) Done() <-chan struct{}      { return nil }
func (fixturePreviewConn) Ping(context.Context) error { return nil }
func (fixturePreviewConn) LastRead() time.Time        { return time.Now() }
func (fixturePreviewConn) Close() error               { return nil }

type fixturePreviewSession struct {
	*wsFakeSession
	cwd, worktree string
}

func (s *fixturePreviewSession) GetCWD() (string, error) { return s.cwd, nil }

func (s *fixturePreviewSession) GetActiveWorkdirs() ([]string, error) {
	return []string{s.worktree}, nil
}
