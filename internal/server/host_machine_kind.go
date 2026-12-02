package server

import (
	"context"
	"os"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ByteTrue/byspace/internal/proc"
)

var (
	hostMachineKindOnce  sync.Once
	hostMachineKindValue *string

	ioregModelRe = regexp.MustCompile(`"model"\s*=\s*<"([^"]+)">`)
	ioregProdRe  = regexp.MustCompile(`"product-name"\s*=\s*<"([^"]+)">`)

	laptopChassisTypes = map[int]struct{}{
		8: {}, 9: {}, 10: {}, 11: {}, 14: {}, 30: {}, 31: {}, 32: {},
	}
	desktopChassisTypes = map[int]struct{}{
		3: {}, 4: {}, 5: {}, 6: {}, 7: {}, 13: {}, 15: {}, 16: {},
	}
	serverChassisTypes = map[int]struct{}{
		17: {}, 23: {}, 25: {}, 28: {}, 29: {},
	}

	cloudOrVMMarkers = []string{
		"amazon ec2",
		"google compute engine",
		"google",
		"digitalocean",
		"hetzner",
		"linode",
		"vultr",
		"oraclecloud",
		"alibaba cloud",
		"openstack",
		"kvm",
		"qemu",
		"vmware",
		"virtualbox",
		"bhyve",
		"xen",
		"bochs",
		"parallels",
		"utm",
		"apple virtualization",
	}

	boardMarkers = []string{
		"raspberry pi",
		"orange pi",
		"banana pi",
		"rockpi",
		"radxa",
		"odroid",
		"beaglebone",
		"nanopi",
		"pine64",
		"jetson",
	}
)

// detectHostMachineKind returns the cached machine kind for this host ("laptop", "desktop",
// "mini", "workstation", "cloud", "container", "board", "server"), or nil when unknown.
func detectHostMachineKind() *string {
	hostMachineKindOnce.Do(func() {
		kind := resolveHostMachineKind(runtime.GOOS)
		if kind != "" {
			hostMachineKindValue = &kind
		}
	})
	return hostMachineKindValue
}

func resolveHostMachineKind(goos string) string {
	switch goos {
	case "darwin":
		return detectDarwinMachineKind()
	case "linux":
		return detectLinuxMachineKind()
	default:
		return ""
	}
}

func detectDarwinMachineKind() string {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	if out, err := proc.CommandContext(ctx, "/usr/sbin/ioreg", "-rd1", "-c", "IOPlatformExpertDevice").Output(); err == nil {
		if kind := classifyDarwinMachineOutput(string(out)); kind != "" {
			return kind
		}
	}
	if out, err := proc.CommandContext(ctx, "/usr/sbin/sysctl", "-n", "hw.model").Output(); err == nil {
		if kind := classifyDarwinModel(string(out)); kind != "" {
			return kind
		}
	}
	return ""
}

func classifyDarwinMachineOutput(ioregOutput string) string {
	if m := ioregProdRe.FindStringSubmatch(ioregOutput); len(m) > 1 {
		if kind := classifyDarwinModel(m[1]); kind != "" {
			return kind
		}
	}
	if m := ioregModelRe.FindStringSubmatch(ioregOutput); len(m) > 1 {
		if kind := classifyDarwinModel(m[1]); kind != "" {
			return kind
		}
	}
	return ""
}

func classifyDarwinModel(rawModel string) string {
	normalized := strings.ToLower(strings.TrimSpace(rawModel))
	switch {
	case strings.Contains(normalized, "macbook"):
		return "laptop"
	case strings.Contains(normalized, "macmini"), strings.Contains(normalized, "mac mini"):
		return "mini"
	case strings.Contains(normalized, "imac"):
		return "desktop"
	case strings.Contains(normalized, "macstudio"),
		strings.Contains(normalized, "mac studio"),
		strings.Contains(normalized, "macpro"),
		strings.Contains(normalized, "mac pro"):
		return "workstation"
	default:
		return ""
	}
}

func detectLinuxMachineKind() string {
	if fileExists("/.dockerenv") || fileExists("/run/.containerenv") {
		return "container"
	}
	if cgroup := readLinuxText("/proc/1/cgroup"); strings.Contains(cgroup, "docker") ||
		strings.Contains(cgroup, "kubepods") ||
		strings.Contains(cgroup, "containerd") ||
		strings.Contains(cgroup, "lxc") {
		return "container"
	}

	return classifyLinuxMachineInputs(linuxMachineInputs{
		procVersion:     readLinuxText("/proc/version"),
		deviceTreeModel: readLinuxText("/proc/device-tree/model"),
		dmiSysVendor:    readLinuxText("/sys/class/dmi/id/sys_vendor"),
		dmiProductName:  readLinuxText("/sys/class/dmi/id/product_name"),
		dmiBiosVendor:   readLinuxText("/sys/class/dmi/id/bios_vendor"),
		dmiBoardVendor:  readLinuxText("/sys/class/dmi/id/board_vendor"),
		dmiChassisType:  readLinuxText("/sys/class/dmi/id/chassis_type"),
	})
}

type linuxMachineInputs struct {
	procVersion     string
	deviceTreeModel string
	dmiSysVendor    string
	dmiProductName  string
	dmiBiosVendor   string
	dmiBoardVendor  string
	dmiChassisType  string
}

func classifyLinuxMachineInputs(in linuxMachineInputs) string {
	procVersionLower := strings.ToLower(in.procVersion)
	if strings.Contains(procVersionLower, "microsoft") || strings.Contains(procVersionLower, "wsl") {
		return "desktop"
	}

	dtLower := strings.ToLower(strings.ReplaceAll(in.deviceTreeModel, "\x00", ""))
	for _, marker := range boardMarkers {
		if strings.Contains(dtLower, marker) {
			return "board"
		}
	}

	dmiCombined := strings.ToLower(strings.Join([]string{
		in.dmiSysVendor,
		in.dmiProductName,
		in.dmiBiosVendor,
		in.dmiBoardVendor,
	}, " "))
	for _, marker := range cloudOrVMMarkers {
		if strings.Contains(dmiCombined, marker) {
			return "cloud"
		}
	}
	if strings.Contains(dmiCombined, "microsoft corporation") && strings.Contains(dmiCombined, "virtual machine") {
		return "cloud"
	}

	if chassis, err := strconv.Atoi(strings.TrimSpace(in.dmiChassisType)); err == nil {
		if _, ok := laptopChassisTypes[chassis]; ok {
			return "laptop"
		}
		if chassis == 35 {
			return "mini"
		}
		if _, ok := desktopChassisTypes[chassis]; ok {
			return "desktop"
		}
		if _, ok := serverChassisTypes[chassis]; ok {
			return "server"
		}
	}
	return "server"
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func readLinuxText(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}
