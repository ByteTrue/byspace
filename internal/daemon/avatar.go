package daemon

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"slices"
)

type avatarSource struct{ Type, Data string }
type avatar struct {
	Data string `json:"data"`
	MIME string `json:"mimeType"`
}

// Keep only the canonical uploaded raster together with the revision. A
// profile update and its avatar then share the same atomic commit.
func (d accessData) avatar(caller account, r AccessRequest) (result, error) {
	id := r.AccountID
	if id == "" {
		id = caller.ID
	}
	if r.Type == "access.account.avatar.set.request" && id != caller.ID && (!caller.can("access.manage") || id == "owner") {
		return nil, denied
	}
	target := d.account(id)
	if target == nil {
		return nil, errors.New("ACCOUNT_NOT_FOUND: no such account")
	}
	if r.Type == "access.account.avatar.get.request" {
		return result{"accountId": id, "avatarRevision": target.AvatarRevision, "avatar": target.Avatar}, nil
	}
	switch r.Source.Type {
	case "default":
		target.Avatar = nil
		target.AvatarRevision = nil
	case "upload":
		invalid := errors.New("INVALID_AVATAR: expected a square raster up to 1024 pixels and 512 KiB")
		data := r.Source.Data
		b, err := base64.StdEncoding.Strict().DecodeString(data)
		if err != nil || len(b) > 512<<10 || base64.StdEncoding.EncodeToString(b) != data {
			return nil, invalid
		}
		mime := ""
		if len(b) >= 30 && string(b[:4]) == "RIFF" && string(b[8:12]) == "WEBP" {
			var w, h uint32
			switch string(b[12:16]) {
			case "VP8 ":
				w = uint32(binary.LittleEndian.Uint16(b[26:]) & 0x3fff)
				h = uint32(binary.LittleEndian.Uint16(b[28:]) & 0x3fff)
			case "VP8L":
				bits := binary.LittleEndian.Uint32(b[21:])
				w = 1 + (bits & 0x3fff)
				h = 1 + ((bits >> 14) & 0x3fff)
			}
			if w == 0 || w != h || w > 1024 {
				return nil, invalid
			}
			mime = "image/webp"
		} else {
			cfg, kind, err := image.DecodeConfig(bytes.NewReader(b))
			if err != nil || !slices.Contains([]string{"png", "jpeg", "gif"}, kind) || cfg.Width != cfg.Height || cfg.Width <= 0 || cfg.Width > 1024 {
				return nil, invalid
			}
			mime = "image/" + kind
		}
		revision := "custom:" + digest(mime+"\x00"+data)
		target.AvatarRevision = &revision
		target.Avatar = &avatar{Data: data, MIME: mime}
	default:
		return nil, invalid
	}
	return result{"accountId": id, "avatarRevision": target.AvatarRevision}, nil
}
