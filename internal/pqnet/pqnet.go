package pqnet

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"errors"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	SchemeFile = "spore"
	SchemeGPU  = "spore+gpu"
)

// ShareTarget represents a parsed post-quantum encrypted share URL:
//   - spore://<host>:<port>#<certPinB64>.<tokenB64>      (private file/model share)
//   - spore+gpu://<host>:<port>#<certPinB64>.<tokenB64>  (private PQ GPU tunnel)
type ShareTarget struct {
	Scheme  string
	Host    string
	Port    int
	CertPin string
	Token   string
}

func (s ShareTarget) BaseHTTPSURL() string {
	return fmt.Sprintf("https://%s", net.JoinHostPort(s.Host, strconv.Itoa(s.Port)))
}

// GenerateBearerToken creates a cryptographically random 128-bit URL-safe token.
func GenerateBearerToken() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b[:]), nil
}

// EncodeShareURL formats a compact, copy-pasteable PQ share link with pinned
// certificate SHA-256 fingerprint and bearer token in the URL fragment.
func EncodeShareURL(scheme, host string, port int, certPin, token string) string {
	return fmt.Sprintf("%s://%s#%s.%s", scheme, net.JoinHostPort(host, strconv.Itoa(port)), certPin, token)
}

// IsPQShareURL reports whether raw uses spore:// or spore+gpu://.
func IsPQShareURL(raw string) bool {
	s := strings.ToLower(strings.TrimSpace(raw))
	return strings.HasPrefix(s, SchemeFile+"://") || strings.HasPrefix(s, SchemeGPU+"://")
}

// DecodeShareURL parses and validates a spore:// or spore+gpu:// link.
func DecodeShareURL(raw string) (*ShareTarget, error) {
	raw = strings.TrimSpace(raw)
	u, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("invalid share URL: %w", err)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != SchemeFile && scheme != SchemeGPU {
		return nil, fmt.Errorf("unsupported PQ share scheme %q (expected %s:// or %s://)", u.Scheme, SchemeFile, SchemeGPU)
	}
	host := u.Hostname()
	portStr := u.Port()
	if host == "" || portStr == "" {
		return nil, errors.New("share URL must include host:port")
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port <= 0 || port > 65535 {
		return nil, fmt.Errorf("invalid port %q in share URL", portStr)
	}
	frag := strings.TrimSpace(u.Fragment)
	parts := strings.SplitN(frag, ".", 2)
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return nil, errors.New("share URL missing #<certPin>.<token> fragment (did you quote the URL in your shell?)")
	}
	pinBytes, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil || len(pinBytes) != sha256.Size {
		return nil, errors.New("share URL has invalid certificate SHA-256 pin")
	}
	return &ShareTarget{
		Scheme:  scheme,
		Host:    host,
		Port:    port,
		CertPin: parts[0],
		Token:   parts[1],
	}, nil
}

// IsPQCurve reports whether c is a NIST FIPS 203 ML-KEM key exchange group.
func IsPQCurve(c tls.CurveID) bool {
	switch c {
	case tls.X25519MLKEM768, tls.SecP256r1MLKEM768, tls.SecP384r1MLKEM1024, tls.MLKEM1024:
		return true
	default:
		return false
	}
}

// CurveLabel returns a human-readable security label for a negotiated TLS curve.
func CurveLabel(c tls.CurveID) string {
	switch c {
	case tls.X25519MLKEM768:
		return "X25519MLKEM768 (NIST FIPS 203)"
	case tls.SecP256r1MLKEM768:
		return "SecP256r1MLKEM768 (NIST FIPS 203)"
	case tls.SecP384r1MLKEM1024:
		return "SecP384r1MLKEM1024 (NIST FIPS 203)"
	case tls.MLKEM1024:
		return "MLKEM1024 (NIST FIPS 203)"
	default:
		return c.String()
	}
}

