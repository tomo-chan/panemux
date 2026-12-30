package hostagent

import (
	"errors"
	"fmt"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	domainagent "panemux/internal/domain/agent"
	"panemux/internal/hostagent/hostagentpb"
)

type protocolDisposition int

const (
	protocolIncompatible protocolDisposition = iota
	protocolGRPC
	protocolExecFallback
)

// firstGRPCProtocol is the first protocol number ever served over gRPC.
// Earlier numbers cannot speak this transport even when one of them is
// numerically N−1.
const firstGRPCProtocol = 4

// dispositionForProtocol classifies the agent protocol before any RPC starts.
// Protocol 2 is the one-release JSON Lines transition: it is not a gRPC peer,
// but panemux keeps observing through the pre-existing SSH exec collector and
// marks the agent outdated. Numeric N−2 would otherwise be incompatible; this
// explicit exception disappears when protocol 2 is no longer supported.
func dispositionForProtocol(protocol int) protocolDisposition {
	return dispositionForProtocolAt(protocol, Protocol)
}

func dispositionForProtocolAt(protocol, current int) protocolDisposition {
	if (protocol == current || protocol == current-1) && protocol >= firstGRPCProtocol {
		return protocolGRPC
	}
	if protocol == 2 {
		return protocolExecFallback
	}
	return protocolIncompatible
}

func protoTime(at *time.Time) *timestamppb.Timestamp {
	if at == nil {
		return nil
	}
	return timestamppb.New(*at)
}

func wireTime(at *timestamppb.Timestamp) (*time.Time, error) {
	if at == nil {
		return nil, nil
	}
	if err := at.CheckValid(); err != nil {
		return nil, fmt.Errorf("invalid observation timestamp: %w", err)
	}
	result := at.AsTime()
	return &result, nil
}

func locationToProto(location domainagent.Location) *hostagentpb.Location {
	return &hostagentpb.Location{
		Kind:        string(location.Kind),
		TmuxSession: location.TmuxSession,
		PaneId:      location.PaneID,
		Attachable:  location.Attachable,
	}
}

func locationFromProto(location *hostagentpb.Location) domainagent.Location {
	if location == nil {
		return domainagent.Location{}
	}
	return domainagent.Location{
		Kind:        domainagent.LocationKind(location.GetKind()),
		TmuxSession: location.GetTmuxSession(),
		PaneID:      location.GetPaneId(),
		Attachable:  location.GetAttachable(),
	}
}

func snapshotToProto(msg Message) *hostagentpb.Snapshot {
	result := &hostagentpb.Snapshot{Host: hostResultToProto(msg.Host)}
	for _, task := range msg.Tasks {
		result.Tasks = append(result.Tasks, taskToProto(task))
	}
	return result
}

func hostResultToProto(source domainagent.HostResult) *hostagentpb.HostResult {
	host := &hostagentpb.HostResult{
		Name:        source.Name,
		Status:      string(source.Status),
		Error:       source.Error,
		CollectedAt: protoTime(source.CollectedAt),
	}
	for _, file := range source.UnreadableStateFiles {
		host.UnreadableStateFiles = append(host.UnreadableStateFiles, unreadableFileToProto(file))
	}
	for _, board := range source.BoardAgents {
		host.BoardAgents = append(host.BoardAgents, &hostagentpb.BoardAgent{
			Agent:    string(board.Agent),
			Location: locationToProto(board.Location),
			Pid:      int64(board.PID),
		})
	}
	if len(source.CollectAvailability) == 0 {
		return host
	}
	host.Availability = make(map[string]*hostagentpb.Availability, len(source.CollectAvailability))
	for id, availability := range source.CollectAvailability {
		host.Availability[string(id)] = availabilityToProto(availability)
	}
	return host
}

func unreadableFileToProto(file domainagent.UnreadableStateFile) *hostagentpb.UnreadableStateFile {
	item := &hostagentpb.UnreadableStateFile{
		File:       file.File,
		Reason:     string(file.Reason),
		Detail:     file.Detail,
		Pid:        int64(file.PID),
		SourceName: file.SourceName,
	}
	if file.Location != nil {
		item.Location = locationToProto(*file.Location)
	}
	return item
}

func availabilityToProto(availability domainagent.Availability) *hostagentpb.Availability {
	return &hostagentpb.Availability{
		Agent:           string(availability.Agent),
		Capability:      string(availability.Capability),
		Status:          string(availability.Status),
		Reason:          string(availability.Reason),
		Detail:          availability.Detail,
		ObservedVersion: availability.ObservedVersion,
	}
}

