package ports

import (
	"iter"
	pathpkg "path"
	"strings"
)

// WorkdirPath is a file path on the host whose files pane working-directory
// resolution reads. A path is either absolute or relative to the host user's
// home directory. The host implementation owns the mechanics of turning it
// into a local filesystem path or a safely quoted remote shell argument; a
// driver only joins and passes this opaque value.
type WorkdirPath struct {
	root     string
	relative string
	base     workdirPathBase
}

type workdirPathBase uint8

const (
	workdirPathAbsolute workdirPathBase = iota
	workdirPathHome
)

// AbsoluteWorkdirPath returns an absolute host path.
func AbsoluteWorkdirPath(path string) WorkdirPath {
	return WorkdirPath{base: workdirPathAbsolute, root: path}
}

// HomeWorkdirPath returns a path below the host user's home directory. root
// is the fixed directory the driver reads (for example, an agent's state
// directory); relative is the variable path below it.
func HomeWorkdirPath(root, relative string) WorkdirPath {
	return WorkdirPath{base: workdirPathHome, root: trimSlashes(root), relative: trimSlashes(relative)}
}

func trimSlashes(path string) string {
	return strings.Trim(path, "/")
}

// Join appends elements inside the path's directory space. It uses slash
// semantics because the local and SSH hosts panemux supports are Unix-like.
func (p WorkdirPath) Join(elements ...string) WorkdirPath {
	joined := pathpkg.Join(elements...)
	if joined == "." {
		joined = ""
	}
	if p.base == workdirPathAbsolute {
		if joined == "" {
			return p
		}
		return AbsoluteWorkdirPath(pathpkg.Join(p.root, joined))
	}
	if joined == "" {
		return p
	}
	relative := p.relative
	if relative == "" {
		relative = joined
	} else {
		relative = pathpkg.Join(relative, joined)
	}
	return HomeWorkdirPath(p.root, relative)
}

// Absolute reports the path when it is absolute.
func (p WorkdirPath) Absolute() (string, bool) {
	return p.root, p.base == workdirPathAbsolute
}

// Home reports the fixed home-relative root and the variable relative path
// when the path is below the host user's home.
func (p WorkdirPath) Home() (root, relative string, ok bool) {
	return p.root, p.relative, p.base == workdirPathHome
}

// String is the logical slash-separated path used in diagnostics and cache
// keys. Home-relative paths do not expand the home directory here because a
// remote host may never reveal that directory as a local absolute path.
func (p WorkdirPath) String() string {
	if p.base == workdirPathAbsolute {
		return p.root
	}
	if p.relative == "" {
		return p.root
	}
	return p.root + "/" + p.relative
}

// WorkdirHostFile is one file a host read for working-directory resolution.
type WorkdirHostFile struct {
	Name string
	Data []byte
}

// WorkdirProcess is the part of a host process table a resolver needs.
type WorkdirProcess struct {
	PID  int
	PPID int
}

// HomeSubdirFileLookup describes a transcript-like file that may live one
// directory below a home-relative root. Root and PreferredDir are fixed or
// driver-derived path components; Filename is one validated filename. Key
// identifies the lookup for host-side negative/positive answer caching, and
// Label is the generic noun used in diagnostics.
type HomeSubdirFileLookup struct {
	Root         string
	PreferredDir string
	Filename     string
	Key          string
	Label        string
}

// WorkdirLogRead describes one cached read of an agent conversation log.
// Namespace separates one driver's cache entries from another's without the
// host knowing the driver; Label is used in diagnostics. Parse is owned by
// the driver and never crosses to the host as executable text.
type WorkdirLogRead struct {
	Parse     func([]byte) (string, error)
	Namespace string
	Label     string
	Path      WorkdirPath
	// MissingIsEmpty treats a not-yet-created log as no working directory
	// rather than an error on hosts that can distinguish that case locally.
	MissingIsEmpty bool
}

