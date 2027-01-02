//go:build desktop && cgo && ((linux && amd64) || (darwin && arm64))

package desktop

import (
	"context"

	"github.com/wailsapp/wails/v3/pkg/application"
)

func (s *shell) confirmSSH(ctx context.Context, win application.Window, endpoint string, t *promptText) bool {
	return ctx.Err() == nil && s.confirm(win, "BySpace SSH", endpoint, t.connect, t.cancel)
}
