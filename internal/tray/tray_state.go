package tray

import (
	_ "embed"
)

//go:embed tray.png
var trayIconPNG []byte

//go:embed tray-template.png
var trayTemplatePNG []byte

type trayCallbacks struct {
	onOpen    func()
	onOpenURL func(url string)
	onRestart func()
	onCheck   func()
	onQuit    func()
}

type trayViewState struct {
	words       trayWords
	version     string
	daemonLabel string
	// updateLabel is the daemon's update state, rendered; it is never an action.
	updateLabel string
}
