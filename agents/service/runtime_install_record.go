package service

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

// L42: Vantaloom's own install of an agent lives in <dataDir>/acp-bins/<runtime>/ and carries a record of what is in
// it. The record names the executable inside (any package layout: Codex's bin/, an npm tarball's package/…, pi's pi/),
// so discovery puts exactly that folder first (adapterkit searches the host's extra bin dirs before PATH).

const installRecordName = ".vantaloom-install.json"

type runtimeInstallRecord struct {
	// Executable is relative to the install folder, with forward slashes.
	Executable        string `json:"executable"`
	Version           string `json:"version,omitempty"`
	Source            string `json:"source,omitempty"`
	InstalledAtUnixMs int64  `json:"installedAtUnixMs,omitempty"`
}

func readInstallRecord(installDir string) (runtimeInstallRecord, bool) {
	raw, err := os.ReadFile(filepath.Join(installDir, installRecordName))
	if err != nil {
		return runtimeInstallRecord{}, false
	}
	var rec runtimeInstallRecord
	if json.Unmarshal(raw, &rec) != nil || strings.TrimSpace(rec.Executable) == "" {
		return runtimeInstallRecord{}, false
	}
	return rec, true
}

func writeInstallRecord(installDir string, rec runtimeInstallRecord) error {
	raw, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(installDir, installRecordName), raw, 0o644)
}

// acpBinsDir is the parent of every runtime's install folder.
func (h *Handler) acpBinsDir() string {
	if envBins := strings.TrimSpace(os.Getenv("VTL_ACP_BINS_DIR")); envBins != "" {
		return envBins
	}
	return filepath.Join(h.dataDir, "acp-bins")
}

// runtimeDownloadDir is where downloads of agent packages land (not the user's Downloads folder); a package is
// removed once deployed.
func (h *Handler) runtimeDownloadDir() string {
	return filepath.Join(h.acpBinsDir(), ".downloads")
}

// managedExecutable is the executable of Vantaloom's own install of baseRuntimeID ("" = none recorded / missing).
func (h *Handler) managedExecutable(baseRuntimeID string) string {
	dir := h.runtimeBinDir(baseRuntimeID)
	rec, ok := readInstallRecord(dir)
	if !ok {
		return ""
	}
	exe := filepath.Join(dir, filepath.FromSlash(rec.Executable))
	if !isPathWithinDir(dir, exe) {
		return ""
	}
	if st, err := os.Stat(exe); err != nil || st.IsDir() {
		return ""
	}
	return exe
}

// managedBinDirs: the recorded executable's folder first, then the install folder's bin/ and root (installs from
// before the record existed).
func (h *Handler) managedBinDirs(baseRuntimeID string) []string {
	if strings.TrimSpace(baseRuntimeID) == "" {
		return nil
	}
	dir := h.runtimeBinDir(baseRuntimeID)
	var out []string
	if exe := h.managedExecutable(baseRuntimeID); exe != "" {
		out = append(out, filepath.Dir(exe))
	}
	return append(out, filepath.Join(dir, "bin"), dir)
}

// isManagedPath: path lies inside Vantaloom's install folder of baseRuntimeID.
func (h *Handler) isManagedPath(baseRuntimeID, path string) bool {
	if strings.TrimSpace(path) == "" {
		return false
	}
	return isPathWithinDir(h.runtimeBinDir(baseRuntimeID), path)
}