func taskToProto(task domainagent.Task) *hostagentpb.Task {
	item := &hostagentpb.Task{
		Host:          task.Host,
		Id:            task.ID,
		Agent:         task.Agent,
		SessionId:     task.SessionID,
		Cwd:           task.CWD,
		State:         string(task.State),
		WaitingFor:    task.WaitingFor,
		WaitSignature: task.WaitSignature,
		Location:      locationToProto(task.Location),
		Pid:           int64(task.PID),
		StatusSince:   protoTime(task.StatusSince),
		StartedAt:     protoTime(task.StartedAt),
	}
	if task.Log != nil {
		item.Log = &hostagentpb.LogVersion{File: task.Log.File, ModTime: task.Log.ModTime, Size: task.Log.Size}
	}
	return item
}

func messageFromProto(snapshot *hostagentpb.Snapshot) (Message, error) {
	var result Message
	if snapshot == nil || snapshot.Host == nil {
		return result, errors.New("invalid observation snapshot")
	}
	host, err := hostResultFromProto(snapshot.Host)
	if err != nil {
		return Message{}, err
	}
	result.Host = host
	for _, item := range snapshot.Tasks {
		task, err := taskFromProto(item)
		if err != nil {
			return Message{}, err
		}
		result.Tasks = append(result.Tasks, task)
	}
	return result, nil
}

func hostResultFromProto(host *hostagentpb.HostResult) (domainagent.HostResult, error) {
	collectedAt, err := wireTime(host.CollectedAt)
	if err != nil {
		return domainagent.HostResult{}, err
	}
	result := domainagent.HostResult{
		Name:                host.GetName(),
		Status:              domainagent.HostStatus(host.GetStatus()),
		Error:               host.GetError(),
		CollectedAt:         collectedAt,
		BoardAgents:         make([]domainagent.BoardAgent, 0, len(host.BoardAgents)),
		CollectAvailability: make(map[domainagent.ID]domainagent.Availability, len(host.Availability)),
	}
	for _, item := range host.UnreadableStateFiles {
		result.UnreadableStateFiles = append(result.UnreadableStateFiles, unreadableFileFromProto(item))
	}
	for _, item := range host.BoardAgents {
		result.BoardAgents = append(result.BoardAgents, domainagent.BoardAgent{
			Agent:    domainagent.ID(item.GetAgent()),
			Location: locationFromProto(item.Location),
			PID:      int(item.GetPid()),
		})
	}
	for id, item := range host.Availability {
		result.CollectAvailability[domainagent.ID(id)] = availabilityFromProto(item)
	}
	return result, nil
}

func unreadableFileFromProto(item *hostagentpb.UnreadableStateFile) domainagent.UnreadableStateFile {
	file := domainagent.UnreadableStateFile{
		File:       item.GetFile(),
		Reason:     domainagent.UnreadableReason(item.GetReason()),
		Detail:     item.GetDetail(),
		PID:        int(item.GetPid()),
		SourceName: item.GetSourceName(),
	}
	if item.Location != nil {
		location := locationFromProto(item.Location)
		file.Location = &location
	}
	return file
}

func availabilityFromProto(item *hostagentpb.Availability) domainagent.Availability {
	return domainagent.Availability{
		Agent:           domainagent.ID(item.GetAgent()),
		Capability:      domainagent.Capability(item.GetCapability()),
		Status:          domainagent.AvailabilityStatus(item.GetStatus()),
		Reason:          domainagent.AvailabilityReason(item.GetReason()),
		Detail:          item.GetDetail(),
		ObservedVersion: item.GetObservedVersion(),
	}
}

func taskFromProto(item *hostagentpb.Task) (domainagent.Task, error) {
	statusSince, err := wireTime(item.StatusSince)
	if err != nil {
		return domainagent.Task{}, err
	}
	startedAt, err := wireTime(item.StartedAt)
	if err != nil {
		return domainagent.Task{}, err
	}
	task := domainagent.Task{
		Host:          item.GetHost(),
		ID:            item.GetId(),
		Agent:         item.GetAgent(),
		SessionID:     item.GetSessionId(),
		CWD:           item.GetCwd(),
		State:         domainagent.StateFromWire(item.GetState()),
		WaitingFor:    item.GetWaitingFor(),
		WaitSignature: item.GetWaitSignature(),
		Location:      locationFromProto(item.Location),
		PID:           int(item.GetPid()),
		StatusSince:   statusSince,
		StartedAt:     startedAt,
	}
	if item.Log != nil {
		task.Log = &domainagent.LogVersion{
			File:    item.Log.GetFile(),
			ModTime: item.Log.GetModTime(),
			Size:    item.Log.GetSize(),
		}
	}
	return task, nil
}
