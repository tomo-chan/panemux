package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"

	"panemux/internal/adapters/hostlink"
	"panemux/internal/adapters/store"
	"panemux/internal/agent"
	"panemux/internal/app"
	"panemux/internal/config"
	domainagent "panemux/internal/domain/agent"
	"panemux/internal/host"
	"panemux/internal/hostexec"
	"panemux/internal/ports"
	"panemux/internal/requestsecurity"
	"panemux/internal/session"
	"panemux/internal/taskevents"
	"panemux/internal/tasks"
)

// taskGitInfo is the repository, branch and pull request of a task's working
// directory — the same metadata a pane header shows, looked up for the
// task's own directory instead of a pane's — with the issues the pull
// request closes and the references its branch name and title carry.
type taskGitInfo struct {
	Repo    string          `json:"repo,omitempty"`
	RepoURL string          `json:"repo_url,omitempty"`
	Branch  string          `json:"branch,omitempty"`
	PRURL   string          `json:"pr_url,omitempty"`
	Issues  []taskIssueLink `json:"issues,omitempty"`
	// Autolinks are the references task_dashboard.autolinks finds.
	Autolinks []taskAutolink `json:"autolinks,omitempty"`
	PRNumber  int            `json:"pr_number,omitempty"`
}

// taskIssueLink is one GitHub issue the task's pull request closes. Repo is
// the issue's owner/name, which can differ from the pull request's.
type taskIssueLink struct {
	URL    string `json:"url"`
	Repo   string `json:"repo,omitempty"`
	Number int    `json:"number"`
}

// taskAutolink is one reference found in the task's branch name or pull
// request title by a task_dashboard.autolinks entry — such as JIRA-123 — and
// the URL that entry makes of it.
type taskAutolink struct {
	Text string `json:"text"`
	URL  string `json:"url"`
}

// prTaskFields is what the task dashboard reads of a pull request: the
// title for its references and the issues it closes, in the same `gh` call.
const prTaskFields = "url,number,title,closingIssuesReferences"

// autolinkRefs lists the references in texts, in the order they appear,
// each once. A reference is an autolink's key_prefix, exactly as written,
// followed by its identifier: digits, or with is_alphanumeric letters,
// digits and "-", as many as there are. No ASCII letter or digit may come
// directly before the prefix or, for digits, after the identifier.
// validateTaskDashboard refuses overlapping prefixes, so at most one
// autolink matches at any position.
func autolinkRefs(links []config.AutolinkConfig, texts ...string) []taskAutolink {
	if len(links) == 0 {
		return nil
	}
	var refs []taskAutolink
	seen := map[string]bool{}
	for _, text := range texts {
		next := 0 // the first byte after the last reference found in text
		for i := range len(text) {
			if i < next || (i > 0 && isASCIIAlnum(text[i-1])) {
				continue
			}
			for _, link := range links {
				end, ok := autolinkRefEnd(link, text, i)
				if !ok {
					continue
				}
				ref := text[i:end]
				if !seen[ref] {
					seen[ref] = true
					refs = append(refs, taskAutolink{Text: ref, URL: link.URL(text[i+len(link.KeyPrefix) : end])})
				}
				next = end
				break
			}
		}
	}
	return refs
}

// autolinkRefEnd is where link's reference starting at text[start] ends, and
// whether there is one there.
func autolinkRefEnd(link config.AutolinkConfig, text string, start int) (int, bool) {
	if !strings.HasPrefix(text[start:], link.KeyPrefix) {
		return 0, false
	}
	numStart := start + len(link.KeyPrefix)
	end := numStart
	for end < len(text) && isAutolinkIDByte(text[end], link.IsAlphanumeric) {
		end++
	}
	if end == numStart || (!link.IsAlphanumeric && end < len(text) && isASCIIAlnum(text[end])) {
		return 0, false
	}
	return end, true
}

