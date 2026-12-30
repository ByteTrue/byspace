package daemon

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/ByteTrue/byspace/internal/config"
)

var serviceName = regexp.MustCompile("[^A-Z0-9]+")
var serviceRange = regexp.MustCompile("^([0-9]{1,5})-([0-9]{1,5})$")
var busyPort = errors.New("No available service port in configured range")

func freePort(lo, hi int, reserved map[int]bool) (int, error) {
	for n := lo; n <= hi; n++ {
		if reserved[n] {
			continue
		}
		l, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: n})
		if err != nil {
			continue
		}
		port := l.Addr().(*net.TCPAddr).Port
		l.Close()
		if !reserved[port] {
			return port, nil
		}
	}
	return 0, busyPort
}

func (a *access) serviceEnv(id, path, name string, cfg scriptConfig) (map[string]int, []string, error) {
	policy, e := portPolicy(a.home, cfg)
	if e != nil {
		return nil, nil, e
	}
	lo, hi := 0, 0
	if policy["range"] != nil {
		match := serviceRange.FindStringSubmatch(strings.TrimSpace(str(policy["range"])))
		if match == nil {
			return nil, nil, badProject
		}
		lo, _ = strconv.Atoi(match[1])
		hi, _ = strconv.Atoi(match[2])
		if lo < 1 || hi < lo || hi > 65535 {
			return nil, nil, badProject
		}
	}
	reserved := map[int]bool{}
	for _, h := range a.terminals {
		if h.Info.Port > 0 && h.Info.ExitCode == nil {
			reserved[h.Info.Port] = true
		}
	}
	peers := map[string]int{}
	planned := map[string]int{}
	for _, h := range a.terminals {
		if h.Info.ExitCode != nil {
			continue
		}
		for peer, port := range h.Info.PeerPorts {
			if h.Info.WorkspaceID != id {
				reserved[port] = true
			} else {
				planned[peer] = port
			}
		}
	}
	keys := map[string]bool{}
	rows := a.scriptRows(id, cfg)
	for _, r := range rows {
		if r["type"] != "service" {
			continue
		}
		n := r["scriptName"].(string)
		key := strings.Trim(serviceName.ReplaceAllString(strings.ToUpper(n), "_"), "_")
		if keys[key] || key == "" {
			return nil, nil, errors.New("service environment name collision")
		}
		keys[key] = true
		if r["port"] == nil && cfg.scripts[n]["port"] != nil {
			return nil, nil, badProject
		}
		if port, ok := r["port"].(int); ok {
			if n == name {
				if _, e := freePort(port, port, reserved); e != nil {
					return nil, nil, e
				}
			}
			peers[n] = port
			reserved[port] = true
		}
	}
	env := []string{"HOST=127.0.0.1"}
	for _, r := range rows {
		if r["type"] != "service" {
			continue
		}
		n := r["scriptName"].(string)
		port := peers[n]
		if port == 0 {
			var e error
			if previous := planned[n]; previous != 0 && !reserved[previous] {
				port, e = freePort(previous, previous, reserved)
			} else if policy["portScript"] != nil {
				port, e = a.portFromHelper(path, id, n, str(policy["portScript"]), cfg, reserved)
			} else {
				port, e = freePort(lo, hi, reserved)
			}
			if e != nil {
				return nil, nil, e
			}
			reserved[port] = true
			peers[n] = port
		}
		key := strings.Trim(serviceName.ReplaceAllString(strings.ToUpper(n), "_"), "_")
		prefix := "BYSPACE_SERVICE_" + key + "_"
		value := strconv.Itoa(port)
		env = append(env, prefix+"PORT="+value, prefix+"URL=http://localhost:"+value)
		if n == name {
			env = append(env, "BYSPACE_PORT="+value, "BYSPACE_URL=http://localhost:"+value)
		}
	}
	return peers, env, nil
}

