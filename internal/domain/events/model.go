// Package events is the task event publisher (issue #293): it observes
// the running tasks on every host through the task application while the task
// event stream has a subscriber, and publishes every change in their state
// as an ordered frame. It only observes and publishes; what a change means
// is each receiver's decision. docs/backend/tasks/events.md is the
// specification.
package events

import (
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"panemux/internal/domain/agent"
)

// This file is what the stream publishes, and the model it is derived from:
// what was last observed on each host, and the stream position.

// HostPending is a host whose observation has started and that has not
// answered yet. Only the task event stream uses it.
const HostPending agent.HostStatus = "pending"

// FrameType is a task event frame's `type`.
type FrameType string

// Frame types.
const (
	FrameSnapshot FrameType = "snapshot"
	FrameTask     FrameType = "task"
	FrameHost     FrameType = "host"
	// FrameTouch says a topic changed outside task observation; receivers
	// read it again rather than polling it.
	FrameTouch FrameType = "touch"
	// FrameAvailability carries one host's agent availability as REST would
	// compute it now.
	FrameAvailability FrameType = "availability"
	// FrameHostTool carries one host tool's last known state and installer
	// revision.
	FrameHostTool FrameType = "host_tool"
)

// Topic is what a touch frame says changed.
type Topic string

// Topics.
const (
	// TopicTasks is the task list's records, summaries, launches and tools.
	TopicTasks Topic = "tasks"
	// TopicSessions is the panes' sessions and their state.
	TopicSessions Topic = "sessions"
)

// FrameOp is a task or host frame's `op`.
type FrameOp string

// Frame ops.
const (
	OpAdded   FrameOp = "added"
	OpChanged FrameOp = "changed"
	OpRemoved FrameOp = "removed"
)

// TaskView is what the stream publishes about one running task. A change is
// a view that differs from the previous one in anything but StatusSince.
// It carries no conversation text, prompt, command line or process ID.
type TaskView struct {
	// StatusSince is carried as of the change and never compared: it is
	// converted from the host's clock on every collection.
	StatusSince *time.Time     `json:"status_since,omitempty"`
	ID          string         `json:"id"`
	Host        string         `json:"host"`
	Agent       string         `json:"agent"`
	SessionID   string         `json:"session_id,omitempty"`
	CWD         string         `json:"cwd,omitempty"`
	State       agent.State    `json:"state"`
	WaitingFor  string         `json:"waiting_for,omitempty"`
	WaitID      string         `json:"wait_id,omitempty"`
	Location    agent.Location `json:"location"`
}

// HostView is what the stream publishes about one host.
type HostView struct {
	Name   string           `json:"name"`
	Status agent.HostStatus `json:"status"`
	Error  string           `json:"error,omitempty"`
}

// AvailabilityView is one host's agent availability, in the same shape
// GET /api/tasks serves on the host.
type AvailabilityView struct {
	Host         string               `json:"host"`
	Availability []agent.Availability `json:"availability"`
}

// HostToolState is the wire form of a host tool state. internal/hosttools
// owns the meaning; the event stream owns this contract.
type HostToolState struct {
	Version           string `json:"version,omitempty"`
	Status            string `json:"status"`
	Error             string `json:"error,omitempty"`
	AutoError         string `json:"auto_error,omitempty"`
	AutoSettingsError string `json:"auto_settings_error,omitempty"`
	AutoUpdate        bool   `json:"auto_update"`
	AutoUpdated       bool   `json:"auto_updated,omitempty"`
}

// HostToolView is one tool on one host as the stream last knew it. Revision
// changes after installer attempts, including partial failures.
type HostToolView struct {
	Host     string        `json:"host"`
	Tool     string        `json:"tool"`
	State    HostToolState `json:"state"`
	Revision uint64        `json:"revision"`
}

// Frame is one frame of the task event stream.
type Frame struct {
	// Task, Host, Op and PrevState are a task or host frame's.
	Task      *TaskView
	Host      *HostView
	Type      FrameType
	Epoch     string
	Op        FrameOp
	PrevState agent.State
	// Topic is a touch frame's.
	Topic Topic
	// AvailabilityView and HostTool are their frames'. Hosts, Tasks,
	// Availability and HostTools are a snapshot's.
	AvailabilityView *AvailabilityView
	HostTool         *HostToolView
	Hosts            []HostView
	Tasks            []TaskView
	Availability     []AvailabilityView
	HostTools        []HostToolView
	Seq              uint64
}

