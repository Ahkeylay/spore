package stats

import (
	"path/filepath"
	"testing"
)

func TestRecordSessionAndPersistence(t *testing.T) {
	p := filepath.Join(t.TempDir(), "stats.json")

	lt, err := RecordSession(p, SessionDelta{
		UploadedBytes:   200,
		DownloadedBytes: 100,
		ModelsPulled:    1,
		PeakPeers:       5,
	})
	if err != nil {
		t.Fatalf("RecordSession 1: %v", err)
	}
	if lt.Sessions != 1 || lt.TotalUploadedBytes != 200 || lt.PeakPeers != 5 {
		t.Fatalf("unexpected stats after session 1: %+v", lt)
	}

	lt, err = RecordSession(p, SessionDelta{
		UploadedBytes:   300,
		DownloadedBytes: 150,
		ModelsPulled:    2,
		PeakPeers:       3,
	})
	if err != nil {
		t.Fatalf("RecordSession 2: %v", err)
	}
	if lt.Sessions != 2 || lt.TotalUploadedBytes != 500 || lt.TotalDownloadedBytes != 250 || lt.ModelsPulled != 3 || lt.PeakPeers != 5 {
		t.Fatalf("unexpected cumulative stats: %+v", lt)
	}
	if r := ShareRatio(lt.TotalUploadedBytes, lt.TotalDownloadedBytes); r != 2.0 {
		t.Fatalf("ShareRatio = %v, want 2.0", r)
	}

	reloaded, err := Load(p)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if reloaded.TotalUploadedBytes != 500 || reloaded.Sessions != 2 {
		t.Fatalf("reloaded mismatch: %+v", reloaded)
	}
}
