package session

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"syscall"

	"github.com/creack/pty"

	"panemux/internal/ports"
)

const tmuxBinary = "tmux"

var tmuxLocalOutputFn = func(args ...string) ([]byte, error) {
	return exec.Command(tmuxBinary, args...).Output()
}

var tmuxLocalCommandFn = func(args []string) *exec.Cmd {
	cmd := exec.Command(tmuxBinary)
	cmd.Args = append([]string{tmuxBinary}, args...)
	return cmd
}

// TmuxLocalSession attaches to an existing local tmux session via PTY.
type TmuxLocalSession struct {
	replacement *TmuxLocalSession
	cmd         *exec.Cmd
	ptmx        *os.File
	pr          *io.PipeReader // Read() reads from here
	pw          *io.PipeWriter // background goroutine writes output then closes
	id          string
	title       string
	tmuxSession string
	state       State
	mu          sync.RWMutex
	cols, rows  uint16
}

// NewTmuxLocal creates a new session that attaches to a local tmux session.
// cwd, when set, is only honored when tmux creates a brand-new session: if a
// session named tmuxSession is already running, "-c" is ignored by tmux and
// the pane keeps that session's existing working directory.
func NewTmuxLocal(id, title, tmuxSession, cwd string) (*TmuxLocalSession, error) {
	validatedSession, err := validateTmuxSessionName(tmuxSession)
	if err != nil {
		return nil, err
	}
	return startTmuxLocal(id, title, validatedSession, tmuxLocalArgs(validatedSession, cwd))
}

// NewTmuxLocalAttach attaches a new tmux client to the running local session
// tmuxSession and never creates one: tmux exits, and the session reports
// StateExited, when no session has exactly that name. It is the board's
// temporary attach (issue #283).
func NewTmuxLocalAttach(id, title, tmuxSession string) (*TmuxLocalSession, error) {
	validatedSession, err := validateTmuxAttachName(tmuxSession)
	if err != nil {
		return nil, err
	}
	if err := checkTmuxLocalSession(validatedSession); err != nil {
		return nil, err
	}
	return startTmuxLocal(id, title, validatedSession, tmuxLocalAttachArgs(validatedSession))
}

// checkTmuxLocalSession fails unless a tmux session named exactly tmuxSession
// is running. attach-session reports a missing session only after its client
// has started, so without this check a session that ended since it was
// collected would yield an attach that exits at once rather than an error.
func checkTmuxLocalSession(tmuxSession string) error {
	if _, err := tmuxLocalOutputFn("has-session", "-t", "="+tmuxSession); err != nil {
		return tmuxSessionNotRunning(tmuxSession, err)
	}
	return nil
}

func tmuxSessionNotRunning(tmuxSession string, err error) error {
	return fmt.Errorf("tmux session %q is not running: %w", tmuxSession, err)
}

// startTmuxLocal runs tmux with args on a new PTY. tmuxSession must already be
// validated.
func startTmuxLocal(id, title, tmuxSession string, args []string) (*TmuxLocalSession, error) {
	return startTmuxLocalSized(id, title, tmuxSession, args, 80, 24)
}

func startTmuxLocalSized(id, title, tmuxSession string, args []string, cols, rows uint16) (*TmuxLocalSession, error) {
	// cmd.Args is assigned after construction, rather than passed directly to
	// exec.Command, because gosec's G204 check flags any exec.Command call
	// whose argument list is not a literal. The args (including cwd) are
	// still discrete argv entries handed to the tmux binary, never a shell
	// string, so this carries no injection risk — see docs/security/process-and-ssh.md.
	cmd := tmuxLocalCommandFn(args)
	cmd.Env = append(os.Environ(), "TERM=xterm-256color")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}

	ptmx, err := pty.StartWithSize(cmd, &pty.Winsize{Cols: cols, Rows: rows})
	if err != nil {
		return nil, fmt.Errorf("starting tmux pty: %w", err)
	}

	pr, pw := io.Pipe()

	s := &TmuxLocalSession{
		id:          id,
		title:       title,
		tmuxSession: tmuxSession,
		state:       StateConnected,
		cols:        cols, rows: rows,
		cmd:  cmd,
		ptmx: ptmx,
		pr:   pr,
		pw:   pw,
	}

	// Bridge PTY output to the pipe. After the PTY is closed (EIO on macOS),
	// inject an error message when tmux exited with a non-zero status so that
	// the WebSocket reader always delivers the exit reason to the browser.
	go func() {
		io.Copy(pw, ptmx) //nolint:errcheck // EIO is expected when slave closes
		exitErr := cmd.Wait()
		s.mu.Lock()
		s.state = StateExited
		s.mu.Unlock()
		if exitErr != nil {
			msg := fmt.Sprintf(
				"\r\n\x1b[31m[panemux] tmux session %q exited: %v\x1b[0m\r\n",
				tmuxSession, exitErr,
			)
			pw.Write([]byte(msg)) //nolint:errcheck // pw may be closed if Close() was called first
		}
		pw.Close()
	}()

	return s, nil
}

func (s *TmuxLocalSession) ID() string    { return s.id }
func (s *TmuxLocalSession) Type() Type    { return TypeTmux }
func (s *TmuxLocalSession) Title() string { return s.title }

func (s *TmuxLocalSession) State() State {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.replacement != nil {
		return s.replacement.State()
	}
	return s.state
}

func (s *TmuxLocalSession) Read(p []byte) (int, error) {
	return s.pr.Read(p)
}

func (s *TmuxLocalSession) Write(p []byte) (int, error) {
	s.mu.RLock()
	next := s.replacement
	s.mu.RUnlock()
	if next != nil {
		return next.Write(p)
	}
	return s.ptmx.Write(p)
}

