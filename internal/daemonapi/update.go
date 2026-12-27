// Package daemonapi defines the daemon wire snapshots shared by local doors and dialing helpers.
package daemonapi

// Phases of a daemon update in flight, rendered by every door.
const (
	UpdatePhaseIdle        = "idle"
	UpdatePhaseChecking    = "checking"
	UpdatePhaseDownloading = "downloading"
	UpdatePhaseInstalling  = "installing"
	UpdatePhaseComplete    = "complete"
)

// Why an update install was refused, rendered by every door.
const (
	UpdateRefusalNotReleaseBuild = "not_a_release_build"
	UpdateRefusalNotNewer        = "not_newer"
	UpdateRefusalChecksumMissing = "checksum_missing"
	UpdateRefusalAlreadyUpdating = "already_updating"
)

// UpdateProgress is one report of an update in flight.
type UpdateProgress struct {
	Phase           string
	DownloadedBytes int64
	TotalBytes      int64
}

// UpdateState is the update snapshot returned over the daemon API.
type UpdateState struct {
	CurrentVersion   string  `json:"currentVersion"`
	InstalledVersion *string `json:"installedVersion"`
	PendingRestart   bool    `json:"pendingRestart"`
	LatestVersion    *string `json:"latestVersion"`
	UpdateAvailable  bool    `json:"updateAvailable"`
	Phase            string  `json:"phase"`
	DownloadedBytes  int64   `json:"downloadedBytes"`
	TotalBytes       int64   `json:"totalBytes"`
	Error            *string `json:"error"`
}
