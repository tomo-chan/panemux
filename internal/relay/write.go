// Package relay implements the host-to-host message relay's shared core:
// write identity, validation, and the idempotent Sink that writes into the
// local agmsg store exactly once for one source row.
package relay

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode"

	"panemux/internal/host"
)

// ErrInvalidWrite means the write can never be accepted as supplied. It is a
// permanent input or protocol error, not a reachability failure.
var ErrInvalidWrite = errors.New("invalid relay write")

// ErrWriteNotStored means one send attempt is known not to have stored the
// message. It does not say whether a retry can succeed; it only removes the
// uncertainty that would otherwise require a history lookup before the intent
// can be abandoned.
var ErrWriteNotStored = errors.New("relay write was not stored")

const maxOpaqueWriteLength = 1024

// MaxBodyBytes is the relay-wide body budget in bytes. It is deliberately far
// below the host-agent gRPC message cap so envelope overhead can never turn a
// permitted body into a transport-level ResourceExhausted failure.
const MaxBodyBytes = 1 << 20

// Source names the stream position a relay write carries. Host is the relay's
// host ID for ordinary rows (local or ssh:<key>), or the relay-notice prefix
// for synthetic non-delivery notices. RowID is opaque: agmsg exposes decimal
// strings in legacy stores and UUIDs in event stores, so equality is the only
// permitted operation.
type Source struct {
	Host  string `json:"host"`
	Team  string `json:"team"`
	RowID string `json:"row_id"`
}

// Write is one destination write. Team is repeated outside Source because the
// ID names the source stream position while the remaining fields are the
// destination write tuple.
type Write struct {
	Source Source `json:"source"`
	Team   string `json:"team"`
	From   string `json:"from"`
	To     string `json:"to"`
	Body   string `json:"body"`
}

var validAgmsgIdentifier = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)

// SystemID is the reserved transport identity whose rows are terminal for
// relaying.
const SystemID = "_system"

// CanonicalBody is the body form the pinned agmsg stdin and file interfaces
// store: every trailing LF is removed, while CR, spaces, leading LF, and
// embedded LF remain unchanged.
func CanonicalBody(body string) string {
	return strings.TrimRight(body, "\n")
}

// ValidateBody rejects bodies above the relay budget, bytes the shell-variable
// based public wrapper cannot represent unchanged, and bodies agmsg would
// normalize to empty.
func ValidateBody(body string) error {
	if len(body) > MaxBodyBytes {
		return fmt.Errorf("%w: message body exceeds the relay %d-byte limit", ErrInvalidWrite, MaxBodyBytes)
	}
	if strings.IndexByte(body, 0) >= 0 {
		return fmt.Errorf("%w: message body contains unsupported NUL byte", ErrInvalidWrite)
	}
	if CanonicalBody(body) == "" {
		return fmt.Errorf("%w: message body is empty after trailing newline normalization", ErrInvalidWrite)
	}
	return nil
}

// ValidIdentifier reports whether value uses the agmsg identifier alphabet
// shared by team names and relay protocol participants.
func ValidIdentifier(value string) bool {
	return validAgmsgIdentifier.MatchString(value)
}

func ValidateIdentifier(label, value string) error {
	if !ValidIdentifier(value) {
		return fmt.Errorf("%w: invalid %s %q: must match %s", ErrInvalidWrite, label, value, validAgmsgIdentifier)
	}
	return nil
}

// ValidHostID checks the relay protocol host identifier without normalizing
// the key. Connection keys share configuration's existing validation.
func ValidHostID(raw string) bool {
	if raw == host.Local.HostID() {
		return true
	}
	key, qualified := strings.CutPrefix(raw, "ssh:")
	return qualified && host.ValidateConnectionKey(key) == nil
}

// ValidateIdentity checks one agmsg identity in unqualified or name@hostID
// form. A qualified _system sender is rejected: the relay's own notices are
// terminal and must never be written as though another agent sent them.
func ValidateIdentity(label, raw string) error {
	name, hostID, qualified := strings.Cut(raw, "@")
	if !ValidIdentifier(name) || (qualified && (name == SystemID || !ValidHostID(hostID))) {
		return fmt.Errorf("%w: invalid %s %q", ErrInvalidWrite, label, raw)
	}
	return nil
}

func validateOpaque(label, value string) error {
	if value == "" {
		return fmt.Errorf("%w: %s is empty", ErrInvalidWrite, label)
	}
	if len(value) > maxOpaqueWriteLength {
		return fmt.Errorf("%w: %s exceeds %d bytes", ErrInvalidWrite, label, maxOpaqueWriteLength)
	}
	for _, r := range value {
		if unicode.IsControl(r) {
			return fmt.Errorf("%w: %s contains a control character", ErrInvalidWrite, label)
		}
	}
	return nil
}

// ValidateWrite applies the complete write contract before any state or
// agmsg side effect. Source.Host remains opaque rather than being validated
// as a host ID because synthetic notice streams use their own prefix.
func ValidateWrite(write Write) error {
	if err := validateOpaque("source host", write.Source.Host); err != nil {
		return err
	}
	if err := validateOpaque("row id", write.Source.RowID); err != nil {
		return err
	}
	if err := validateOpaque("source team", write.Source.Team); err != nil {
		return err
	}
	if write.Source.Team != write.Team {
		return fmt.Errorf("%w: source team %q does not match write team %q",
			ErrInvalidWrite, write.Source.Team, write.Team)
	}
	if err := ValidateIdentifier("team", write.Team); err != nil {
		return err
	}
	if err := ValidateIdentity("from", write.From); err != nil {
		return err
	}
	if err := ValidateIdentity("to", write.To); err != nil {
		return err
	}
	return ValidateBody(write.Body)
}
