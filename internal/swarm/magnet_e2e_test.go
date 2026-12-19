package swarm

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/anacrolix/generics"
	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/metainfo"
	tstorage "github.com/anacrolix/torrent/storage"
)

func TestGlobalShareMagnetE2E_LoopbackGGUFAndGenericAsset(t *testing.T) {
	cases := []struct {
		name     string
		filename string
	}{
		{name: "single-gguf", filename: "TinyTest-Q4_K_M.gguf"},
		{name: "generic-asset", filename: "dataset-bundle.bin"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srcDir := t.TempDir()
			dstDir := t.TempDir()
			srcPath := filepath.Join(srcDir, tc.filename)

			raw := make([]byte, 384*1024)
			if _, err := rand.Read(raw); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(srcPath, raw, 0o644); err != nil {
				t.Fatal(err)
			}
			wantSum := sha256.Sum256(raw)
			wantHex := hex.EncodeToString(wantSum[:])

			// Exact same BuildHybridTorrent call as `spore share --global` (nil webSeeds, DefaultTrackers).
			mintRes, err := BuildHybridTorrent(srcPath, 0, nil, DefaultTrackers)
			if err != nil {
				t.Fatalf("BuildHybridTorrent: %v", err)
			}
			if strings.Contains(mintRes.Magnet, "ws=udp") {
				t.Fatalf("magnet leaked UDP tracker into ws= WebSeed: %s", mintRes.Magnet)
			}
			if !strings.Contains(mintRes.Magnet, "wss%3A%2F%2Ftracker.openwebtorrent.com") {
				t.Fatalf("magnet missing WebTorrent wss:// NAT-traversal tracker: %s", mintRes.Magnet)
			}

			// Start Seeder using share.go's exact storage + DisallowDataDownload + VerifyData flow.
			seeder, err := NewEngine(Config{
				SaveDir:    srcDir,
				ListenPort: 0,
				Seed:       true,
				NoUpload:   false,
				LANOnly:    true, // deterministic loopback without hitting live public trackers
			})
			if err != nil {
				t.Fatalf("start seeder: %v", err)
			}
			defer seeder.Close()

			mi, err := metainfo.Load(bytes.NewReader(mintRes.TorrentBytes))
			if err != nil {
				t.Fatalf("load metainfo: %v", err)
			}
			seedSpec, err := torrent.TorrentSpecFromMetaInfoErr(mi)
			if err != nil {
				t.Fatalf("spec from metainfo: %v", err)
			}
			st := tstorage.NewFileOpts(tstorage.NewFileClientOpts{
				ClientBaseDir:   srcDir,
				UsePartFiles:    generics.Some(false),
				KeepFileModes:   true,
				PieceCompletion: tstorage.NewMapPieceCompletion(),
			})
			defer st.Close()
			seedSpec.AddTorrentOpts.Storage = st
			seedSpec.AddTorrentOpts.DisallowDataDownload = true

			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()

			seedTor, err := AddRawSpec(ctx, seeder.Client(), seedSpec)
			if err != nil {
				t.Fatalf("seeder AddRawSpec: %v", err)
			}
			seedTor.VerifyData()

			// Start Leecher connecting ONLY via the magnet URI + direct loopback peer.
			leecher, err := NewEngine(Config{
				SaveDir:    dstDir,
				ListenPort: 0,
				Seed:       false,
				NoUpload:   false,
				LANOnly:    true,
			})
			if err != nil {
				t.Fatalf("start leecher: %v", err)
			}
			defer leecher.Close()

			pullSpec, err := torrent.TorrentSpecFromMagnetUri(mintRes.Magnet)
			if err != nil {
				t.Fatalf("TorrentSpecFromMagnetUri: %v", err)
			}
			peerAddr := fmt.Sprintf("127.0.0.1:%d", seeder.Client().LocalPort())

			pulled, err := leecher.PullGGUF(ctx, pullSpec, "", false, nil, []string{peerAddr})
			if err != nil {
				t.Fatalf("PullGGUF via magnet failed: %v", err)
			}
			gotBytes, err := os.ReadFile(pulled.LocalPrimaryPath)
			if err != nil {
				t.Fatalf("read pulled file %s: %v", pulled.LocalPrimaryPath, err)
			}
			gotSum := sha256.Sum256(gotBytes)
			if hex.EncodeToString(gotSum[:]) != wantHex {
				t.Fatalf("SHA-256 mismatch: got %x, want %s", gotSum, wantHex)
			}
		})
	}
}

