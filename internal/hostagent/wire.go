package hostagent

import (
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

// dispositionForProtocol classifies the agent protocol before any RPC starts.
// Protocol 2 is the one-release JSON Lines transition: it is not a gRPC peer,
// but panemux keeps observing through the pre-existing SSH exec collector and
// marks the agent outdated. Numeric N−2 would otherwise be incompatible; this
// explicit exception disappears when protocol 2 is no longer supported.
func dispositionForProtocol(protocol int) protocolDisposition {
	switch protocol {
	case Protocol, Protocol - 1:
		return protocolGRPC
	case 2:
		return protocolExecFallback
	default:
		return protocolIncompatible
	}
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
	host := &hostagentpb.HostResult{
		Name:        msg.Host.Name,
		Status:      string(msg.Host.Status),
		Error:       msg.Host.Error,
		CollectedAt: protoTime(msg.Host.CollectedAt),
	}
	for _, file := range msg.Host.UnreadableStateFiles {
		item := &hostagentpb.UnreadableStateFile{
			File:       file.File,
			Reason:     string(file.Reason),
			Detail:     file.Detail,
			Pid:        int32(file.PID),
			SourceName: file.SourceName,
		}
		if file.Location != nil {
			item.Location = locationToProto(*file.Location)
		}
		host.UnreadableStateFiles = append(host.UnreadableStateFiles, item)
	}
	for _, board := range msg.Host.BoardAgents {
		host.BoardAgents = append(host.BoardAgents, &hostagentpb.BoardAgent{
			Agent:    string(board.Agent),
			Location: locationToProto(board.Location),
			Pid:      int32(board.PID),
		})
	}
	if len(msg.Host.CollectAvailability) != 0 {
		host.Availability = make(map[string]*hostagentpb.Availability, len(msg.Host.CollectAvailability))
		for id, availability := range msg.Host.CollectAvailability {
			host.Availability[string(id)] = &hostagentpb.Availability{
				Agent:           string(availability.Agent),
				Capability:      string(availability.Capability),
				Status:          string(availability.Status),
				Reason:          string(availability.Reason),
				Detail:          availability.Detail,
				ObservedVersion: availability.ObservedVersion,
			}
		}
	}
	result := &hostagentpb.Snapshot{Host: host}
	for _, task := range msg.Tasks {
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
			Pid:           int32(task.PID),
			StatusSince:   protoTime(task.StatusSince),
			StartedAt:     protoTime(task.StartedAt),
		}
		if task.Log != nil {
			item.Log = &hostagentpb.LogVersion{File: task.Log.File, ModTime: task.Log.ModTime, Size: task.Log.Size}
		}
		result.Tasks = append(result.Tasks, item)
	}
	return result
}

func messageFromProto(snapshot *hostagentpb.Snapshot) (Message, error) {
	var result Message
	if snapshot == nil || snapshot.Host == nil {
		return result, fmt.Errorf("invalid observation snapshot")
	}
	host := snapshot.Host
	collectedAt, err := wireTime(host.CollectedAt)
	if err != nil {
		return result, err
	}
	result.Host = domainagent.HostResult{
		Name:                host.GetName(),
		Status:              domainagent.HostStatus(host.GetStatus()),
		Error:               host.GetError(),
		CollectedAt:         collectedAt,
		BoardAgents:         make([]domainagent.BoardAgent, 0, len(host.BoardAgents)),
		CollectAvailability: make(map[domainagent.ID]domainagent.Availability, len(host.Availability)),
	}
	for _, item := range host.UnreadableStateFiles {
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
		result.Host.UnreadableStateFiles = append(result.Host.UnreadableStateFiles, file)
	}
	for _, item := range host.BoardAgents {
		result.Host.BoardAgents = append(result.Host.BoardAgents, domainagent.BoardAgent{
			Agent:    domainagent.ID(item.GetAgent()),
			Location: locationFromProto(item.Location),
			PID:      int(item.GetPid()),
		})
	}
	for id, item := range host.Availability {
		result.Host.CollectAvailability[domainagent.ID(id)] = domainagent.Availability{
			Agent:           domainagent.ID(item.GetAgent()),
			Capability:      domainagent.Capability(item.GetCapability()),
			Status:          domainagent.AvailabilityStatus(item.GetStatus()),
			Reason:          domainagent.AvailabilityReason(item.GetReason()),
			Detail:          item.GetDetail(),
			ObservedVersion: item.GetObservedVersion(),
		}
	}
	for _, item := range snapshot.Tasks {
		statusSince, err := wireTime(item.StatusSince)
		if err != nil {
			return Message{}, err
		}
		startedAt, err := wireTime(item.StartedAt)
		if err != nil {
			return Message{}, err
		}
		task := domainagent.Task{
			Host:          item.GetHost(),
			ID:            item.GetId(),
			Agent:         item.GetAgent(),
			SessionID:     item.GetSessionId(),
			CWD:           item.GetCwd(),
			State:         domainagent.State(item.GetState()),
			WaitingFor:    item.GetWaitingFor(),
			WaitSignature: item.GetWaitSignature(),
			Location:      locationFromProto(item.Location),
			PID:           int(item.GetPid()),
			StatusSince:   statusSince,
			StartedAt:     startedAt,
		}
		if item.Log != nil {
			task.Log = &domainagent.LogVersion{File: item.Log.GetFile(), ModTime: item.Log.GetModTime(), Size: item.Log.GetSize()}
		}
		result.Tasks = append(result.Tasks, task)
	}
	return result, nil
}
