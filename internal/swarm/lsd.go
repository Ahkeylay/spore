package swarm

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/metainfo"
)

const (
	lsdMulticastAddr = "239.192.152.143:6771"
	lsdAnnounceEvery = 25 * time.Second
)

// lsdService implements BEP-14 Local Service Discovery over IPv4 multicast so
// spore instances on the same LAN automatically discover and sync models
// at full gigabit/10GbE speed without DHT, public trackers, or manual --peer flags.
type lsdService struct {
	client     *torrent.Client
	listenPort int
	cookie     string
	cancel     context.CancelFunc
	announceCh chan string // optional immediate announce trigger (v1 hex infohash)
}

func startLSD(client *torrent.Client, listenPort int) *lsdService {
	if client == nil || listenPort <= 0 {
		return nil
	}
	var rb [8]byte
	_, _ = rand.Read(rb[:])
	ctx, cancel := context.WithCancel(context.Background())
	svc := &lsdService{
		client:     client,
		listenPort: listenPort,
		cookie:     hex.EncodeToString(rb[:]),
		cancel:     cancel,
		announceCh: make(chan string, 8),
	}
	go svc.listenLoop(ctx)
	go svc.announceLoop(ctx)
	return svc
}

func (s *lsdService) Close() {
	if s != nil && s.cancel != nil {
		s.cancel()
	}
}

func (s *lsdService) AnnounceNow(infoHashHex string) {
	if s == nil || infoHashHex == "" {
		return
	}
	select {
	case s.announceCh <- strings.ToLower(infoHashHex):
	default:
	}
}

func buildLSDPacket(port int, infoHashHex, cookie string) []byte {
	return []byte(fmt.Sprintf(
		"BT-SEARCH * HTTP/1.1\r\n"+
			"Host: %s\r\n"+
			"Port: %d\r\n"+
			"Infohash: %s\r\n"+
			"cookie: %s\r\n"+
			"\r\n",
		lsdMulticastAddr, port, strings.ToUpper(infoHashHex), cookie,
	))
}

func parseLSDPacket(data []byte) (port int, infoHash string, cookie string, ok bool) {
	text := string(data)
	if !strings.HasPrefix(text, "BT-SEARCH") {
		return 0, "", "", false
	}
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		idx := strings.IndexByte(line, ':')
		if idx <= 0 {
			continue
		}
		k := strings.ToLower(strings.TrimSpace(line[:idx]))
		v := strings.TrimSpace(line[idx+1:])
		switch k {
		case "port":
			if p, err := strconv.Atoi(v); err == nil && p > 0 && p <= 65535 {
				port = p
			}
		case "infohash":
			if len(v) == 40 {
				infoHash = strings.ToLower(v)
			}
		case "cookie":
			cookie = v
		}
	}
	return port, infoHash, cookie, port > 0 && infoHash != ""
}

func (s *lsdService) listenLoop(ctx context.Context) {
	addr, err := net.ResolveUDPAddr("udp4", lsdMulticastAddr)
	if err != nil {
		return
	}
	conn, err := net.ListenMulticastUDP("udp4", nil, addr)
	if err != nil {
		// Best-effort: restricted sandboxes or disabled multicast shouldn't break downloads.
		return
	}
	defer conn.Close()

	go func() {
		<-ctx.Done()
		_ = conn.Close()
	}()

	buf := make([]byte, 2048)
	for {
		n, src, err := conn.ReadFromUDP(buf)
		if err != nil {
			return
		}
		port, ihHex, cookie, ok := parseLSDPacket(buf[:n])
		if !ok || (cookie != "" && cookie == s.cookie) {
			continue
		}
		var ih metainfo.Hash
		if err := ih.FromHexString(ihHex); err != nil {
			continue
		}
		t, exists := s.client.Torrent(ih)
		if !exists {
			continue
		}
		peerAddr := net.JoinHostPort(src.IP.String(), strconv.Itoa(port))
		t.AddPeers([]torrent.PeerInfo{{
			Addr:    torrent.StringAddr(peerAddr),
			Trusted: true,
		}})
	}
}

func (s *lsdService) announceLoop(ctx context.Context) {
	addr, err := net.ResolveUDPAddr("udp4", lsdMulticastAddr)
	if err != nil {
		return
	}
	conn, err := net.DialUDP("udp4", nil, addr)
	if err != nil {
		return
	}
	defer conn.Close()

	sendAll := func() {
		for _, t := range s.client.Torrents() {
			ih := t.InfoHash().HexString()
			if ih == "" {
				continue
			}
			_, _ = conn.Write(buildLSDPacket(s.listenPort, ih, s.cookie))
		}
	}

	ticker := time.NewTicker(lsdAnnounceEvery)
	defer ticker.Stop()

	// Initial short delay so newly added torrents are broadcast quickly.
	initTimer := time.NewTimer(1 * time.Second)
	defer initTimer.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-initTimer.C:
			sendAll()
		case ih := <-s.announceCh:
			_, _ = conn.Write(buildLSDPacket(s.listenPort, ih, s.cookie))
		case <-ticker.C:
			sendAll()
		}
	}
}

func init() {
	_ = os.Stderr
}