// isAutolinkIDByte is what GitHub's autolinks take as the identifier:
// digits, or with is_alphanumeric A-Z in either case, 0-9 and "-".
func isAutolinkIDByte(b byte, alphanumeric bool) bool {
	if alphanumeric {
		return isASCIIAlnum(b) || b == '-'
	}
	return b >= '0' && b <= '9'
}

func isASCIIAlnum(b byte) bool {
	return b >= '0' && b <= '9' || b >= 'A' && b <= 'Z' || b >= 'a' && b <= 'z'
}

// closingIssueLinks is the issues a pull request closes, keeping only those
// with an issue number and an http(s) URL: the browser validates every link
// in the response and would reject all of it for one bad entry.
func closingIssueLinks(pr ghPullRequest) []taskIssueLink {
	var links []taskIssueLink
	for _, issue := range pr.ClosingIssues {
		if issue.Number <= 0 || !isHTTPURL(issue.URL) {
			continue
		}
		link := taskIssueLink{Number: issue.Number, URL: issue.URL}
		if issue.Repository.Owner.Login != "" && issue.Repository.Name != "" {
			link.Repo = issue.Repository.Owner.Login + "/" + issue.Repository.Name
		}
		links = append(links, link)
	}
	return links
}

const (
	schemeHTTP  = "http"
	schemeHTTPS = "https"
)

// webLinkSchemes are the schemes a link on the dashboard may have.
var webLinkSchemes = map[string]bool{schemeHTTP: true, schemeHTTPS: true}

func isHTTPURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && webLinkSchemes[u.Scheme] && u.Host != ""
}

type taskResponse struct {
	// Actions are the actions the task offers (issue #376).
	Actions tasks.TaskActions `json:"actions"`
	Git     *taskGitInfo      `json:"git,omitempty"`
	// Summary is what the task agent's summary runner made of its conversation
	// log (issue #258), present only while summaries are enabled and once the
	// task has one.
	Summary *tasks.SummaryView `json:"summary,omitempty"`
	// StateNote is what the task's agent says its state means
	// (tasks.StateNote), absent when it says nothing.
	StateNote string `json:"state_note,omitempty"`
	// Labels and Done are what a person recorded about the task on the
	// dashboard's record store. Done does not change State: a task
	// marked done that is running again reports the state it is in.
	Labels []string `json:"labels,omitempty"`
	tasks.Task
	Done bool `json:"done,omitempty"`
}

// taskHostResponse is a host's collection result with what is known about
// using each agent there (issue #376).
type taskHostResponse struct {
	tasks.HostResult
	Availability []tasks.Availability `json:"availability"`
}

type tasksResponse struct {
	// RecordsError is why the task record file could not be read. The tasks
	// are still listed, without their records.
	RecordsError string `json:"records_error,omitempty"`
	// SummariesError is why summaries are not being saved across restarts
	// (issue #352). They are still made and shown. Present only while
	// summaries are enabled.
	SummariesError string             `json:"summaries_error,omitempty"`
	Hosts          []taskHostResponse `json:"hosts"`
	Tasks          []taskResponse     `json:"tasks"`
	// Agents is every registered agent, with what it declares (issue #376).
	Agents []tasks.AgentInfo `json:"agents"`
	// KnownLabels is every label the record file holds, listed task or not,
	// once each in case-insensitive alphabetical order: the suggestions the
	// dashboard offers when labeling a task (issue #310). Absent when there
	// are none, and when the file could not be read.
	KnownLabels []string `json:"known_labels,omitempty"`
	// SummariesEnabled is task_dashboard.summary.enabled.
	SummariesEnabled bool `json:"summaries_enabled"`
}

type taskGitCacheEntry struct {
	info *taskGitInfo
	// withPR is whether the lookup ran `gh pr view`. An entry without it
	// does not serve a directory a running task uses.
	withPR bool
}

// taskGitLookupConcurrency bounds git/PR lookups across task requests and
// background refreshes. Each is a local `git`/`gh` process or one exec channel on a
// host's collection connection.
const taskGitLookupConcurrency = 4

