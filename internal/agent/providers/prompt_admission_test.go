package providers

import (
	"context"
	"errors"
	"fmt"
	"io"
	"testing"
)

func TestNativePromptRejectionDoesNotInferTransportOutcome(t *testing.T) {
	for _, err := range []error{context.Canceled, context.DeadlineExceeded, io.EOF, errors.New("acp rpc error: lookalike")} {
		if IsNativePromptRejection(err) {
			t.Fatalf("transport failure treated as rejection: %v", err)
		}
	}
	for _, err := range []error{fmt.Errorf("wrapped: %w", errCodexRPCRejected), &acpRPCError{Code: -32602, Message: "controlled rejection"}} {
		if !IsNativePromptRejection(err) {
			t.Fatalf("native rejection was not recognized: %v", err)
		}
	}
}