func portPolicy(home string, cfg scriptConfig) (result, error) {
	v, ok := object(cfg.raw["worktree"])["servicePorts"]
	if !ok {
		doc, e := config.Read(home)
		if e != nil {
			return nil, e
		}
		v, ok = doc.Get("worktrees.servicePorts")
	}
	policy := object(v)
	if ok && policy["range"] == nil && policy["portScript"] == nil {
		return nil, badProject
	}
	return policy, nil
}

// Only local, reviewed helper bytes are eligible. Never invoke the configured
// string as a shell command, or attach to an occupied port it prints.
func allocator(path, name string) ([]byte, string, error) {
	if !filepath.IsAbs(name) {
		name = filepath.Join(path, name)
	}
	rel, e := filepath.Rel(path, name)
	if e != nil || !filepath.IsLocal(rel) || privateFile.MatchString(filepath.ToSlash(rel)) || safeTreeParent(filepath.Dir(name), false) != nil {
		return nil, "", badProject
	}
	st, e := os.Lstat(name)
	if e != nil || !st.Mode().IsRegular() || st.Size() > 8<<20 || runtime.GOOS != "windows" && st.Mode()&0111 == 0 {
		return nil, "", badProject
	}
	b, e := os.ReadFile(name)
	if e != nil || int64(len(b)) != st.Size() {
		return nil, "", badProject
	}
	return b, fmt.Sprintf("%x", sha256.Sum256(b)), nil
}
func (a *access) portFromHelper(path, id, name, helper string, cfg scriptConfig, reserved map[int]bool) (int, error) {
	data, digest, e := allocator(path, helper)
	if e != nil {
		return 0, e
	}
	cfg.digest += digest
	if !a.approved(path, "@port", cfg) {
		return 0, errors.New("portScript requires explicit @port approval")
	}
	f, e := os.CreateTemp(a.home, "allocator-*.exe")
	if e != nil {
		return 0, e
	}
	defer os.Remove(f.Name())
	if _, e = f.Write(data); e != nil {
		f.Close()
		return 0, e
	}
	if e = f.Close(); e != nil {
		return 0, e
	}
	if e = os.Chmod(f.Name(), 0700); e != nil {
		return 0, e
	}
	branch, _ := localGit(path, "", "branch", "--show-current")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, f.Name(), name, id, branch, path)
	cmd.Dir = path
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "SYSTEMROOT=" + os.Getenv("SYSTEMROOT"), "BYSPACE_SCRIPTNAME=" + name, "BYSPACE_WORKSPACE_ID=" + id, "BYSPACE_BRANCH_NAME=" + branch, "BYSPACE_WORKTREE_PATH=" + path}
	cmd.WaitDelay = time.Second
	var out commandLog
	cmd.Stdout = &out
	if cmd.Run() != nil || out.Len() > 1024 {
		return 0, errors.New("portScript failed")
	}
	n, e := strconv.ParseUint(strings.TrimSpace(out.String()), 10, 16)
	if e != nil || n == 0 {
		return 0, errors.New("portScript must print one TCP port")
	}
	return freePort(int(n), int(n), reserved)
}

// Health is advisory only. A bind check sends no traffic to an unrelated
// listener and must never be used as evidence of ownership for publication.
func (a *access) monitorService(id string, failures int) {
	time.AfterFunc(3*time.Second, func() {
		a.mu.Lock()
		defer a.mu.Unlock()
		h := a.terminals[id]
		if h == nil || h.Info.ExitCode != nil {
			return
		}
		old := a.serviceHealth[id]
		listener, e := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: h.Info.Port})
		if listener != nil {
			listener.Close()
		}
		if errors.Is(e, syscall.EADDRINUSE) {
			a.serviceHealth[id] = "healthy"
			failures = 0
		} else {
			failures++
			if failures >= 2 {
				a.serviceHealth[id] = "unhealthy"
				a.releaseService(id)
			}
		}
		if old != a.serviceHealth[id] {
			a.scriptsChanged(h.Info.WorkspaceID)
		}
		a.monitorService(id, failures)
	})
}