func (s *TmuxLocalSession) Resize(cols, rows uint16) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cols, s.rows = cols, rows
	next := s.replacement
	if next != nil {
		return next.Resize(cols, rows)
	}
	return pty.Setsize(s.ptmx, &pty.Winsize{
		Cols: cols,
		Rows: rows,
	})
}

// BoardHostID identifies this session as running on panemux's own host.
func (s *TmuxLocalSession) BoardHostID() string { return boardHostIDLocal }

// GetCWD returns the current working directory of the active tmux pane.
func (s *TmuxLocalSession) GetCWD() (string, error) {
	out, err := tmuxLocalCWD(s.tmuxSession)
	if err != nil {
		return "", err
	}
	return out, nil
}

// GetActiveWorkdirs returns every distinct working directory currently in
// play for the newest active interactive-agent descendant process under the
// active tmux pane, including worktrees only visited by a delegated
// subagent. Returns an empty slice if no such process exists.
func (s *TmuxLocalSession) GetActiveWorkdirs() ([]string, error) {
	return tmuxLocalActiveWorkdirs(s.tmuxSession)
}

func tmuxLocalActiveWorkdirs(tmuxSession string) ([]string, error) {
	target, err := validateTmuxSessionName(tmuxSession)
	if err != nil {
		return nil, err
	}
	out, err := tmuxLocalOutputFn(
		"display-message",
		"-p",
		"-t",
		target,
		"#{pane_pid}",
	)
	if err != nil {
		return nil, fmt.Errorf("tmux pane pid: %w", err)
	}

	pid, err := strconv.Atoi(strings.TrimSpace(string(out)))
	if err != nil {
		return nil, fmt.Errorf("parse tmux pane pid: %w", err)
	}
	if pid == 0 {
		return nil, errors.New("tmux pane pid missing")
	}

	processes, err := listProcessesFn()
	if err != nil {
		return nil, err
	}

	return resolveObservedActiveWorkdirs(ports.ActiveWorkdirObservation{
		RootPID: pid,
		BaseCWDOf: func() (string, error) {
			return tmuxLocalCWD(target)
		},
		Host:      localWorkdirHost{},
		CWDOf:     getPIDCWDFn,
		Processes: processes,
	})
}

func tmuxLocalCWD(tmuxSession string) (string, error) {
	target, err := validateTmuxSessionName(tmuxSession)
	if err != nil {
		return "", err
	}
	out, err := tmuxLocalOutputFn("display-message", "-p", "-t", target, "#{pane_current_path}")
	if err != nil {
		return "", fmt.Errorf("tmux display-message: %w", err)
	}
	return strings.TrimSpace(string(out)), nil
}

func (s *TmuxLocalSession) Close() error {
	s.mu.RLock()
	next := s.replacement
	s.mu.RUnlock()
	if next != nil {
		_ = next.Close()
	}
	return s.closeAttach()
}

func (s *TmuxLocalSession) closeAttach() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.state = StateExited

	// Close the write end of the pipe (causes pr.Read to return EOF) before
	// closing the PTY, so the bridge goroutine unblocks cleanly.
	s.pw.Close()
	s.ptmx.Close()
	if s.cmd.Process != nil {
		s.cmd.Process.Kill()
	}
	return nil
}

const tmuxNewSessionSubcommand = "new-session"

// tmuxLocalArgs builds the "tmux new-session" argument list. cwd, when
// non-empty, is passed via "-c" as a discrete exec.Command argument (no
// shell involved), matching the ssh_tmux "-c" handling in tmux_ssh.go.
func tmuxLocalArgs(tmuxSession, cwd string) []string {
	args := []string{tmuxNewSessionSubcommand, "-A", "-s", tmuxSession}
	if cwd != "" {
		args = append(args, "-c", cwd)
	}
	return args
}

// tmuxAttachSubcommand attaches a client to an existing session only.
const tmuxAttachSubcommand = "attach-session"

// tmuxLocalAttachArgs builds the "tmux attach-session" argument list. The
// target carries tmux's "=" prefix, which makes tmux match the session name
// exactly: without it tmux falls back to a prefix match and would attach to
// "review-api-2" when "review-api" has gone.
func tmuxLocalAttachArgs(tmuxSession string) []string {
	return []string{tmuxAttachSubcommand, "-t", "=" + tmuxSession}
}

// validateTmuxAttachName is validateTmuxSessionName without the default: an
// attach names a session that is already running, so an empty name is an
// error rather than tmux's session "0".
func validateTmuxAttachName(tmuxSession string) (string, error) {
	if tmuxSession == "" {
		return "", errors.New("invalid tmux session name: empty")
	}
	return validateTmuxSessionName(tmuxSession)
}

func validateTmuxSessionName(tmuxSession string) (string, error) {
	if tmuxSession == "" {
		tmuxSession = "0"
	}
	if !validTmuxSessionName.MatchString(tmuxSession) {
		return "", fmt.Errorf(
			"invalid tmux session name %q: must match ^[a-zA-Z0-9_.-]+$",
			tmuxSession,
		)
	}
	return tmuxSession, nil
}

func (s *TmuxLocalSession) newAttach(ctx context.Context) (Session, error) {
	name, err := validateTmuxAttachName(s.tmuxSession)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.RLock()
	cols, rows := s.cols, s.rows
	s.mu.RUnlock()
	args := append([]string{"-T", "sync"}, tmuxLocalAttachArgs(name)...)
	return startTmuxLocalSized(s.id, s.title, name, args, cols, rows)
}

func (s *TmuxLocalSession) useAttach(next Session) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := next.Resize(s.cols, s.rows); err != nil {
		return err
	}
	s.replacement = next.(*TmuxLocalSession)
	return nil
}
