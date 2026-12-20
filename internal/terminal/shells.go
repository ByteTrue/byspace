package terminal

import (
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
)

// Shell detection, ported from shell-detect.ts.
//
// Discovery order matters: on Windows, PowerShell 7 beats Windows PowerShell which beats ComSpec /
// CMD, with Git Bash listed after without claiming default. On Unix, the environment's shell is the
// strongest signal of what this user actually runs, then the macOS login shell, then /etc/shells,
// then well-known paths. Only entries that exist are returned, because the picker must not offer a
// shell that will fail to spawn.

// DetectedShell is one entry for the shell picker.
type DetectedShell struct {
	Path      string `json:"path"`
	Name      string `json:"name"`
	Source    string `json:"source"` // "env" | "login" | "etc-shells" | "well-known"
	IsDefault bool   `json:"isDefault"`
}

type shellCandidate struct {
	path   string
	source string
}

type shellDetectDeps struct {
	goos      string
	getenv    func(string) string
	lookPath  func(string) (string, error)
	stat      func(string) (fs.FileInfo, error)
	abs       func(string) (string, error)
	etcShells func() []string
	macLogin  func() string
}

func defaultShellDetectDeps() shellDetectDeps {
	return shellDetectDeps{
		goos:      runtime.GOOS,
		getenv:    os.Getenv,
		lookPath:  exec.LookPath,
		stat:      os.Stat,
		abs:       filepath.Abs,
		etcShells: readEtcShells,
		macLogin:  readMacLoginShell,
	}
}

var wellKnownUnixShells = []string{
	"/bin/bash", "/bin/zsh",
	"/usr/bin/bash", "/usr/bin/zsh",
	"/usr/local/bin/bash", "/usr/local/bin/zsh", "/usr/local/bin/fish", "/usr/local/bin/nu",
	"/opt/homebrew/bin/bash", "/opt/homebrew/bin/zsh", "/opt/homebrew/bin/fish", "/opt/homebrew/bin/nu",
}

// DetectInstalledShells lists usable shells, default first.
func DetectInstalledShells() []DetectedShell {
	return detectInstalledShellsWith(defaultShellDetectDeps())
}

func detectInstalledShellsWith(deps shellDetectDeps) []DetectedShell {
	var candidates []shellCandidate
	if deps.goos == "windows" {
		candidates = gatherWindowsShellCandidates(deps)
	} else {
		if sh := strings.TrimSpace(deps.getenv("SHELL")); sh != "" {
			candidates = append(candidates, shellCandidate{sh, "env"})
		}
		if deps.goos == "darwin" {
			if login := deps.macLogin(); login != "" {
				candidates = append(candidates, shellCandidate{login, "login"})
			}
		}
		for _, sh := range deps.etcShells() {
			candidates = append(candidates, shellCandidate{sh, "etc-shells"})
		}
		for _, sh := range wellKnownUnixShells {
			candidates = append(candidates, shellCandidate{sh, "well-known"})
		}
	}

	seen := make(map[string]bool, len(candidates))
	out := make([]DetectedShell, 0, len(candidates))
	for _, c := range candidates {
		resolved := resolveShellPathWith(c.path, deps)
		if resolved == "" {
			continue
		}
		key := shellDedupKey(resolved, deps.goos)
		if seen[key] {
			continue
		}
		seen[key] = true
		shell := DetectedShell{
			Path:   resolved,
			Name:   shellDisplayNameWith(resolved, deps.goos),
			Source: c.source,
		}
		if len(out) == 0 {
			// The first surviving candidate is what "Auto" resolves to.
			shell.IsDefault = true
		}
		out = append(out, shell)
	}
	return out
}

func gatherWindowsShellCandidates(deps shellDetectDeps) []shellCandidate {
	programFiles := strings.TrimSpace(deps.getenv("ProgramFiles"))
	programFilesX86 := strings.TrimSpace(deps.getenv("ProgramFiles(x86)"))
	localAppData := strings.TrimSpace(deps.getenv("LOCALAPPDATA"))
	systemRoot := firstNonEmpty(deps.getenv("SystemRoot"), deps.getenv("WINDIR"))

	candidates := []shellCandidate{
		{"pwsh.exe", "well-known"},
	}
	if programFiles != "" {
		candidates = append(candidates,
			shellCandidate{joinWindowsPath(programFiles, "PowerShell", "7", "pwsh.exe"), "well-known"},
			shellCandidate{joinWindowsPath(programFiles, "PowerShell", "7-preview", "pwsh.exe"), "well-known"},
		)
	}
	if localAppData != "" {
		candidates = append(candidates,
			shellCandidate{joinWindowsPath(localAppData, "Microsoft", "WindowsApps", "pwsh.exe"), "well-known"},
		)
	}

	candidates = append(candidates, shellCandidate{"powershell.exe", "well-known"})
	if systemRoot != "" {
		candidates = append(candidates,
			shellCandidate{joinWindowsPath(systemRoot, "System32", "WindowsPowerShell", "v1.0", "powershell.exe"), "well-known"},
		)
	}

	if comspec := firstNonEmpty(deps.getenv("ComSpec"), deps.getenv("COMSPEC")); comspec != "" {
		candidates = append(candidates, shellCandidate{comspec, "env"})
	}
	candidates = append(candidates, shellCandidate{"cmd.exe", "well-known"})
	if systemRoot != "" {
		candidates = append(candidates,
			shellCandidate{joinWindowsPath(systemRoot, "System32", "cmd.exe"), "well-known"},
		)
	}

	// Only probe standard Git install paths; System32\bash.exe is the WSL launcher shim.
	if programFiles != "" {
		candidates = append(candidates,
			shellCandidate{joinWindowsPath(programFiles, "Git", "bin", "bash.exe"), "well-known"},
		)
	}
	if programFilesX86 != "" {
		candidates = append(candidates,
			shellCandidate{joinWindowsPath(programFilesX86, "Git", "bin", "bash.exe"), "well-known"},
		)
	}
	if localAppData != "" {
		candidates = append(candidates,
			shellCandidate{joinWindowsPath(localAppData, "Programs", "Git", "bin", "bash.exe"), "well-known"},
		)
	}
	return candidates
}

