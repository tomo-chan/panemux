// Package api provides HTTP REST API handlers for panemux.
package api

import (
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"panemux/internal/homedir"
	"panemux/internal/session"
)

type directoryEntryResponse struct {
	Name        string `json:"name"`
	Path        string `json:"path"`
	HasChildren bool   `json:"has_children"`
}

type directoryBrowserResponse struct {
	Path    string                   `json:"path"`
	Entries []directoryEntryResponse `json:"entries"`
}

type detectShellResponse struct {
	Shell string `json:"shell"`
}

// GetDetectShell detects the default shell for a local or SSH connection.
// Without query params: detects the local user's login shell.
// With ?connection=name: SSHs to the named connection and reads $SHELL.
func (h *Handler) GetDetectShell(w http.ResponseWriter, r *http.Request) {
	connection := r.URL.Query().Get("connection")

	var shell string
	var err error

	if connection == "" {
		shell, err = h.detectLocalShellFn()
	} else {
		cfg, cfgErr := session.ResolveSSHConfig(connection, h.sshConnections(), h.sshConfigPath)
		if cfgErr != nil {
			http.Error(w, cfgErr.Error(), http.StatusNotFound)
			return
		}
		shell, err = h.detectRemoteShellFn(cfg)
	}

	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	writeJSON(w, detectShellResponse{Shell: shell})
}

// GetDirectories returns a directory listing for the local or remote filesystem.
func (h *Handler) GetDirectories(w http.ResponseWriter, r *http.Request) {
	showHidden := false
	showHiddenParam := r.URL.Query().Get("show_hidden")
	if showHiddenParam != "" {
		parsed, err := strconv.ParseBool(showHiddenParam)
		if err != nil {
			http.Error(w, "invalid show_hidden value", http.StatusBadRequest)
			return
		}
		showHidden = parsed
	}

	path := r.URL.Query().Get("path")
	connection := r.URL.Query().Get("connection")

	var (
		resp directoryBrowserResponse
		err  error
	)
	if connection == "" {
		resp, err = h.listLocalDirectoriesFn(path, showHidden)
	} else {
		cfg, cfgErr := session.ResolveSSHConfig(connection, h.sshConnections(), h.sshConfigPath)
		if cfgErr != nil {
			http.Error(w, cfgErr.Error(), http.StatusNotFound)
			return
		}
		resp, err = h.listRemoteDirectoriesFn(cfg, path, showHidden)
	}
	if err != nil {
		writeValidationError(w, err.Error())
		return
	}

	writeJSON(w, resp)
}

func (h *Handler) listLocalDirectories(path string, showHidden bool) (directoryBrowserResponse, error) {
	resolvedPath, err := resolveLocalDirectoryBrowsePath(path)
	if err != nil {
		return directoryBrowserResponse{}, err
	}

	entries, err := h.readDirFn(resolvedPath)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return directoryBrowserResponse{}, errors.New("directory path does not exist")
		}
		if errors.Is(err, fs.ErrPermission) {
			return directoryBrowserResponse{}, fmt.Errorf("reading directory: %w", err)
		}
		var pathErr *fs.PathError
		if errors.As(err, &pathErr) && errors.Is(pathErr.Err, fs.ErrInvalid) {
			return directoryBrowserResponse{}, errors.New("path is not a directory")
		}
		// readDir on a plain file commonly reports a PathError with Op "readdir".
		if errors.As(err, &pathErr) && pathErr.Op == "readdir" {
			return directoryBrowserResponse{}, errors.New("path is not a directory")
		}
		return directoryBrowserResponse{}, fmt.Errorf("reading directory: %w", err)
	}

	resp := directoryBrowserResponse{
		Path:    resolvedPath,
		Entries: []directoryEntryResponse{},
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		if !showHidden && strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		childPath := filepath.Join(resolvedPath, entry.Name())
		hasChildren, childErr := h.localDirectoryHasChildren(childPath)
		if childErr != nil {
			if errors.Is(childErr, fs.ErrPermission) {
				continue
			}
			return directoryBrowserResponse{}, fmt.Errorf("reading directory: %w", childErr)
		}
		resp.Entries = append(resp.Entries, directoryEntryResponse{
			Name:        entry.Name(),
			Path:        childPath,
			HasChildren: hasChildren,
		})
	}
	sort.Slice(resp.Entries, func(i, j int) bool {
		return strings.ToLower(resp.Entries[i].Name) < strings.ToLower(resp.Entries[j].Name)
	})
	return resp, nil
}

func listRemoteDirectories(cfg session.SSHConfig, path string, showHidden bool) (directoryBrowserResponse, error) {
	entries, resolvedPath, err := session.ListRemoteDirectories(cfg, path, showHidden)
	if err != nil {
		return directoryBrowserResponse{}, fmt.Errorf("listing remote directories: %w", err)
	}
	//coverage:exempt a listing needs a reachable SSH server, which the coverage-measured suite has none of
	return remoteDirectoryResponse(resolvedPath, entries), nil
}

// remoteDirectoryResponse is the wire shape of one remote listing, mapped
// here rather than inline so the mapping itself is testable without a host.
func remoteDirectoryResponse(resolvedPath string, entries []session.DirectoryEntry) directoryBrowserResponse {
	resp := directoryBrowserResponse{
		Path:    resolvedPath,
		Entries: make([]directoryEntryResponse, 0, len(entries)),
	}
	for _, entry := range entries {
		resp.Entries = append(resp.Entries, directoryEntryResponse{
			Name:        entry.Name,
			Path:        entry.Path,
			HasChildren: entry.HasChildren,
		})
	}
	return resp
}

func resolveLocalDirectoryBrowsePath(path string) (string, error) {
	if path == "" || path == "~" {
		home, err := homedir.Dir()
		if err != nil {
			return "", fmt.Errorf("getting home directory: %w", err)
		}
		return filepath.Clean(home), nil
	}

	if strings.HasPrefix(path, "~/") {
		home, err := homedir.Dir()
		if err != nil {
			return "", fmt.Errorf("getting home directory: %w", err)
		}
		return filepath.Clean(filepath.Join(home, path[2:])), nil
	}

	if filepath.IsAbs(path) {
		return filepath.Clean(path), nil
	}

	absPath, err := filepath.Abs(path)
	if err != nil { //coverage:exempt filepath.Abs fails only when the process working directory cannot be read
		return "", fmt.Errorf("resolving absolute path: %w", err)
	}
	return filepath.Clean(absPath), nil
}

func (h *Handler) localDirectoryHasChildren(path string) (bool, error) {
	entries, err := h.readDirFn(path)
	if err != nil {
		return false, fmt.Errorf("read dir %s: %w", path, err)
	}
	for _, entry := range entries {
		if entry.IsDir() {
			return true, nil
		}
	}
	return false, nil
}
