package gui

import (
	"errors"
	"fmt"
	"strings"

	"github.com/ByteTrue/byspace/internal/selfupdate"
)

type installWords struct {
	title, ask, install, change, pick string
	admin, downloads, failed          string
	keep                              string
}

var installText = map[string]installWords{
	"en": {
		title: "BySpace", ask: "Install BySpace in this folder?", install: "Install", change: "Change…",
		pick:      "Choose where to install BySpace",
		admin:     "Only an administrator can write to %s. BySpace installs for you alone and updates itself, so choose a folder of your own.",
		downloads: "Downloads land in %s. Choose another folder.",
		failed:    "BySpace can't be installed in %s: %v",
		keep:      "Once BySpace is installed, you can delete %s.",
	},
	"zh": {
		title: "BySpace", ask: "把 BySpace 安装到这个文件夹？", install: "安装", change: "更改…",
		pick:      "选择 BySpace 的安装位置",
		admin:     "只有管理员才能写入 %s。BySpace 只为当前用户安装并会自行更新，请选择一个你自己的文件夹。",
		downloads: "%s 是下载存放的地方，请选择另一个文件夹。",
		failed:    "BySpace 无法安装到 %s：%v",
		keep:      "安装完成后，可以删除 %s。",
	},
	"zh-TW": {
		title: "BySpace", ask: "把 BySpace 安裝到這個資料夾？", install: "安裝", change: "變更…",
		pick:      "選擇 BySpace 的安裝位置",
		admin:     "只有系統管理員才能寫入 %s。BySpace 只為目前使用者安裝並會自行更新，請選擇一個你自己的資料夾。",
		downloads: "%s 是下載存放的地方，請選擇另一個資料夾。",
		failed:    "BySpace 無法安裝到 %s：%v",
		keep:      "安裝完成後，可以刪除 %s。",
	},
	"ja": {
		title: "BySpace", ask: "このフォルダーに BySpace をインストールしますか？", install: "インストール", change: "変更…",
		pick:      "BySpace のインストール先を選択",
		admin:     "%s に書き込めるのは管理者だけです。BySpace はあなた専用にインストールされ自動更新されるため、自分のフォルダーを選んでください。",
		downloads: "%s はダウンロードの保存先です。別のフォルダーを選んでください。",
		failed:    "%s に BySpace をインストールできません：%v",
		keep:      "インストール後は %s を削除してかまいません。",
	},
	"de": {
		title: "BySpace", ask: "BySpace in diesem Ordner installieren?", install: "Installieren", change: "Ändern…",
		pick:      "Speicherort für BySpace wählen",
		admin:     "Nur ein Administrator darf in %s schreiben. BySpace wird nur für Sie installiert und aktualisiert sich selbst, wählen Sie also einen eigenen Ordner.",
		downloads: "In %s landen Downloads. Wählen Sie einen anderen Ordner.",
		failed:    "BySpace kann nicht in %s installiert werden: %v",
		keep:      "Nach der Installation können Sie %s löschen.",
	},
}

func installWordsFor(lang string) installWords {
	if w, ok := installText[lang]; ok {
		return w
	}
	return installText["en"]
}

func (w installWords) footer(exe string) string {
	if exe == "" {
		return ""
	}
	return fmt.Sprintf(w.keep, exe)
}

func (w installWords) refusal(dir string, err error) string {
	switch {
	case errors.Is(err, selfupdate.ErrNeedsAdmin):
		return fmt.Sprintf(w.admin, dir)
	case errors.Is(err, selfupdate.ErrDownloadFolder):
		return fmt.Sprintf(w.downloads, dir)
	default:
		return fmt.Sprintf(w.failed, dir, err)
	}
}

func unanswerable(ci string, visible bool) string {
	switch strings.ToLower(strings.TrimSpace(ci)) {
	case "", "0", "false", "no":
	default:
		return "CI=" + ci
	}
	if !visible {
		return "no one sees this desktop"
	}
	return ""
}