// taskGitLookupTimeout bounds one remote git lookup.
const taskGitLookupTimeout = 5 * time.Second

func newTaskService(h *Handler) *tasks.Service {
	options := taskServiceOptions(h)
	options.Execution = h.execution
	observer := hostlink.New(hostlink.Options{
		Registrations: agent.Registrations(),
		Execution:     h.execution,
		ListChanged:   options.ListChanged,
	})
	options.Observer = observer
	options.Observe = h.observeHostAgent

	link := &taskLaunchLink{}
	launcher, err := app.NewTaskLauncher(app.TaskLauncherOptions{
		Registrations:      agent.DriverRegistrations(),
		DefaultAgent:       tasks.AgentClaude,
		Catalog:            h.execution,
		Executor:           hostlink.NewLaunchExecutor(hostlink.LaunchExecutorOptions{Execution: h.execution}),
		Observer:           observer,
		ResumeLookup:       link,
		Invalidator:        link,
		ValidateRemotePath: session.ValidateRemotePath,
	})
	//coverage:exempt runs only if the integrated drivers disagree with the launch ports, which application tests forbid
	if err != nil {
		panic("api: " + err.Error())
	}
	options.TaskLauncher = launcher
	options.Registrations = agent.Registrations()
	svc := tasks.New(options)
	link.service = svc
	return svc
}

// taskLaunchLink is the circular composition seam between the legacy task
// core and the launch application service: the application needs a fresh
// collection and observation invalidation, while the core delegates the use
// case back to the application. The link is filled before the service can
// serve a request.
type taskLaunchLink struct{ service *tasks.Service }

func (l *taskLaunchLink) FindResumeTarget(
	ctx context.Context, host, agent, sessionID, tmuxSession string,
) (ports.ResumeTarget, bool, error) {
	target, found, err := l.service.FindResumeTarget(ctx, host, agent, sessionID, tmuxSession)
	return target, found, err //nolint:wrapcheck // transparent composition link
}

func (l *taskLaunchLink) InvalidateObservation(host string) {
	l.service.InvalidateObservation(host)
}

// taskServiceOptions is the production collector's configuration: the
// ssh_connections hosts, dialed with the pane dialer.
func taskServiceOptions(h *Handler) tasks.Options {
	return tasks.Options{
		Hosts:           h.taskHostNames,
		SummaryStore:    store.NewSummaryStore(""),
		AfterCollection: func(target host.Host) { h.hostTools.AfterCollection(target) },
		ListChanged:     func() { h.touched(taskevents.TopicTasks) },
	}
}

// dialTaskHost opens the shared command connection for a dashboard host.
func (h *Handler) dialTaskHost(name string) (tasks.Conn, error) {
	// A name-only entry with no ~/.ssh/config Host block of the same
	// name has no host to dial, and is reported here.
	cfg, err := session.ResolveSSHConfig(name, h.sshConnections(), h.sshConfigPath)
	if err != nil {
		return nil, fmt.Errorf("resolve ssh connection: %w", err)
	}
	conn, err := session.DialCommandConn(cfg)
	if err != nil {
		return nil, fmt.Errorf("dial: %w", err)
	}
	//coverage:exempt a connection needs a reachable SSH server; internal/session tests CommandConn against one
	return conn, nil
}

