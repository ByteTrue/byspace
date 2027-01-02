package daemon

import (
	"encoding/binary"
	"reflect"
	"strings"
	"time"
)

type reviewWatch struct {
	slot   byte
	cwd    string
	modern bool
}

func (a *access) watchReview(p *peer, r checkoutRequest) {
	id := r.SubscriptionID
	if strings.Contains(r.Type, "unsubscribe") {
		delete(p.reviews, id)
		return
	}
	if !a.caller(p).can("workspace.read") {
		p.emit("rpc_error", result{"requestType": r.Type, "requestId": r.RequestID, "code": "permission_denied", "error": "Permission denied"})
		return
	}
	modern := r.Type == "diff.subscribe.request"
	if modern || id == "" {
		id = opaque("diff")
	}
	if p.reviews == nil {
		p.reviews = map[string]*reviewWatch{}
	}
	delete(p.reviews, id)
	used := [16]bool{}
	for _, w := range p.reviews {
		used[w.slot] = true
	}
	slot := len(p.reviews)
	for i, v := range used {
		if !v {
			slot = i
			break
		}
	}
	reply := result{"requestId": r.RequestID, "subscriptionId": id, "slot": slot, "error": nil, "files": []result{}, "cwd": r.Cwd}
	response := strings.TrimSuffix(r.Type, "request") + "response"
	if slot >= len(used) {
		code := "UNKNOWN"
		if modern {
			code = "TOO_MANY_SUBSCRIPTIONS"
		}
		reply["error"] = checkoutError(code, "Too many comparisons")
		p.emit(response, reply)
		return
	}
	w := &reviewWatch{slot: byte(slot), modern: modern, cwd: r.Cwd}
	p.reviews[id] = w
	if modern {
		p.emit(response, reply)
	}
	go func() {
		var previous diffSnapshot
		revision := 0
		nextCheck := time.Now().Add(45 * time.Second)
		for {
			a.mu.Lock()
			if !a.peers[p] || p.reviews[id] != w || !a.caller(p).can("workspace.read") {
				a.mu.Unlock()
				return
			}
			root, e := a.fileRoot(r.Cwd)
			if e == nil {
				root.Close()
				if p.wants("checkout_status_update") && time.Now().After(nextCheck) {
					first := true
					for _, other := range p.reviews {
						if other.cwd == r.Cwd && other.slot < w.slot {
							first = false
							break
						}
					}
					if first {
						a.scheduleCheckoutRead(p, checkoutRequest{Cwd: r.Cwd, SubscriptionID: id}, nil)
					}
					nextCheck = time.Now().Add(45 * time.Second)
				}
			}
			a.mu.Unlock()
			snapshot := reviewDiff(r, e)
			if revision == 0 || !reflect.DeepEqual(previous, snapshot) {
				revision++
				var frames [][]byte
				if modern {
					frames = snapshot.frames(w.slot, revision)
				}
				a.mu.Lock()
				if !a.peers[p] || p.reviews[id] != w || !a.caller(p).can("workspace.read") {
					a.mu.Unlock()
					return
				}
				if modern {
					for _, b := range frames {
						p.offer(outbound{binary: b})
					}
				} else {
					out := snapshot.payload()
					out["subscriptionId"], out["cwd"] = id, r.Cwd
					if snapshot.Error != nil && snapshot.Error["code"] != "NOT_GIT_REPO" {
						out["error"] = checkoutError("UNKNOWN", str(snapshot.Error["message"]))
					}
					if revision == 1 {
						out["requestId"] = r.RequestID
						p.emit(response, out)
					} else {
						p.emit("checkout_diff_update", out)
					}
				}
				// External edits may predate the first diff but postdate the cached status.
				if e == nil && p.wants("checkout_status_update") {
					a.scheduleCheckoutRead(p, checkoutRequest{Cwd: r.Cwd, SubscriptionID: id, Type: "local"}, nil)
				}
				if e != nil {
					delete(p.reviews, id)
					a.mu.Unlock()
					return
				}
				a.mu.Unlock()
				previous = snapshot
			}
			time.Sleep(time.Second)
		}
	}()
}

type diffBytes []byte

func (b *diffBytes) n(v int)    { *b = binary.AppendUvarint(*b, uint64(v)) }
func (b *diffBytes) s(v string) { b.n(len(v)); *b = append(*b, v...) }
func (b *diffBytes) flag(v bool) {
	if v {
		*b = append(*b, 1)
	} else {
		*b = append(*b, 0)
	}
}
func (d diffSnapshot) frames(slot byte, revision int) [][]byte {
	frame := func(op byte) diffBytes { b := diffBytes{op, slot, 1}; b.n(revision); return b }
	begin, body, end := frame(64), frame(65), frame(66)
	begin.n(0)
	begin.s(d.Base)
	begin.s(d.Head)
	begin.s(d.Merge)
	begin.n(len(d.Files))
	count := 0
	omitted := []string{}
	for _, f := range d.Files {
		name := str(f["path"])
		begin.s(name)
		begin.s(str(f["oldPath"]))
		change := byte(1)
		if f["isNew"] == true {
			change = 0
		} else if f["isDeleted"] == true {
			change = 2
		} else if f["oldPath"] != nil {
			change = 3
		}
		begin = append(begin, change)
		begin.flag(f["status"] == "binary")
		begin.n(f["additions"].(int))
		begin.n(f["deletions"].(int))
		begin.flag(f["status"] == "ok")
		if f["status"] == "ok" {
			count++
		} else if f["status"] == "too_large" {
			omitted = append(omitted, name)
		}
	}
	body.n(count)
	for _, f := range d.Files {
		if f["status"] != "ok" {
			continue
		}
		body.s(str(f["path"]))
		hunks := f["hunks"].([]result)
		body.n(len(hunks))
		for _, h := range hunks {
			for _, k := range []string{"oldStart", "oldCount", "newStart", "newCount"} {
				body.n(h[k].(int))
			}
			lines := h["lines"].([]result)
			body.n(len(lines))
			for _, line := range lines {
				body = append(body, map[string]byte{"context": 0, "add": 1, "remove": 2, "header": 3}[str(line["type"])])
				body.s(str(line["content"]))
				body.n(0)
			}
		}
	}
	end.flag(d.Large)
	end.n(len(omitted))
	for _, s := range omitted {
		end.s(s)
	}
	end = append(end, map[string]byte{"NOT_GIT_REPO": 1, "REF_NOT_FOUND": 2, "INVALID_COMPARE": 3, "TOO_MANY_SUBSCRIPTIONS": 4, "UNKNOWN": 5}[str(d.Error["code"])])
	end.s(str(d.Error["message"]))
	return [][]byte{begin, body, end}
}