type snapshotFrameJSON struct {
	Type         FrameType          `json:"type"`
	Epoch        string             `json:"epoch"`
	Hosts        []HostView         `json:"hosts"`
	Tasks        []TaskView         `json:"tasks"`
	Availability []AvailabilityView `json:"availability"`
	HostTools    []HostToolView     `json:"host_tools"`
	Seq          uint64             `json:"seq"`
}

type touchFrameJSON struct {
	Type  FrameType `json:"type"`
	Epoch string    `json:"epoch"`
	Topic Topic     `json:"topic"`
	Seq   uint64    `json:"seq"`
}

type availabilityFrameJSON struct {
	Type         FrameType            `json:"type"`
	Epoch        string               `json:"epoch"`
	Host         string               `json:"host"`
	Availability []agent.Availability `json:"availability"`
	Seq          uint64               `json:"seq"`
}

type hostToolFrameJSON struct {
	Type     FrameType     `json:"type"`
	Epoch    string        `json:"epoch"`
	Host     string        `json:"host"`
	Tool     string        `json:"tool"`
	State    HostToolState `json:"state"`
	Revision uint64        `json:"revision"`
	Seq      uint64        `json:"seq"`
}

type changeFrameJSON struct {
	Task      *TaskView   `json:"task,omitempty"`
	Host      *HostView   `json:"host,omitempty"`
	Type      FrameType   `json:"type"`
	Epoch     string      `json:"epoch"`
	Op        FrameOp     `json:"op"`
	PrevState agent.State `json:"prev_state,omitempty"`
	Seq       uint64      `json:"seq"`
}

// MarshalJSON writes the fields of the frame's type only.
func (f Frame) MarshalJSON() ([]byte, error) {
	var v any
	switch f.Type {
	case FrameTouch:
		v = touchFrameJSON{Type: f.Type, Epoch: f.Epoch, Seq: f.Seq, Topic: f.Topic}
	case FrameAvailability:
		v = availabilityFrameJSON{Type: f.Type, Epoch: f.Epoch, Seq: f.Seq,
			Host: f.AvailabilityView.Host, Availability: f.AvailabilityView.Availability}
	case FrameHostTool:
		v = hostToolFrameJSON{Type: f.Type, Epoch: f.Epoch, Seq: f.Seq,
			Host: f.HostTool.Host, Tool: f.HostTool.Tool, Revision: f.HostTool.Revision, State: f.HostTool.State}
	case FrameSnapshot:
		hosts, views := f.Hosts, f.Tasks
		if hosts == nil {
			hosts = []HostView{}
		}
		if views == nil {
			views = []TaskView{}
		}
		availability, hostTools := f.Availability, f.HostTools
		if availability == nil {
			availability = []AvailabilityView{}
		}
		if hostTools == nil {
			hostTools = []HostToolView{}
		}
		v = snapshotFrameJSON{Type: f.Type, Epoch: f.Epoch, Seq: f.Seq, Hosts: hosts, Tasks: views,
			Availability: availability, HostTools: hostTools}
	default:
		v = changeFrameJSON{Type: f.Type, Epoch: f.Epoch, Seq: f.Seq, Op: f.Op,
			PrevState: f.PrevState, Task: f.Task, Host: f.Host}
	}
	out, err := json.Marshal(v)
	// Every field is a string, a number, a time.Time from a Unix-seconds
	// clock, or a struct of them.
	//coverage:exempt nothing in a frame can fail to marshal
	if err != nil {
		return nil, fmt.Errorf("marshal task event frame: %w", err)
	}
	return out, nil
}

// eventHost is one host as the model last observed it.
type eventHost struct {
	tasks map[string]TaskView
	view  HostView
}

// eventModel is what the publisher last observed and the stream position.
// It is not safe for concurrent use; the Publisher serializes it.
type eventModel struct {
	hosts map[string]*eventHost
	// availabilityRetired and hostToolsRetired are the hosts whose derived
	// values were dropped with their removal. They let answers that arrive
	// late stay dropped, while values that arrive before the model first
	// learns the hosts are still kept.
	availabilityRetired map[string]bool
	hostToolsRetired    map[string]bool
	availability        map[string][]agent.Availability
	hostTools           map[string]HostToolView
	epoch               string
	seq                 uint64
}

func newEventModel(epoch string) *eventModel {
	return &eventModel{epoch: epoch, hosts: map[string]*eventHost{},
		availability: map[string][]agent.Availability{}, availabilityRetired: map[string]bool{},
		hostTools: map[string]HostToolView{}, hostToolsRetired: map[string]bool{}}
}

