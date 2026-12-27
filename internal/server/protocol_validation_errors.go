package server

import (
	"errors"

	protocoldto "github.com/ByteTrue/byspace/internal/protocol/protocoldto"
)

func protocolValidationHasField(err error, field string) bool {
	var validationErr *protocoldto.ProtocolValidationError
	if !errors.As(err, &validationErr) {
		return false
	}
	for _, issue := range validationErr.Issues {
		for _, segment := range issue.Path {
			if text, ok := segment.(string); ok && text == field {
				return true
			}
		}
	}
	return false
}

func daemonPermissionStrings(values []protocoldto.DaemonPermission) []string {
	out := make([]string, 0, len(values))
	for _, value := range values {
		out = append(out, string(value))
	}
	return out
}

func generatedScope(scope *protocoldto.SessionScope) *sessionAccessScope {
	if scope == nil {
		return nil
	}
	parsed := &sessionAccessScope{}
	if scope.ProjectIds != nil {
		parsed.ProjectIDs = *scope.ProjectIds
	}
	if scope.WorkspaceIds != nil {
		parsed.WorkspaceIDs = *scope.WorkspaceIds
	}
	if scope.PathPrefixes != nil {
		parsed.PathPrefixes = *scope.PathPrefixes
	}
	return normalizeAccessSessionScope(parsed)
}
