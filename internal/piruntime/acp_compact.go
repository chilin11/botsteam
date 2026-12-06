package piruntime

import "errors"

// ErrNothingToCompact: an ACP chat has no native conversation (or nothing in
// it) to compact. NothingToCompactMarker is the bridge's fixed RPC error text;
// it carries no provider output, so it can be recognised without leaking any.
var ErrNothingToCompact = errors.New("this chat has no Antigravity conversation to compact yet")

const NothingToCompactMarker = "botsteam_nothing_to_compact"

// compactError keeps compact RPC failures opaque except for the fixed marker.
func compactError(r *EventRecord, err error) error {
	if r != nil && r.Error == NothingToCompactMarker {
		return ErrNothingToCompact
	}
	return err
}
