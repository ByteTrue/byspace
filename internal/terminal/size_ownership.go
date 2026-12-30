package terminal

// Terminal size ownership, ported from terminal-size-ownership.ts.
//
// Two clients can watch one terminal — a phone and a laptop. Without an owner, whichever
// window resizes last wins, so opening the session on a phone shrinks the desktop's shell to
// phone width and every line wraps wrong. "claim" takes ownership and resizes; "update" only
// applies when the sender already owns it.

// SizeIntent is what the client asked for.
type SizeIntent string

const (
	// IntentClaim takes ownership and applies the size.
	IntentClaim SizeIntent = "claim"
	// IntentUpdate applies only if the sender already owns the terminal.
	IntentUpdate SizeIntent = "update"
)

// ValidSize bounds the backing grid before narrowing a wire dimension.
func ValidSize(rows, cols int) bool {
	return rows > 0 && cols > 0 && rows <= 4096 && cols <= 4096 && rows*cols <= 1<<20
}

func canApply(owner, current string, intent SizeIntent) bool {
	return owner != "" && (intent == IntentClaim || intent == IntentUpdate && current == owner)
}

// ApplySize serializes the ownership decision with the actual PTY resize.
func ApplySize(sess *Session, owner string, rows, cols uint16, intent SizeIntent) bool {
	if sess == nil || !ValidSize(int(rows), int(cols)) {
		return false
	}
	sess.deviceMu.Lock()
	defer sess.deviceMu.Unlock()
	// Older clients omitted intent. Allow the first fit, never a takeover.
	if intent == "" && (sess.sizeOwner == "" || sess.sizeOwner == owner) {
		intent = IntentClaim
	}
	if !canApply(owner, sess.sizeOwner, intent) {
		return false
	}
	if r, c := sess.Size(); r != rows || c != cols {
		if err := sess.Resize(rows, cols); err != nil {
			return false
		}
	}
	sess.sizeOwner = owner
	sess.sizeResume = nil
	return true
}

func ReleaseDeviceClaims(sess *Session) {
	sess.deviceMu.Lock()
	defer sess.deviceMu.Unlock()
	sess.sizeOwner = ""
	sess.sizeResume = nil
	sess.paletteOwner = ""
	sess.setColors(palette{})
}

func ReleaseDeviceClaimsFor(sess *Session, owner string, generation <-chan struct{}) {
	sess.deviceMu.Lock()
	defer sess.deviceMu.Unlock()
	if sess.paletteOwner == owner {
		sess.paletteOwner = ""
		sess.setColors(palette{})
	}
	if sess.sizeOwner == owner {
		sess.sizeResume = generation
		sess.sizeOwner = ""
	}
}

// A split remounts the pane and briefly unsubscribes the same connection.
// Restore only its last size claim, never across a new authorization
// generation, a competing claim, or a different PTY.
func ResumeSizeClaim(sess *Session, owner string, generation <-chan struct{}) {
	sess.deviceMu.Lock()
	defer sess.deviceMu.Unlock()
	if generation != nil && sess.sizeResume == generation {
		sess.sizeResume = nil
		sess.sizeOwner = owner
	}
}
