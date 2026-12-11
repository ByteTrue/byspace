package tray

import "strings"

type trayWords struct {
	open, check, restart, quit, version, daemon                     string
	checking, downloading, installing, installed, available, failed string
	notRelease, noChecksum, alreadyUpdating                         string
}

func trayWordsForLocale(locale string) trayWords {
	locale = strings.ToLower(strings.ReplaceAll(locale, "_", "-"))
	if locale == "zh" || locale == "zh-cn" || locale == "zh-hans" || strings.HasPrefix(locale, "zh-hans-") {
		return trayWords{
			open: "打开界面", check: "检查更新", restart: "立即重启", quit: "退出", version: "版本 ", daemon: "守护进程：",
			checking: "正在检查更新…", downloading: "正在下载更新", installing: "正在安装更新…",
			installed: "已安装更新 %s · 等待空闲", available: "有可用更新 %s", failed: "更新失败：",
			notRelease: "无法更新：当前构建不是发行版", noChecksum: "无法更新：发行版未提供校验和", alreadyUpdating: "正在更新",
		}
	}
	return trayWords{
		open: "Open interface", check: "Check for updates", restart: "Restart now", quit: "Quit", version: "Version ", daemon: "Daemon: ",
		checking: "Checking for updates…", downloading: "Downloading update", installing: "Installing update…",
		installed: "Update %s installed · waiting for an idle moment", available: "Update %s available", failed: "Update failed: ",
		notRelease: "Update refused: this build is not a release build", noChecksum: "Update refused: the release publishes no checksum", alreadyUpdating: "An update is already running",
	}
}
