package session

import (
	"errors"
	"fmt"
	"iter"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"panemux/internal/homedir"
	"panemux/internal/ports"
)

func (localWorkdirHost) HostKey() string { return "" }

func localWorkdirPath(path ports.WorkdirPath) (string, error) {
	if absolute, ok := path.Absolute(); ok {
		return absolute, nil
	}
	root, relative, _ := path.Home()
	homeDir, err := homedir.Dir()
	if err != nil {
		return "", fmt.Errorf("resolve home dir for workdir lookup: %w", err)
	}
	parts := []string{homeDir, filepath.FromSlash(root)}
	if relative != "" {
		parts = append(parts, filepath.FromSlash(relative))
	}
	return filepath.Join(parts...), nil
}

// ReadProcessFiles reads every file with extension under the home-relative
// process-state directory. Local directory scans are cheap enough that the
// PID inside each file, rather than its filename, can decide ownership.
func (localWorkdirHost) ReadProcessFiles(homeRoot, extension string, _ int) ([]ports.WorkdirHostFile, error) {
	stateDir, err := localWorkdirPath(ports.HomeWorkdirPath(homeRoot, ""))
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(stateDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("read process state dir %q: %w", stateDir, err)
	}

	var files []ports.WorkdirHostFile
	for _, entry := range entries {
		if entry.IsDir() || filepath.Ext(entry.Name()) != extension {
			continue
		}
		data, err := readFileFn(filepath.Join(stateDir, entry.Name()))
		if err != nil {
			continue
		}
		files = append(files, ports.WorkdirHostFile{Name: entry.Name(), Data: data})
	}
	return files, nil
}

// HomeSubdirFileDirs is the one directory the local fast path or scan picks:
// the preferred one, or the one a bounded one-level scan found the file in.
func (localWorkdirHost) HomeSubdirFileDirs(lookup ports.HomeSubdirFileLookup) iter.Seq[ports.WorkdirPath] {
	return func(yield func(ports.WorkdirPath) bool) {
		root, err := localWorkdirPath(ports.HomeWorkdirPath(lookup.Root, ""))
		if err != nil {
			return
		}
		preferred := filepath.Join(root, filepath.FromSlash(lookup.PreferredDir), lookup.Filename)
		resolved := preferred
		if !isRegularFile(preferred) {
			if found := scanHomeSubdirsForFile(root, lookup.Filename); found != "" {
				logHomeSubdirFileMismatchOnce(lookup, preferred, found)
				resolved = found
			}
		}
		yield(ports.AbsoluteWorkdirPath(filepath.Dir(resolved)))
	}
}

func isRegularFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

func scanHomeSubdirsForFile(root, filename string) string {
	entries, err := os.ReadDir(root)
	if err != nil {
		return ""
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		candidate := filepath.Join(root, entry.Name(), filename)
		if isRegularFile(candidate) {
			return candidate
		}
	}
	return ""
}

var homeSubdirFileMismatches struct {
	seen map[string]bool
	mu   sync.Mutex
}

func logHomeSubdirFileMismatchOnce(lookup ports.HomeSubdirFileLookup, preferred, found string) {
	homeSubdirFileMismatches.mu.Lock()
	defer homeSubdirFileMismatches.mu.Unlock()

	key := lookup.Root + "\x00" + lookup.Key
	if homeSubdirFileMismatches.seen[key] {
		return
	}
	if homeSubdirFileMismatches.seen == nil {
		homeSubdirFileMismatches.seen = make(map[string]bool)
	}
	homeSubdirFileMismatches.seen[key] = true

	log.Printf(
		"Warning: %s for %s was not at the derived path %q; using %q instead. The directory encoding may have changed.",
		lookup.Label, lookup.Key, preferred, found,
	)
}

func (localWorkdirHost) ListFileNames(dir ports.WorkdirPath, suffix string) ([]string, error) {
	localDir, err := localWorkdirPath(dir)
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(localDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("read workdir directory %q: %w", localDir, err)
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), suffix) {
			continue
		}
		names = append(names, entry.Name())
	}
	sort.Strings(names)
	return names, nil
}

func (localWorkdirHost) CachedFileCWD(read ports.WorkdirLogRead) (string, error) {
	localPath, err := localWorkdirPath(read.Path)
	if err != nil {
		return "", err
	}
	fingerprint, err := localFileFingerprint(localPath)
	if err != nil {
		if read.MissingIsEmpty && errors.Is(err, os.ErrNotExist) {
			return "", nil
		}
		return "", fmt.Errorf("stat %s %q: %w", read.Label, localPath, err)
	}

	return cachedAgentLogCWD("local:"+read.Namespace+":"+localPath, fingerprint, func() (string, error) {
		data, err := readFileFn(localPath)
		if err != nil {
			if read.MissingIsEmpty && errors.Is(err, os.ErrNotExist) {
				return "", nil
			}
			return "", fmt.Errorf("read %s %q: %w", read.Label, localPath, err)
		}
		return read.Parse(data)
	})
}

func (localWorkdirHost) OpenFiles(pid int) ([]string, error) { return openFilePathsForPIDFn(pid) }

func (localWorkdirHost) OpenHomeFiles(pid int, homeRoot string) ([]string, error) {
	if err := validateOpenHomeRoot(homeRoot); err != nil {
		return nil, err
	}
	homeDir, err := homedir.Dir()
	if err != nil {
		return nil, fmt.Errorf("resolve home dir for open-file lookup: %w", err)
	}
	homeDir, err = filepath.EvalSymlinks(homeDir)
	if err != nil {
		return nil, fmt.Errorf("resolve canonical home dir for open-file lookup: %w", err)
	}
	paths, err := openHomeFilePathsForPIDFn(pid)
	if err != nil {
		return nil, err
	}
	return openHomeRelativePaths(homeDir, homeRoot, paths), nil
}

func (localWorkdirHost) Processes() ([]ports.WorkdirProcess, error) {
	processes, err := listProcessesFn()
	if err != nil {
		return nil, err
	}
	out := make([]ports.WorkdirProcess, 0, len(processes))
	for _, proc := range processes {
		out = append(out, ports.WorkdirProcess{PID: proc.PID, PPID: proc.PPID})
	}
	return out, nil
}

func (localWorkdirHost) ReadFile(path ports.WorkdirPath) ([]byte, error) {
	localPath, err := localWorkdirPath(path)
	if err != nil {
		return nil, err
	}
	return readFileFn(localPath)
}

func (localWorkdirHost) FileExists(path ports.WorkdirPath) (bool, error) {
	localPath, err := localWorkdirPath(path)
	if err != nil {
		return false, err
	}
	_, err = os.Stat(localPath)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return false, err
}

// SQLiteScalar runs sqlite3 without a shell. stdin is nil, so the process
// reads /dev/null; the query text is a discrete argv entry.
func (localWorkdirHost) SQLiteScalar(path ports.WorkdirPath, query string) (string, error) {
	localPath, err := localWorkdirPath(path)
	if err != nil {
		return "", err
	}
	out, err := exec.Command("sqlite3", "-readonly", localPath, query).Output()
	if err != nil {
		return "", err
	}
	line, _, _ := strings.Cut(string(out), "\n")
	return strings.TrimSuffix(line, "\r"), nil
}
