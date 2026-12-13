package stats

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// Lifetime tracks local cumulative P2P contribution metrics stored at
// ~/.spore/stats.json. Everything stays strictly local (no telemetry).
type Lifetime struct {
	TotalUploadedBytes   int64  `json:"total_uploaded_bytes"`
	TotalDownloadedBytes int64  `json:"total_downloaded_bytes"`
	Sessions             int64  `json:"sessions"`
	ModelsPulled         int64  `json:"models_pulled"`
	PeakPeers            int    `json:"peak_peers"`
	FirstSessionAt       string `json:"first_session_at,omitempty"`
	LastSessionAt        string `json:"last_session_at,omitempty"`
}

// SessionDelta records metrics from a single CLI run.
type SessionDelta struct {
	UploadedBytes   int64
	DownloadedBytes int64
	ModelsPulled    int64
	PeakPeers       int
}

// DefaultPath returns ~/.spore/stats.json.
func DefaultPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".spore", "stats.json"), nil
}

// Load reads stats from path, returning zeroed stats if the file does not exist.
func Load(path string) (Lifetime, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return Lifetime{}, nil
		}
		return Lifetime{}, err
	}
	b = bytes.TrimPrefix(b, []byte{0xEF, 0xBB, 0xBF})
	if len(bytes.TrimSpace(b)) == 0 {
		return Lifetime{}, nil
	}
	var lt Lifetime
	if err := json.Unmarshal(b, &lt); err != nil {
		return Lifetime{}, fmt.Errorf("parse stats %s: %w", path, err)
	}
	return lt, nil
}

// Save writes stats atomically to path.
func Save(path string, lt Lifetime) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(lt, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".stats-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		os.Remove(tmpPath)
		return err
	}
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		os.Remove(tmpPath)
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpPath)
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		os.Remove(tmpPath)
		return err
	}
	return nil
}

// RecordSession merges a single run's stats into the persisted lifetime file.
func RecordSession(path string, d SessionDelta) (Lifetime, error) {
	lt, err := Load(path)
	if err != nil {
		lt = Lifetime{}
	}
	now := time.Now().UTC().Format(time.RFC3339)
	if lt.FirstSessionAt == "" {
		lt.FirstSessionAt = now
	}
	lt.LastSessionAt = now
	if d.UploadedBytes > 0 {
		lt.TotalUploadedBytes += d.UploadedBytes
	}
	if d.DownloadedBytes > 0 {
		lt.TotalDownloadedBytes += d.DownloadedBytes
	}
	if d.ModelsPulled > 0 {
		lt.ModelsPulled += d.ModelsPulled
	}
	if d.PeakPeers > lt.PeakPeers {
		lt.PeakPeers = d.PeakPeers
	}
	lt.Sessions++
	if err := Save(path, lt); err != nil {
		return lt, err
	}
	return lt, nil
}

// RecordDefault merges a session delta into ~/.spore/stats.json (best-effort).
func RecordDefault(d SessionDelta) {
	p, err := DefaultPath()
	if err != nil {
		return
	}
	_, _ = RecordSession(p, d)
}

// ShareRatio returns uploaded / downloaded (or 0 if nothing downloaded yet).
func ShareRatio(uploaded, downloaded int64) float64 {
	if downloaded <= 0 {
		return 0
	}
	return float64(uploaded) / float64(downloaded)
}
