package session

import (
	"errors"
	"fmt"
	"iter"
	"log"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"panemux/internal/ports"
)

var validHomeRootPath = regexp.MustCompile(`^[A-Za-z0-9.][A-Za-z0-9._/-]*$`)

func remoteWorkdirShellPath(path ports.WorkdirPath) (string, error) {
	if absolute, ok := path.Absolute(); ok {
		return shellQuotePath(absolute), nil
	}
	root, relative, _ := path.Home()
	if !validHomeRootPath.MatchString(root) || strings.Contains(root, "..") {
		return "", fmt.Errorf("unsafe home-relative workdir root %q", root)
	}
	if relative == "" {
		return "~/" + root, nil
	}
	return "~/" + root + "/" + shellQuotePath(relative), nil
}

func (h remoteWorkdirHost) HostKey() string { return h.host }

// ReadProcessFiles reads the exact pid-named state file on an SSH host. The
// remote format names the file for the process, and one bounded cat is much
// cheaper than listing and reading every state file over exec channels.
func (h remoteWorkdirHost) ReadProcessFiles(homeRoot, extension string, pid int) ([]ports.WorkdirHostFile, error) {
	if !validHomeRootPath.MatchString(homeRoot) || strings.Contains(homeRoot, "..") {
		return nil, fmt.Errorf("unsafe home-relative process state root %q", homeRoot)
	}
	if !regexp.MustCompile(`^\.[A-Za-z0-9]+$`).MatchString(extension) {
		return nil, fmt.Errorf("unsafe process state extension %q", extension)
	}
	name := fmt.Sprintf("%d%s", pid, extension)
	shellPath := "~/" + homeRoot + "/" + name
	out, err := h.run("cat " + shellPath)
	if err != nil {
		log.Printf("%s reading process state metadata failed path=%q: %v", h.logScope, shellPath, err)
		return nil, err
	}
	return []ports.WorkdirHostFile{{Name: name, Data: out}}, nil
}

func (h remoteWorkdirHost) HomeSubdirFileDirs(lookup ports.HomeSubdirFileLookup) iter.Seq[ports.WorkdirPath] {
	return func(yield func(ports.WorkdirPath) bool) {
		dir := remoteHomeSubdirFileDir(h.logScope, lookup)
		var first ports.WorkdirPath
		if filepath.IsAbs(dir) {
			first = ports.AbsoluteWorkdirPath(dir)
		} else {
			first = ports.HomeWorkdirPath(lookup.Root, dir)
		}
		if !yield(first) {
			return
		}
		probed, ok := h.probeHomeSubdirFile(lookup, dir)
		if !ok || probed == dir {
			return
		}
		yield(ports.AbsoluteWorkdirPath(probed))
	}
}

// remoteHomeFileProbeTTL bounds how long a file-probe answer is reused before
// the host is asked again. A newly started session can have state metadata
// before its transcript exists, so a negative answer must not be permanent.
const remoteHomeFileProbeTTL = 30 * time.Second

var remoteHomeSubdirFileDirs struct {
	answered map[string]remoteHomeSubdirFileAnswer
	mu       sync.Mutex
}

type remoteHomeSubdirFileAnswer struct {
	answeredAt time.Time
	dir        string
}

func remoteHomeSubdirFileKey(logScope string, lookup ports.HomeSubdirFileLookup) string {
	return logScope + "\x00" + lookup.Root + "\x00" + lookup.Key
}

func remoteHomeSubdirFileDir(logScope string, lookup ports.HomeSubdirFileLookup) string {
	remoteHomeSubdirFileDirs.mu.Lock()
	defer remoteHomeSubdirFileDirs.mu.Unlock()

	// A known directory is used however old the answer is: staleness governs
	// whether to ask again, not whether the last answer is still worth using.
	if answer, ok := remoteHomeSubdirFileDirs.answered[remoteHomeSubdirFileKey(logScope, lookup)]; ok && answer.dir != "" {
		return answer.dir
	}
	return lookup.PreferredDir
}