// WorkdirHost is the host-reading surface pane working-directory resolution
// uses. It exposes generic files, process data, directory listings, cached
// log reads, process-open files, and SQLite scalar reads. It deliberately has
// no agent identity or transcript-format knowledge: drivers own what paths
// and bytes mean, while the host owns local/remote mechanics and caches.
type WorkdirHost interface {
	// HostKey is the registry host identity of sessions found here ("" for
	// the panemux host).
	HostKey() string
	// ReadProcessFiles reads the files under homeRoot with extension that may
	// describe pid. A host may scan the directory or, when the format names
	// files by pid, read the one exact file as a cost saving; either is the
	// same semantic set of candidates.
	ReadProcessFiles(homeRoot, extension string, pid int) ([]WorkdirHostFile, error)
	// HomeSubdirFileDirs yields the directories that may hold lookup.Filename,
	// best first. The lookup may be lazy: a host with an expensive scan may
	// probe only when the caller rejects the first candidate.
	HomeSubdirFileDirs(lookup HomeSubdirFileLookup) iter.Seq[WorkdirPath]
	// ListFileNames lists the regular-file names in dir with suffix, sorted.
	ListFileNames(dir WorkdirPath, suffix string) ([]string, error)
	// CachedFileCWD reads and parses a log through the host's fingerprint cache.
	CachedFileCWD(read WorkdirLogRead) (string, error)
	// OpenFiles lists the paths pid currently has open.
	OpenFiles(pid int) ([]string, error)
	// OpenHomeFiles lists the paths pid currently has open below the host
	// user's home-relative homeRoot. Returned paths are slash-separated and
	// relative to that root. The host implementation owns exact home anchoring
	// and unambiguous evidence framing, and drops paths containing control
	// characters instead of letting them masquerade as record separators.
	OpenHomeFiles(pid int, homeRoot string) ([]string, error)
	// Processes lists the host process table's PID/PPID edges.
	Processes() ([]WorkdirProcess, error)
	// ReadFile reads one file.
	ReadFile(path WorkdirPath) ([]byte, error)
	// FileExists reports whether path names an existing file.
	FileExists(path WorkdirPath) (bool, error)
	// SQLiteScalar runs a read-only SQLite query and returns its first output
	// line. Query text is driver-owned fixed SQL; host implementations keep it
	// out of the shell as an argument and keep SQLite's stdin closed.
	SQLiteScalar(path WorkdirPath, query string) (string, error)
}

// WorkdirScriptRunner is the narrow escape hatch for a composite lookup that
// cannot be decomposed into WorkdirHost's generic operations without changing
// host-visible commands or weakening an atomic remote read. Drivers pass only
// fixed read-only scripts whose variable inputs have already been reduced to
// safe numeric or validated values.
type WorkdirScriptRunner interface {
	RunWorkdirScript(script string) ([]byte, error)
}

// WorkdirSession is one agent session whose working directories are wanted.
// Host and Agent are plain registration identities so neither the port nor a
// driver imports the registry.
type WorkdirSession struct {
	Host      string
	Agent     string
	SessionID string
	CWD       string
	Log       string
	PID       int
}

// WorkdirResolver is a driver's pane working-directory capability. Locate
// finds the session pid runs; Workdirs lists every working directory that
// session is using, in the driver's priority order.
type WorkdirResolver interface {
	Locate(host WorkdirHost, pid int) (WorkdirSession, bool, error)
	Workdirs(host WorkdirHost, session WorkdirSession) ([]string, error)
}

// PaneProcess is one process-table row observed on the host a pane runs on.
// Command is untrusted evidence; only the agent-observation implementation
// interprets it.
type PaneProcess struct {
	Command string
	PID     int
	PPID    int
}

// ActiveWorkdirObservation is the terminal layer's neutral snapshot of the
// process tree and host access available for one pane. The terminal layer owns
// how the snapshot was gathered locally or over SSH; it does not interpret
// process commands, agent identities, or file formats.
type ActiveWorkdirObservation struct {
	BaseCWD string
	// BaseCWDOf reads the pane base directory lazily when gathering it needs
	// another terminal operation. It preserves the previous lookup ordering for
	// panes that do not run an interactive agent.
	BaseCWDOf func() (string, error)
	Host      WorkdirHost
	LogScope  string
	// CWDOf reads one observed process's current working directory. It is a
	// terminal capability, not agent knowledge.
	CWDOf     func(pid int) (string, error)
	Processes []PaneProcess
	RootPID   int
}

// ActiveWorkdirResolver is the agent-observation port behind a pane's active
// working-directory lookup. Its implementation owns interactive-agent
// matching, registry dispatch, and session-data interpretation.
type ActiveWorkdirResolver interface {
	ResolveActiveWorkdirs(observation ActiveWorkdirObservation) ([]string, error)
}