// taskHostNames is the hosts the dashboard collects from besides the
// panemux host: the ssh_connections keys. Hosts that exist only in
// ~/.ssh/config are not collected from (issue #252); listing one's name under
// ssh_connections, with no fields, makes it a dashboard host (issue #272).
func (h *Handler) taskHostNames() []string {
	names := make([]string, 0, len(h.sshConnections()))
	for name := range h.sshConnections() {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// SetTaskService replaces the task collector NewHandler built, closing the
// one it replaces. internal/server's contract fixture uses it to capture a
// GET /api/tasks response that does not depend on the processes, tmux
// sessions and hosts of the machine running the suite.
func (h *Handler) SetTaskService(svc *tasks.Service) {
	previous := h.tasks
	h.tasks = svc
	previous.Close()
}

// taskEventSource is what the task event publisher observes: the handler's
// task collector, as it is at each observation, so SetTaskService reaches
// it too.
type taskEventSource struct{ h *Handler }

func (s taskEventSource) Hosts() []string { return s.h.tasks.Hosts() }

func (s taskEventSource) ObservationRevision(name string) uint64 {
	return s.h.tasks.ObservationRevision(name)
}

func (s taskEventSource) CollectHostLive(ctx context.Context, name string) (tasks.HostResult, []tasks.Task) {
	result, list, accept := s.CollectHostLiveDeferred(ctx, name)
	accept()
	return result, list
}

// CollectHostLiveDeferred lets the publisher discard results before board cache writes.
func (s taskEventSource) CollectHostLiveDeferred(
	ctx context.Context, name string,
) (tasks.HostResult, []tasks.Task, func()) {
	return s.observe(ctx, name, s.h.tasks.CollectHostLive)
}

func (s taskEventSource) CollectHostSnapshotDeferred(
	ctx context.Context, name string,
) (tasks.HostResult, []tasks.Task, func()) {
	return s.observe(ctx, name, s.h.tasks.CollectHostSnapshot)
}

func (s taskEventSource) observe(
	ctx context.Context, name string, collect func(context.Context, string) (tasks.HostResult, []tasks.Task),
) (tasks.HostResult, []tasks.Task, func()) {
	generation := s.h.beginHostCollection()
	result, list := collect(ctx, name)
	return result, list, func() {
		if s.h.acceptHostResult(generation, result) && s.h.hostObserved != nil {
			s.h.hostObserved(result)
		}
	}
}

func (s taskEventSource) BoardHosts() []string {
	s.h.cfgMu.RLock()
	defer s.h.cfgMu.RUnlock()
	hosts := map[string]bool{}
	for _, pane := range s.h.cfg.AllPanes() {
		name := ""
		if pane.Type == config.PaneTypeSSH || pane.Type == config.PaneTypeSSHTmux {
			name = pane.Connection
			if _, exists := s.h.cfg.SSHConnections[name]; !exists {
				continue
			}
		}
		hosts[name] = true
	}
	names := make([]string, 0, len(hosts))
	for name := range hosts {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// SetTaskObservation connects REST and Board to the event publisher's single
// host observation loop. Configure it before serving requests.
func (h *Handler) SetTaskObservation(collect func(context.Context) tasks.Snapshot) {
	h.taskSnapshot = collect
}

// SetHostObserver registers the process's Board projection before startup.
func (h *Handler) SetHostObserver(observed func(tasks.HostResult)) {
	h.hostObserved = observed
}

// TaskEventSource is the task collector as the task event publisher
// (internal/taskevents) observes it.
func (h *Handler) TaskEventSource() taskevents.Source {
	return taskEventSource{h}
}

// Close releases what the handler holds open across requests: the task
// dashboard's per-host connections, and the preview's relays and hosts.
func (h *Handler) Close() {
	h.gitInfoCache.Close()
	h.taskGitCache.Close()
	h.boardAttaches.close()
	h.tasks.Close()
	h.hostTools.Close()
	h.hostAgent.Close()
	h.execution.Close()
	h.previewRelays.Close()
	h.previewHosts.close()
}

// GetTasks returns the shared host snapshot with each task's Git and PR
// metadata. The dashboard reads it only while on screen; the observer owns
// collection scheduling. Host failures are reported in the host's entry
// rather than failing the whole request.
func (h *Handler) GetTasks(w http.ResponseWriter, r *http.Request) {
	if refuseCrossSite(w, r) {
		return
	}
	if r.URL.Query().Get("refresh") == "1" {
		h.tasks.RefreshObservations()
	}
	snapshot := h.collectTaskSnapshot(r.Context())
	h.pendingTaskLabels.Apply(pendingLabelsSnapshot(snapshot), h.addTaskLabels)

	collected := make(map[string]bool, len(snapshot.Hosts))
	for _, host := range snapshot.Hosts {
		if host.Status == tasks.HostOK {
			collected[host.Name] = true
		}
	}
	git := h.taskGitInfos(r.Context(), snapshot.Tasks, collected)

	resp := tasksResponse{
		Hosts:            make([]taskHostResponse, 0, len(snapshot.Hosts)),
		Tasks:            make([]taskResponse, 0, len(snapshot.Tasks)),
		Agents:           tasks.Agents(),
		SummariesEnabled: h.cfg.TaskDashboard.Summary.Enabled,
	}
	for _, host := range snapshot.Hosts {
		resp.Hosts = append(resp.Hosts, taskHostResponse{HostResult: host, Availability: h.tasks.Availability(host.Name)})
	}
	var summaries map[string]*tasks.SummaryView
	if resp.SummariesEnabled {
		summaries = h.tasks.Summaries(snapshot.Tasks)
		if err := h.tasks.SummaryStoreError(); err != nil {
			resp.SummariesError = err.Error()
		}
	}
	for _, task := range snapshot.Tasks {
		resp.Tasks = append(resp.Tasks, taskResponse{
			Task:      task,
			Git:       taskGitFor(task, git[taskGitKey(task.Host, task.CWD)]),
			Summary:   summaries[task.ID],
			StateNote: tasks.StateNote(task),
			Actions:   h.tasks.TaskActions(task),
		})
	}
	if records, err := h.taskRecords.Records(); err != nil {
		resp.RecordsError = err.Error()
	} else {
		applyTaskRecords(resp.Tasks, records)
		resp.KnownLabels = knownTaskLabels(records)
	}
	writeJSON(w, resp)
}

// pendingLabelsSnapshot adapts the task core's collected state to the launch
// application's narrow label-claiming input.
func pendingLabelsSnapshot(snapshot tasks.Snapshot) app.PendingLabelsSnapshot {
	out := app.PendingLabelsSnapshot{
		Hosts: make([]app.PendingLabelsHost, 0, len(snapshot.Hosts)),
		Tasks: make([]domainagent.Placement, 0, len(snapshot.Tasks)),
	}
	for _, host := range snapshot.Hosts {
		out.Hosts = append(out.Hosts, app.PendingLabelsHost{Name: host.Name, Collected: host.Status == tasks.HostOK})
	}
	for _, task := range snapshot.Tasks {
		place := domainagent.Placement{
			Key: domainagent.Key{Host: task.Host, Vendor: task.Agent, SessionID: task.SessionID},
		}
		if task.Location.Kind == tasks.LocationTmux {
			place.TmuxSession = task.Location.TmuxSession
		}
		out.Tasks = append(out.Tasks, place)
	}
	return out
}

// addTaskLabels adds rec's labels to what is already recorded for its task,
// keeping the rest of the record. It records the labels a task was started
// with once its agent-chosen session ID is known (app.PendingLabels).
func (h *Handler) addTaskLabels(rec ports.TaskRecord) error {
	records, err := h.taskRecords.Records()
	if err != nil {
		return fmt.Errorf("read task records: %w", err)
	}
	existing := records[rec.Key()]
	merged, err := ports.NormalizeTaskLabels(append(append([]string(nil), existing.Labels...), rec.Labels...))
	if err != nil {
		return fmt.Errorf("merge task labels: %w", err)
	}
	rec.Done = existing.Done
	rec.Labels = merged
	if _, err := h.taskRecords.Put(rec); err != nil {
		return fmt.Errorf("record task labels: %w", err)
	}
	return nil
}

// PostTaskHostReconnect drops a host's collection connection and any
// remembered connection failure, so the next GET /api/tasks dials it again
// without waiting out the retry delay. The only way it fails is a name that
// is not an ssh_connections key (tasks.ErrUnknownHost).
func (h *Handler) PostTaskHostReconnect(w http.ResponseWriter, r *http.Request) {
	if refuseCrossSite(w, r) {
		return
	}
	if err := h.tasks.Reconnect(chi.URLParam(r, "name")); err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	h.hostAgent.Forget(host.Host(chi.URLParam(r, "name")))
	w.WriteHeader(http.StatusNoContent)
}

// taskGitFor is a task's share of its directory's git metadata. The metadata
// is read from the directory as it is now, which for a running task is the
// branch it is working on. For a stopped one it is whatever was checked out
// since, so only the repository — which a directory keeps — is reported.
func taskGitFor(task tasks.Task, info *taskGitInfo) *taskGitInfo {
	if info == nil || task.State != tasks.StateStop {
		return info
	}
	if info.Repo == "" && info.RepoURL == "" {
		return nil
	}
	return &taskGitInfo{Repo: info.Repo, RepoURL: info.RepoURL}
}

// refuseCrossSite answers 403 to a request another site's page made. The
// task routes are unauthenticated like the rest of /api/*, but unlike the
// others GET /api/tasks has a heavy side effect — every host is dialed and
// runs the collection script, and `gh pr view` runs per directory — which an
// <img> on any page the operator has open could otherwise trigger. See
// docs/security/tasks.md.
func refuseCrossSite(w http.ResponseWriter, r *http.Request) bool {
	return RefuseCrossSite(w, r)
}

// RefuseCrossSite applies the shared browser authority policy.
func RefuseCrossSite(w http.ResponseWriter, r *http.Request) bool {
	return requestsecurity.Refuse(w, r)
}

func taskGitKey(host, cwd string) string {
	return host + "\x00" + cwd
}

// taskGitTarget is one (host, directory) whose git metadata a response
// needs, and whether it needs the pull request too.
type taskGitTarget struct {
	host, cwd string
	withPR    bool
}

// taskGitTargets lists each (host, directory) the tasks of hosts that were
// collected use, once, in the order they first appear. A directory needs its
// pull request when any running task uses it.
func taskGitTargets(list []tasks.Task, collected map[string]bool) []taskGitTarget {
	var targets []taskGitTarget
	index := map[string]int{}
	for _, task := range list {
		if task.CWD == "" || !collected[task.Host] {
			continue
		}
		key := taskGitKey(task.Host, task.CWD)
		i, seen := index[key]
		if !seen {
			i = len(targets)
			index[key] = i
			targets = append(targets, taskGitTarget{host: task.Host, cwd: task.CWD})
		}
		targets[i].withPR = targets[i].withPR || task.State != tasks.StateStop
	}
	return targets
}

func (h *Handler) taskGitSemaphore() chan struct{} {
	h.taskGitSemOnce.Do(func() { h.taskGitSem = make(chan struct{}, taskGitLookupConcurrency) })
	return h.taskGitSem
}

// taskGitInfos looks up git metadata once per (host, directory), serving
// repeats and stale entries without blocking callers via the shared swrCache.
// The pull request is looked up only for a directory a running task uses:
// taskGitFor never reports one for a stopped task.
func (h *Handler) taskGitInfos(
	ctx context.Context, list []tasks.Task, collected map[string]bool,
) map[string]*taskGitInfo {
	targets := taskGitTargets(list, collected)
	results := make(map[string]*taskGitInfo, len(targets))
	var (
		wg sync.WaitGroup
		mu sync.Mutex
	)
	sem := h.taskGitSemaphore()
	for _, t := range targets {
		wg.Add(1)
		go func(t taskGitTarget) {
			defer wg.Done()
			key := taskGitKey(t.host, t.cwd)
			accept := func(entry taskGitCacheEntry) bool { return entry.withPR || !t.withPR }
			entry, _ := h.taskGitCache.GetOrLoad(
				ctx, key, accept,
				func(loadCtx context.Context, prev taskGitCacheEntry, hasPrev bool) (taskGitCacheEntry, bool) {
					select {
					case sem <- struct{}{}:
						defer func() { <-sem }()
					case <-loadCtx.Done():
						return taskGitCacheEntry{}, false
					}
					needPR := t.withPR || (hasPrev && prev.withPR)
					info, cacheable := h.resolveTaskGit(loadCtx, t.host, t.cwd, needPR)
					return taskGitCacheEntry{info: info, withPR: needPR}, cacheable && loadCtx.Err() == nil
				},
			)
			mu.Lock()
			results[key] = entry.info
			mu.Unlock()
		}(t)
	}
	wg.Wait()
	return results
}

// resolveTaskGit delegates to a test-injected taskGitLookup when present, or
// calls lookupTaskGitWithStatus so transient SSH/timeout failures do not
// poison the cache for 30 s.
func (h *Handler) resolveTaskGit(ctx context.Context, host, cwd string, withPR bool) (*taskGitInfo, bool) {
	if h.taskGitLookup != nil {
		return h.taskGitLookup(ctx, host, cwd, withPR), true
	}
	return h.lookupTaskGitWithStatus(ctx, host, cwd, withPR)
}

// lookupTaskGit resolves one directory's git metadata, or nil when it is not
// in a repository or cannot be inspected. host is "" for the panemux host.
// The pull request is looked up only when withPR is set.
func (h *Handler) lookupTaskGit(ctx context.Context, host, cwd string, withPR bool) *taskGitInfo {
	info, _ := h.lookupTaskGitWithStatus(ctx, host, cwd, withPR)
	return info
}

func (h *Handler) lookupTaskGitWithStatus(ctx context.Context, host, cwd string, withPR bool) (*taskGitInfo, bool) {
	var (
		gitCtx session.GitContext
		err    error
	)
	if host == "" {
		if err = gitExistsFn(); err != nil {
			return nil, true
		}
		gitCtx, err = h.inspectLocalGitContext(cwd)
	} else {
		lookupCtx, cancel := context.WithTimeout(ctx, taskGitLookupTimeout)
		defer cancel()
		gitCtx, err = h.tasks.InspectGitContext(lookupCtx, host, cwd)
	}
	if err != nil {
		if host == "" {
			return nil, true
		}
		var gitErr *session.GitContextError
		return nil, errors.As(err, &gitErr) && gitErr.Cause == session.GitContextCauseNotGitRepo
	}

	info := &taskGitInfo{
		Repo:    gitCtx.Repo,
		RepoURL: h.repoPageURLFromOriginURL(gitCtx.OriginURL),
		Branch:  gitCtx.Branch,
	}
	prTitle := ""
	if withPR {
		pr, err := h.lookupPullRequest(ctx, host != "", cwd, gitCtx, prTaskFields)
		if errors.Is(err, errGHUnknownJSONField) {
			// A gh older than 2.72.0: keep the PR link the pane header shows,
			// without the issues and the title this gh cannot give.
			pr, err = h.lookupPullRequest(ctx, host != "", cwd, gitCtx, prBasicFields)
		}
		if err == nil {
			info.PRURL, info.PRNumber = strings.TrimSpace(pr.URL), pr.Number
			info.Issues = closingIssueLinks(pr)
			prTitle = pr.Title
		}
	}
	info.Autolinks = autolinkRefs(h.cfg.TaskDashboard.Autolinks, gitCtx.Branch, prTitle)
	return info, true
}

// HostExecution is the shared execution owner used by both boards.
func (h *Handler) HostExecution() *hostexec.Pool { return h.execution }

// collectTaskSnapshot also supports handlers embedded without a stream server.
func (h *Handler) collectTaskSnapshot(ctx context.Context) tasks.Snapshot {
	generation := h.beginHostCollection()
	collect := h.taskSnapshot
	if collect == nil {
		collect = h.tasks.Collect
	}
	snapshot := collect(ctx)
	if h.taskSnapshot == nil {
		for _, result := range snapshot.Hosts {
			h.acceptHostResult(generation, result)
		}
	}
	return snapshot
}