// NewServerTLSConfig creates an ephemeral TLS 1.3 server configuration enforcing
// hybrid post-quantum ML-KEM-768 key exchange and returns the base64url SHA-256
// certificate pin for zero-CA mutual trust.
func NewServerTLSConfig(hosts []string) (cfg *tls.Config, certPin string, err error) {
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, "", fmt.Errorf("generate ephemeral TLS key: %w", err)
	}
	serialLimit := new(big.Int).Lsh(big.NewInt(1), 128)
	serial, err := rand.Int(rand.Reader, serialLimit)
	if err != nil {
		return nil, "", err
	}
	now := time.Now().UTC()
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject: pkix.Name{
			CommonName:   "spore-pq-node",
			Organization: []string{"Spore Post-Quantum Mesh"},
		},
		NotBefore:             now.Add(-5 * time.Minute),
		NotAfter:              now.Add(7 * 24 * time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		DNSNames:              []string{"localhost"},
		IPAddresses:           []net.IP{net.ParseIP("127.0.0.1"), net.ParseIP("::1")},
	}
	for _, h := range hosts {
		h = strings.TrimSpace(h)
		if h == "" {
			continue
		}
		if ip := net.ParseIP(h); ip != nil {
			tmpl.IPAddresses = append(tmpl.IPAddresses, ip)
		} else {
			tmpl.DNSNames = append(tmpl.DNSNames, h)
		}
	}

	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, priv.Public(), priv)
	if err != nil {
		return nil, "", fmt.Errorf("create self-signed TLS cert: %w", err)
	}
	sum := sha256.Sum256(der)
	certPin = base64.RawURLEncoding.EncodeToString(sum[:])

	cert := tls.Certificate{
		Certificate: [][]byte{der},
		PrivateKey:  priv,
	}
	cfg = &tls.Config{
		MinVersion:       tls.VersionTLS13,
		Certificates:     []tls.Certificate{cert},
		CurvePreferences: []tls.CurveID{tls.X25519MLKEM768, tls.SecP256r1MLKEM768},
	}
	return cfg, certPin, nil
}

// NewPinnedTransport returns an http.Transport locked to TLS 1.3 with NIST
// FIPS 203 ML-KEM key exchange and exact SHA-256 certificate pinning.
func NewPinnedTransport(certPin string) *http.Transport {
	expectedPinBytes, _ := base64.RawURLEncoding.DecodeString(certPin)
	return &http.Transport{
		TLSClientConfig: &tls.Config{
			MinVersion:         tls.VersionTLS13,
			CurvePreferences:   []tls.CurveID{tls.X25519MLKEM768, tls.SecP256r1MLKEM768},
			InsecureSkipVerify: true, // verified strictly by SHA-256 cert pin in VerifyConnection
			VerifyConnection: func(cs tls.ConnectionState) error {
				if cs.Version != tls.VersionTLS13 {
					return fmt.Errorf("TLS 1.3 required, got 0x%x", cs.Version)
				}
				if !IsPQCurve(cs.CurveID) {
					return fmt.Errorf("post-quantum ML-KEM handshake required, peer negotiated %s", cs.CurveID)
				}
				if len(cs.PeerCertificates) == 0 {
					return errors.New("server presented no certificate")
				}
				got := sha256.Sum256(cs.PeerCertificates[0].Raw)
				if len(expectedPinBytes) != sha256.Size || subtle.ConstantTimeCompare(got[:], expectedPinBytes) != 1 {
					return errors.New("certificate SHA-256 pin mismatch (possible MITM attack)")
				}
				return nil
			},
		},
		ForceAttemptHTTP2:     false, // HTTP/1.1 streams cleanly for SSE & giant files
		MaxIdleConns:          16,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: 2 * time.Second,
	}
}

type bearerRoundTripper struct {
	base  http.RoundTripper
	token string
}

func (b *bearerRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	clone := req.Clone(req.Context())
	if b.token != "" {
		clone.Header.Set("Authorization", "Bearer "+b.token)
	}
	return b.base.RoundTrip(clone)
}

// NewPinnedClient returns an HTTP client enforcing PQ TLS 1.3, exact cert pin,
// and Bearer authentication.
func NewPinnedClient(certPin, bearerToken string, timeout time.Duration) *http.Client {
	tr := NewPinnedTransport(certPin)
	return &http.Client{
		Transport: &bearerRoundTripper{base: tr, token: bearerToken},
		Timeout:   timeout,
	}
}

// RequireBearer wraps next with constant-time Bearer token authentication.
func RequireBearer(expectedToken string, next http.Handler) http.Handler {
	want := "Bearer " + expectedToken
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got := r.Header.Get("Authorization")
		if len(got) != len(want) || subtle.ConstantTimeCompare([]byte(got), []byte(want)) != 1 {
			w.Header().Set("WWW-Authenticate", `Bearer realm="spore-pq"`)
			http.Error(w, "unauthorized: valid Spore PQ share token required", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}
