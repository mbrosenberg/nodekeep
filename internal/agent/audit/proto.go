package audit

import (
	"google.golang.org/protobuf/types/known/timestamppb"

	nodekeepv1 "github.com/mbrosenberg/nodekeep/internal/gen/nodekeep/v1"
)

var classes = map[string]nodekeepv1.ActionClass{
	"read":        nodekeepv1.ActionClass_ACTION_CLASS_READ,
	"mutate":      nodekeepv1.ActionClass_ACTION_CLASS_MUTATE,
	"destructive": nodekeepv1.ActionClass_ACTION_CLASS_DESTRUCTIVE,
}

// ToProto converts an event for transport.
func ToProto(event Event) *nodekeepv1.AuditEvent {
	message := &nodekeepv1.AuditEvent{
		Sequence:    event.Sequence,
		EventTime:   timestamppb.New(event.Time),
		Action:      event.Action,
		ActionClass: classes[event.Class],
		Decision:    nodekeepv1.Decision_DECISION_DENY,
		Reason:      event.Reason,
		PrevHash:    event.PrevHash,
		Hash:        event.Hash,
	}
	if event.Allowed {
		message.Decision = nodekeepv1.Decision_DECISION_ALLOW
	}
	if event.Peer != nil {
		message.Peer = &nodekeepv1.PeerCredentials{Uid: event.Peer.UID, Gid: event.Peer.GID, Pid: event.Peer.PID}
	}
	return message
}

// FromProto reverses ToProto. The result passes Verify if the original does.
func FromProto(message *nodekeepv1.AuditEvent) Event {
	event := Event{
		Record: Record{
			Action:  message.GetAction(),
			Allowed: message.GetDecision() == nodekeepv1.Decision_DECISION_ALLOW,
			Reason:  message.GetReason(),
		},
		Sequence: message.GetSequence(),
		Time:     message.GetEventTime().AsTime(),
		PrevHash: message.GetPrevHash(),
		Hash:     message.GetHash(),
	}
	for name, class := range classes {
		if class == message.GetActionClass() {
			event.Class = name
		}
	}
	if peer := message.GetPeer(); peer != nil {
		event.Peer = &Peer{UID: peer.GetUid(), GID: peer.GetGid(), PID: peer.GetPid()}
	}
	return event
}
