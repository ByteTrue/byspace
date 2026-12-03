package cli

import (
	"io"

	"github.com/ByteTrue/byspace/internal/gui"
)

func runGUI(version string, showMain bool, link string) error {
	return gui.Run(version, showMain, link)
}

func runDefaultNoArgs(version string, _ io.Writer) error {
	return gui.Run(version, true, "")
}