func (h remoteWorkdirHost) probeHomeSubdirFile(
	lookup ports.HomeSubdirFileLookup,
	preferred string,
) (string, bool) {
	key := remoteHomeSubdirFileKey(h.logScope, lookup)
	if remoteHomeSubdirFileAnsweredRecently(key) {
		return "", false
	}

	dir, ok := h.runHomeSubdirFileProbe(lookup)
	if !ok {
		// A dropped exec channel is not the host answering "nothing here", so
		// it is not remembered and the next refresh asks again.
		return "", false
	}

	// Same directory, differently spelled: the probe returns an absolute path
	// while the preferred value may be relative. Recording the preferred form
	// keeps later refreshes on the same spelling and read cache.
	if dir != "" && filepath.Base(dir) == filepath.Base(preferred) {
		rememberRemoteHomeSubdirFileDir(key, preferred)
		return "", false
	}

	rememberRemoteHomeSubdirFileDir(key, dir)
	if dir == "" {
		return "", false
	}

	log.Printf(
		"%s %s for %s was not under the derived directory %q; using %q instead. The directory encoding may have changed.",
		h.logScope, lookup.Label, lookup.Key, filepath.Base(preferred), filepath.Base(dir),
	)
	return dir, true
}

func remoteHomeSubdirFileAnsweredRecently(key string) bool {
	remoteHomeSubdirFileDirs.mu.Lock()
	defer remoteHomeSubdirFileDirs.mu.Unlock()

	answer, answered := remoteHomeSubdirFileDirs.answered[key]
	return answered && nowFn().Sub(answer.answeredAt) < remoteHomeFileProbeTTL
}

func rememberRemoteHomeSubdirFileDir(key, dir string) {
	remoteHomeSubdirFileDirs.mu.Lock()
	defer remoteHomeSubdirFileDirs.mu.Unlock()

	if remoteHomeSubdirFileDirs.answered == nil {
		remoteHomeSubdirFileDirs.answered = make(map[string]remoteHomeSubdirFileAnswer)
	}
	remoteHomeSubdirFileDirs.answered[key] = remoteHomeSubdirFileAnswer{dir: dir, answeredAt: nowFn()}
}

func (h remoteWorkdirHost) runHomeSubdirFileProbe(lookup ports.HomeSubdirFileLookup) (string, bool) {
	cmd, err := remoteHomeSubdirFileProbeCmd(lookup.Root, lookup.Filename)
	if err != nil {
		log.Printf("%s cannot probe for a home subdirectory file: %v", h.logScope, err)
		return "", true
	}
	out, err := h.run(cmd)
	if err != nil {
		log.Printf("%s probing for a home subdirectory file failed: %v", h.logScope, err)
		return "", false
	}

	found := strings.TrimSpace(strings.SplitN(string(out), "\n", 2)[0])
	if found == "" {
		return "", true
	}
	if !validRemotePath.MatchString(found) {
		log.Printf("%s ignoring an unusable home subdirectory file path from the host: %q", h.logScope, found)
		return "", true
	}
	if filepath.Base(found) != lookup.Filename {
		log.Printf("%s ignoring a home subdirectory file path for another file: %q", h.logScope, found)
		return "", true
	}

	return filepath.Dir(found), true
}

// remoteHomeSubdirFileProbeCmd globs one level below a fixed home-relative
// root for filename and returns at most one line. The fixed root cannot
// expand or inject; filename is single-quoted, so even a metacharacter in it
// cannot glob or escape.
func remoteHomeSubdirFileProbeCmd(root, filename string) (string, error) {
	if !validHomeRootPath.MatchString(root) || strings.Contains(root, "..") {
		return "", fmt.Errorf("unsafe home-relative probe root %q", root)
	}
	if filename == "" || strings.ContainsAny(filename, "/\x00") {
		return "", fmt.Errorf("unsafe home subdirectory filename %q", filename)
	}
	return "ls -1 ~/" + root + "/*/" + shellQuotePath(filename) + " 2>/dev/null | head -n 1", nil
}

func (h remoteWorkdirHost) ListFileNames(dir ports.WorkdirPath, suffix string) ([]string, error) {
	shellPath, err := remoteWorkdirShellPath(dir)
	if err != nil {
		return nil, err
	}
	out, err := h.run("ls -1 " + shellPath + " 2>/dev/null || true")
	if err != nil {
		log.Printf("%s listing workdir files failed: %v", h.logScope, err)
		return nil, err
	}

	var names []string
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || !strings.HasSuffix(line, suffix) {
			continue
		}
		names = append(names, line)
	}
	sort.Strings(names)
	log.Printf("%s found %d workdir file(s)", h.logScope, len(names))
	return names, nil
}

