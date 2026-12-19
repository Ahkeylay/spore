package pqnet

import (
	"crypto/tls"
	"io"
	"net"
	"net/http"
	"testing"
	"time"
)

func TestPQShareURLRoundTrip(t *testing.T) {
	tlsCfg, pin, err := NewServerTLSConfig([]string{"127.0.0.1"})
	if err != nil {
		t.Fatalf("NewServerTLSConfig: %v", err)
	}
	_ = tlsCfg
	tok, err := GenerateBearerToken()
	if err != nil {
		t.Fatalf("GenerateBearerToken: %v", err)
	}
	raw := EncodeShareURL(SchemeFile, "192.168.1.42", 7881, pin, tok)
	if !IsPQShareURL(raw) {
		t.Fatalf("expected IsPQShareURL true for %q", raw)
	}
	parsed, err := DecodeShareURL(raw)
	if err != nil {
		t.Fatalf("DecodeShareURL: %v", err)
	}
	if parsed.Scheme != SchemeFile || parsed.Host != "192.168.1.42" || parsed.Port != 7881 || parsed.CertPin != pin || parsed.Token != tok {
		t.Fatalf("round-trip mismatch: %+v", parsed)
	}
}

func TestPQHandshakeCertPinAndBearerAuth(t *testing.T) {
	tlsCfg, pin, err := NewServerTLSConfig([]string{"127.0.0.1"})
	if err != nil {
		t.Fatalf("NewServerTLSConfig: %v", err)
	}
	tok, err := GenerateBearerToken()
	if err != nil {
		t.Fatalf("GenerateBearerToken: %v", err)
	}

	rawLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	tlsLn := tls.NewListener(rawLn, tlsCfg)
	defer tlsLn.Close()

	mux := http.NewServeMux()
	mux.HandleFunc("/ping", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("pq-ok"))
	})
	srv := &http.Server{Handler: RequireBearer(tok, mux)}
	go func() { _ = srv.Serve(tlsLn) }()
	defer srv.Close()

	addr := rawLn.Addr().(*net.TCPAddr)
	target := &ShareTarget{
		Scheme:  SchemeFile,
		Host:    "127.0.0.1",
		Port:    addr.Port,
		CertPin: pin,
		Token:   tok,
	}

	// 1. Valid PQ client must negotiate X25519MLKEM768 and succeed.
	client := NewPinnedClient(target.CertPin, target.Token, 5*time.Second)
	resp, err := client.Get(target.BaseHTTPSURL() + "/ping")
	if err != nil {
		t.Fatalf("PQ GET failed: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || string(body) != "pq-ok" {
		t.Fatalf("unexpected response: status=%d body=%q", resp.StatusCode, string(body))
	}
	if resp.TLS == nil || !IsPQCurve(resp.TLS.CurveID) {
		t.Fatalf("expected post-quantum ML-KEM curve, got %+v", resp.TLS)
	}

	// 2. Wrong bearer token must be rejected with 401.
	badTokClient := NewPinnedClient(target.CertPin, "wrong-token", 5*time.Second)
	resp2, err := badTokClient.Get(target.BaseHTTPSURL() + "/ping")
	if err != nil {
		t.Fatalf("bad-token request transport error: %v", err)
	}
	resp2.Body.Close()
	if resp2.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 for wrong token, got %d", resp2.StatusCode)
	}

	// 3. Wrong certificate pin must fail the TLS handshake.
	_, otherPin, _ := NewServerTLSConfig([]string{"127.0.0.1"})
	badPinClient := NewPinnedClient(otherPin, target.Token, 5*time.Second)
	if _, err := badPinClient.Get(target.BaseHTTPSURL() + "/ping"); err == nil {
		t.Fatalf("expected cert pin mismatch to fail TLS handshake")
	}
}
