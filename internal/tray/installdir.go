package tray

import (
	"errors"
	"fmt"
	"strings"

	"github.com/ByteTrue/byspace/internal/selfupdate"
)

type installWords struct {
	title              string
	ask                string
	install            string
	change             string
	pick               string
	admin              string
	downloads          string
	failed             string
	deleteDownloadHint string
}

var installText = map[string]installWords{
	"en": {
		title:              "BySpace",
		ask:                "Install BySpace in this folder?",
		install:            "Install",
		change:             "Change…",
		pick:               "Choose where to install BySpace",
		admin:              "Only an administrator can write to %s. BySpace installs for you alone and updates itself, so choose a folder of your own.",
		downloads:          "Downloads land in %s. Choose another folder.",
		failed:             "BySpace can't be installed in %s: %v",
		deleteDownloadHint: "Once BySpace is installed, you can delete %s.",
	},
	"zh-CN": {
		title:              "BySpace",
		ask:                "把 BySpace 安装到这个文件夹？",
		install:            "安装",
		change:             "更改…",
		pick:               "选择 BySpace 的安装位置",
		admin:              "只有管理员才能写入 %s。BySpace 只为当前用户安装并会自行更新，请选择一个你自己的文件夹。",
		downloads:          "%s 是下载存放的地方，请选择另一个文件夹。",
		failed:             "BySpace 无法安装到 %s：%v",
		deleteDownloadHint: "安装完成后，可以删除 %s。",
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
	return fmt.Sprintf(w.deleteDownloadHint, exe)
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

func dialogSkipReason(ci string, visible bool) string {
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