// TestLiveWebRTC_NATTraversal verifies real end-to-end WebRTC peer discovery,
// SDP+STUN ICE signaling via wss://tracker.openwebtorrent.com, ut_metadata
// exchange, and full file transfer with TCP, uTP, and DHT all disabled.
// Run manually with: SPORE_LIVE_WEBRTC_TEST=1 go test -v -run TestLiveWebRTC ./internal/swarm
func TestLiveWebRTC_NATTraversal(t *testing.T) {
	if os.Getenv("SPORE_LIVE_WEBRTC_TEST") != "1" {
		t.Skip("set SPORE_LIVE_WEBRTC_TEST=1 to run live WebRTC NAT-traversal test")
	}

	srcDir := t.TempDir()
	dstDir := t.TempDir()
	srcPath := filepath.Join(srcDir, "LiveWebRTC-Q4_K_M.gguf")

	raw := make([]byte, 256*1024)
	if _, err := rand.Read(raw); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(srcPath, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	wantSum := sha256.Sum256(raw)

	wsTrackers := []string{
		"wss://tracker.openwebtorrent.com",
		"wss://tracker.webtorrent.dev",
	}
	mintRes, err := BuildHybridTorrent(srcPath, 0, nil, wsTrackers)
	if err != nil {
		t.Fatalf("BuildHybridTorrent: %v", err)
	}

	makeWebRTCOnlyClient := func(dir string, seed bool) *torrent.Client {
		tcfg := newTorrentClientConfig(Config{
			SaveDir:    dir,
			ListenPort: 0,
			Seed:       seed,
			NoUpload:   false,
			LANOnly:    false,
		}, 0)
		// Force 100% WebRTC-only transfer (zero TCP, zero uTP, zero DHT, zero UPnP).
		tcfg.NoDHT = true
		tcfg.DisableTCP = true
		tcfg.DisableUTP = true
		tcfg.NoDefaultPortForwarding = true
		cl, err := torrent.NewClient(tcfg)
		if err != nil {
			t.Fatalf("NewClient: %v", err)
		}
		return cl
	}

	seedCl := makeWebRTCOnlyClient(srcDir, true)
	defer seedCl.Close()
	leechCl := makeWebRTCOnlyClient(dstDir, false)
	defer leechCl.Close()

	mi, err := metainfo.Load(bytes.NewReader(mintRes.TorrentBytes))
	if err != nil {
		t.Fatal(err)
	}
	seedSpec, err := torrent.TorrentSpecFromMetaInfoErr(mi)
	if err != nil {
		t.Fatal(err)
	}
	st := tstorage.NewFileOpts(tstorage.NewFileClientOpts{
		ClientBaseDir:   srcDir,
		UsePartFiles:    generics.Some(false),
		KeepFileModes:   true,
		PieceCompletion: tstorage.NewMapPieceCompletion(),
	})
	defer st.Close()
	seedSpec.AddTorrentOpts.Storage = st
	seedSpec.AddTorrentOpts.DisallowDataDownload = true

	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	seedTor, err := AddRawSpec(ctx, seedCl, seedSpec)
	if err != nil {
		t.Fatalf("seeder AddRawSpec: %v", err)
	}
	seedTor.VerifyData()

	// Give seeder 2 seconds to register on the wss:// WebTorrent signaling tracker.
	time.Sleep(2 * time.Second)

	leechEng := &Engine{client: leechCl, saveDir: dstDir}
	pullSpec, err := torrent.TorrentSpecFromMagnetUri(mintRes.Magnet)
	if err != nil {
		t.Fatal(err)
	}

	pulled, err := leechEng.PullGGUF(ctx, pullSpec, "", false, nil, nil)
	if err != nil {
		t.Fatalf("live WebRTC-only magnet PullGGUF failed: %v", err)
	}
	gotBytes, err := os.ReadFile(pulled.LocalPrimaryPath)
	if err != nil {
		t.Fatal(err)
	}
	if sha256.Sum256(gotBytes) != wantSum {
		t.Fatalf("live WebRTC SHA-256 mismatch")
	}
	t.Logf("LIVE WebRTC-only magnet transfer succeeded! (%d bytes verified over wss:// + STUN ICE)", len(gotBytes))
}
