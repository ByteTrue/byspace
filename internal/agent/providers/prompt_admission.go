package providers

import "errors"

// IsNativePromptRejection distinguishes a native negative acknowledgement from
// transport loss. An observed native start still takes precedence at the caller.
func IsNativePromptRejection(err error) bool {
	var acp *acpRPCError
	return errors.Is(err, errCodexRPCRejected) || errors.As(err, &acp)
}