func (h remoteWorkdirHost) CachedFileCWD(read ports.WorkdirLogRead) (string, error) {
	shellPath, err := remoteWorkdirShellPath(read.Path)
	if err != nil {
		return "", err
	}
	return remoteCachedAgentLogCWD(
		h.run,
		"ssh:"+h.logScope+":"+read.Namespace+":"+read.Path.String(),
		h.logScope,
		read.Path.String(),
		shellPath,
		read.Label,
		read.Parse,
	)
}

func (h remoteWorkdirHost) OpenFiles(pid int) ([]string, error) {
	paths, err := remoteOpenFiles(h.run, pid)
	if err != nil {
		log.Printf("%s open files lookup failed pid=%d: %v", h.logScope, pid, err)
	}
	return paths, err
}

func (h remoteWorkdirHost) OpenHomeFiles(pid int, homeRoot string) ([]string, error) {
	if err := validateOpenHomeRoot(homeRoot); err != nil {
		return nil, err
	}
	marker := openHomeFrameMarkerFn()
	out, err := h.run(sshOpenHomeFilesCmd(pid, marker))
	if err != nil {
		log.Printf("%s framed open files lookup failed pid=%d: %v", h.logScope, pid, err)
		return nil, err
	}
	framed, ok := framedOpenFileEvidencePayload(out, marker)
	if !ok {
		return nil, errors.New("framed open files answer did not carry its start marker")
	}
	home, paths := parseFramedOpenFileEvidence(framed)
	if home == "" {
		return nil, errors.New("framed open files answer did not identify the remote home")
	}
	return openHomeRelativePaths(home, homeRoot, paths), nil
}

func (h remoteWorkdirHost) Processes() ([]ports.WorkdirProcess, error) {
	out, err := h.run("ps -eo pid=,ppid=")
	if err != nil {
		return nil, err
	}
	var processes []ports.WorkdirProcess
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 2 {
			continue
		}
		pid, pidErr := strconv.Atoi(fields[0])
		ppid, ppidErr := strconv.Atoi(fields[1])
		if pidErr == nil && ppidErr == nil {
			processes = append(processes, ports.WorkdirProcess{PID: pid, PPID: ppid})
		}
	}
	return processes, nil
}

func (h remoteWorkdirHost) ReadFile(path ports.WorkdirPath) ([]byte, error) {
	shellPath, err := remoteWorkdirShellPath(path)
	if err != nil {
		return nil, err
	}
	return h.run("cat " + shellPath)
}

func (h remoteWorkdirHost) FileExists(path ports.WorkdirPath) (bool, error) {
	shellPath, err := remoteWorkdirShellPath(path)
	if err != nil {
		return false, err
	}
	out, err := h.run("if [ -f " + shellPath + " ]; then printf '1\\n'; fi")
	if err != nil {
		return false, err
	}
	return strings.TrimSpace(string(out)) == "1", nil
}

func (h remoteWorkdirHost) SQLiteScalar(path ports.WorkdirPath, query string) (string, error) {
	shellPath, err := remoteWorkdirShellPath(path)
	if err != nil {
		return "", err
	}
	out, err := h.run(
		"sqlite3 -readonly " + shellPath + " " + shellQuotePath(query) + " </dev/null 2>/dev/null",
	)
	if err != nil {
		var exitStatus interface{ ExitStatus() int }
		var exitCode interface{ ExitCode() int }
		if errors.As(err, &exitStatus) && exitStatus.ExitStatus() == 127 ||
			errors.As(err, &exitCode) && exitCode.ExitCode() == 127 {

			return "", errors.Join(exec.ErrNotFound, err)
		}
		return "", err
	}
	line, _, _ := strings.Cut(string(out), "\n")
	return strings.TrimSuffix(line, "\r"), nil
}

func (h remoteWorkdirHost) RunWorkdirScript(script string) ([]byte, error) {
	if script == "" || strings.ContainsRune(script, '\x00') {
		return nil, errors.New("workdir lookup script is not fixed printable text")
	}
	return h.run(script)
}