// ResolveDefaultShell returns the shell "Auto" should launch, honouring an explicit config.
func ResolveDefaultShell(configured string) string {
	return resolveDefaultShellWith(configured, defaultShellDetectDeps())
}

func resolveDefaultShellWith(configured string, deps shellDetectDeps) string {
	if trimmed := strings.TrimSpace(configured); trimmed != "" {
		if resolved := resolveShellPathWith(trimmed, deps); resolved != "" {
			return resolved
		}
	}
	if shells := detectInstalledShellsWith(deps); len(shells) > 0 {
		return shells[0].Path
	}
	if deps.goos == "windows" {
		return "cmd.exe"
	}
	return "/bin/sh"
}

// resolveShellPath returns an absolute path to an existing executable, or "".
func resolveShellPathWith(path string, deps shellDetectDeps) string {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return ""
	}
	isBareName := !strings.ContainsRune(trimmed, filepath.Separator)
	if deps.goos == "windows" {
		isBareName = !strings.ContainsAny(trimmed, `\/:`)
	}
	if isBareName {
		found, err := deps.lookPath(trimmed)
		if err != nil {
			return ""
		}
		trimmed = found
	}
	if info, err := deps.stat(trimmed); err != nil || info.IsDir() {
		return ""
	}
	if abs, err := deps.abs(trimmed); err == nil {
		return abs
	}
	return trimmed
}

func shellDedupKey(path, goos string) string {
	if goos == "windows" {
		normalized := strings.ToLower(strings.ReplaceAll(path, "/", `\`))
		if runtime.GOOS == "windows" {
			return strings.ToLower(filepath.Clean(path))
		}
		return normalized
	}
	return filepath.Clean(path)
}

func joinWindowsPath(parts ...string) string {
	var cleaned []string
	for _, p := range parts {
		p = strings.Trim(p, `\/`)
		if p != "" {
			cleaned = append(cleaned, p)
		}
	}
	return strings.Join(cleaned, `\`)
}

func shellBaseName(path, goos string) string {
	if goos == "windows" {
		normalized := strings.ReplaceAll(path, "/", `\`)
		if idx := strings.LastIndexByte(normalized, '\\'); idx >= 0 {
			return normalized[idx+1:]
		}
		return normalized
	}
	return filepath.Base(path)
}

func shellDisplayNameWith(path, goos string) string {
	base := shellBaseName(path, goos)
	lowerBase := strings.ToLower(base)
	if goos == "windows" {
		switch lowerBase {
		case "pwsh.exe", "pwsh":
			return "PowerShell 7"
		case "powershell.exe", "powershell":
			return "Windows PowerShell"
		case "cmd.exe", "cmd":
			return "CMD"
		case "bash.exe":
			lowerPath := strings.ToLower(strings.ReplaceAll(path, "/", `\`))
			if strings.Contains(lowerPath, `\git\`) {
				return "Git Bash"
			}
		}
	}
	name := base
	if strings.HasSuffix(lowerBase, ".exe") {
		name = base[:len(base)-len(".exe")]
	}
	if name == "" {
		return base
	}
	return strings.ToUpper(name[:1]) + name[1:]
}

// readEtcShells parses /etc/shells, skipping comments and blanks.
func readEtcShells() []string {
	raw, err := os.ReadFile("/etc/shells")
	if err != nil {
		return nil
	}
	var out []string
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		out = append(out, line)
	}
	return out
}

// readMacLoginShell asks dscl for the user's configured login shell.
func readMacLoginShell() string {
	user := strings.TrimSpace(os.Getenv("USER"))
	if user == "" {
		return ""
	}
	out, err := exec.Command("dscl", ".", "-read", "/Users/"+user, "UserShell").Output()
	if err != nil {
		return ""
	}
	// `UserShell: /bin/zsh`
	if _, value, ok := strings.Cut(string(out), ":"); ok {
		return strings.TrimSpace(value)
	}
	return ""
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// SortShells orders by default first, then by name, for stable presentation.
func SortShells(shells []DetectedShell) {
	sort.SliceStable(shells, func(i, j int) bool {
		if shells[i].IsDefault != shells[j].IsDefault {
			return shells[i].IsDefault
		}
		return shells[i].Name < shells[j].Name
	})
}