func (m *eventModel) next(f Frame) Frame {
	m.seq++
	f.Epoch = m.epoch
	f.Seq = m.seq
	return f
}

func (m *eventModel) hostFrame(op FrameOp, view HostView) Frame {
	return m.next(Frame{Type: FrameHost, Op: op, Host: &view})
}

func (m *eventModel) taskFrame(op FrameOp, prev agent.State, view TaskView) Frame {
	return m.next(Frame{Type: FrameTask, Op: op, PrevState: prev, Task: &view})
}

// applyAvailability records one host's availability and publishes it when it
// changed. The slice is copied: a probe answer must not mutate a published frame.
func (m *eventModel) applyAvailability(host string, items []agent.Availability) []Frame {
	if m.availabilityRetired[host] {
		return nil
	}
	items = slices.Clone(items)
	if slices.Equal(m.availability[host], items) {
		return nil
	}
	m.availability[host] = items
	view := AvailabilityView{Host: host, Availability: items}
	return []Frame{m.next(Frame{Type: FrameAvailability, AvailabilityView: &view})}
}

// applyHostTool records one host tool's state and revision and publishes it
// when either changed.
func (m *eventModel) applyHostTool(view HostToolView) []Frame {
	if m.hostToolsRetired[view.Host] {
		return nil
	}
	key := view.Host + "\x00" + view.Tool
	if m.hostTools[key] == view {
		return nil
	}
	m.hostTools[key] = view
	return []Frame{m.next(Frame{Type: FrameHostTool, HostTool: &view})}
}

// removeHost drops one host and its derived answers, after each of its tasks.
func (m *eventModel) removeHost(name string) []Frame {
	h := m.hosts[name]
	var frames []Frame
	if h != nil {
		for _, id := range sortedTaskIDs(h.tasks) {
			view := h.tasks[id]
			frames = append(frames, m.taskFrame(OpRemoved, view.State, view))
		}
	}
	delete(m.hosts, name)
	delete(m.availability, name)
	for key, tool := range m.hostTools {
		if tool.Host == name {
			delete(m.hostTools, key)
		}
	}
	m.availabilityRetired[name] = true
	m.hostToolsRetired[name] = true
	if h == nil {
		return nil
	}
	return append(frames, m.hostFrame(OpRemoved, h.view))
}

// replaceHosts retires and immediately re-adds configured identities whose
// name stayed in the host list. The removal frame is what drops their derived
// answers in every receiving tab.
func (m *eventModel) replaceHosts(names []string) []Frame {
	var frames []Frame
	for _, name := range names {
		frames = append(frames, m.removeHost(name)...)
		delete(m.availabilityRetired, name)
		delete(m.hostToolsRetired, name)
		h := &eventHost{view: HostView{Name: name, Status: HostPending}, tasks: map[string]TaskView{}}
		m.hosts[name] = h
		frames = append(frames, m.hostFrame(OpAdded, h.view))
	}
	return frames
}

// syncHosts makes the model's hosts names: a host no longer listed is
// removed, after each of its tasks, and a new one is added as pending.
func (m *eventModel) syncHosts(names []string) []Frame {
	keep := make(map[string]bool, len(names))
	for _, name := range names {
		keep[name] = true
	}
	var frames []Frame
	for _, name := range m.sortedHostNames() {
		if keep[name] {
			continue
		}
		frames = append(frames, m.removeHost(name)...)
	}
	added := append([]string(nil), names...)
	sort.Strings(added)
	for _, name := range added {
		if _, ok := m.hosts[name]; ok {
			continue
		}
		delete(m.availabilityRetired, name)
		delete(m.hostToolsRetired, name)
		h := &eventHost{view: HostView{Name: name, Status: HostPending}, tasks: map[string]TaskView{}}
		m.hosts[name] = h
		frames = append(frames, m.hostFrame(OpAdded, h.view))
	}
	return frames
}

// markPending makes every host pending, as observation starts again.
func (m *eventModel) markPending() []Frame {
	var frames []Frame
	for _, name := range m.sortedHostNames() {
		h := m.hosts[name]
		if h.view.Status == HostPending {
			continue
		}
		h.view = HostView{Name: name, Status: HostPending}
		frames = append(frames, m.hostFrame(OpChanged, h.view))
	}
	return frames
}

// applyHost records one observation of a host. A host that did not answer
// publishes its status only and keeps its tasks as last observed; one that
// did publishes the difference from them.
func (m *eventModel) applyHost(name string, result agent.HostResult, observed []agent.Task) []Frame {
	h, ok := m.hosts[name]
	if !ok {
		return nil
	}
	var frames []Frame
	view := HostView{Name: name, Status: result.Status, Error: result.Error}
	if view != h.view {
		h.view = view
		frames = append(frames, m.hostFrame(OpChanged, view))
	}
	if result.Status != agent.HostOK {
		return frames
	}

	current := make(map[string]agent.Task, len(observed))
	for _, task := range observed {
		if task.State == agent.StateStop {
			continue
		}
		if _, dup := current[task.ID]; !dup {
			current[task.ID] = task
		}
	}
	for _, id := range sortedTaskIDs(h.tasks) {
		if _, still := current[id]; still {
			continue
		}
		prev := h.tasks[id]
		delete(h.tasks, id)
		frames = append(frames, m.taskFrame(OpRemoved, prev.State, prev))
	}
	ids := make([]string, 0, len(current))
	for id := range current {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		prev, known := h.tasks[id]
		next := m.view(current[id], prev, known)
		h.tasks[id] = next
		switch {
		case !known:
			frames = append(frames, m.taskFrame(OpAdded, "", next))
		case !sameView(prev, next):
			frames = append(frames, m.taskFrame(OpChanged, prev.State, next))
		}
		// The wait ID of a new unsigned wait is the position of the frame
		// that publishes it, known only once that frame has its seq.
		if next.WaitID == pendingWaitID {
			next.WaitID = unsignedWaitID(m.epoch, m.seq)
			h.tasks[id] = next
			frames[len(frames)-1].Task.WaitID = next.WaitID
		}
	}
	return frames
}

// pendingWaitID stands for an unsigned wait ID not yet assigned. A wait
// always publishes a frame when it starts, which assigns it.
const pendingWaitID = "\x00pending"

func unsignedWaitID(epoch string, seq uint64) string {
	return fmt.Sprintf("e1-%s-%d", epoch, seq)
}

// view reduces an observed task to its view. prev is the task's previous
// view when known.
func (m *eventModel) view(task agent.Task, prev TaskView, known bool) TaskView {
	v := TaskView{
		StatusSince: task.StatusSince,
		ID:          task.ID,
		Host:        task.Host,
		Agent:       task.Agent,
		SessionID:   task.SessionID,
		CWD:         task.CWD,
		State:       task.State,
		Location:    task.Location,
	}
	if task.State != agent.StateWait {
		return v
	}
	v.WaitingFor = task.WaitingFor
	switch {
	case task.WaitSignature != "":
		v.WaitID = task.WaitSignature
	case known && prev.State == agent.StateWait && prev.WaitingFor == task.WaitingFor && isUnsignedWaitID(prev.WaitID):
		v.WaitID = prev.WaitID
	default:
		v.WaitID = pendingWaitID
	}
	return v
}

func isUnsignedWaitID(id string) bool {
	return strings.HasPrefix(id, "e1-")
}

// sameView compares two views without StatusSince.
func sameView(a, b TaskView) bool {
	a.StatusSince, b.StatusSince = nil, nil
	return a == b
}

func (m *eventModel) snapshot() Frame {
	f := Frame{Type: FrameSnapshot, Epoch: m.epoch, Seq: m.seq, Hosts: []HostView{}, Tasks: []TaskView{},
		Availability: []AvailabilityView{}, HostTools: []HostToolView{}}
	for _, name := range m.sortedHostNames() {
		h := m.hosts[name]
		f.Hosts = append(f.Hosts, h.view)
		for _, id := range sortedTaskIDs(h.tasks) {
			f.Tasks = append(f.Tasks, h.tasks[id])
		}
	}
	for _, name := range m.sortedHostNames() {
		if items, ok := m.availability[name]; ok {
			f.Availability = append(f.Availability, AvailabilityView{Host: name, Availability: slices.Clone(items)})
		}
	}
	for _, key := range sortedKeys(m.hostTools) {
		f.HostTools = append(f.HostTools, m.hostTools[key])
	}
	slices.SortFunc(f.Tasks, func(a, b TaskView) int { return strings.Compare(a.ID, b.ID) })
	return f
}

func sortedKeys[V any](values map[string]V) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func (m *eventModel) sortedHostNames() []string {
	names := make([]string, 0, len(m.hosts))
	for name := range m.hosts {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func sortedTaskIDs(views map[string]TaskView) []string {
	ids := make([]string, 0, len(views))
	for id := range views {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}
