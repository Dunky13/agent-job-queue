package remote

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

func verifyLeaf(t *testing.T, certificate *tls.Certificate, rootPEM []byte, host string, now time.Time) *x509.Certificate {
	t.Helper()
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(rootPEM) {
		t.Fatal("invalid root fixture")
	}
	if len(certificate.Certificate) != 2 {
		t.Fatal("leaf must be served with exactly its intermediate", len(certificate.Certificate))
	}
	leaf, err := x509.ParseCertificate(certificate.Certificate[0])
	if err != nil {
		t.Fatal(err)
	}
	intermediates := x509.NewCertPool()
	intermediate, err := x509.ParseCertificate(certificate.Certificate[1])
	if err != nil {
		t.Fatal(err)
	}
	intermediates.AddCert(intermediate)
	if _, err := leaf.Verify(x509.VerifyOptions{DNSName: host, Roots: roots, Intermediates: intermediates, CurrentTime: now, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}); err != nil {
		t.Fatal("leaf does not chain to the phone-trusted root", host, err)
	}
	return leaf
}

func fixedClock(start time.Time) (*time.Time, func() time.Time) {
	clock := start
	return &clock, func() time.Time { return clock }
}

func TestAuthorityFreshIssuanceCoversHostsAndVerifies(t *testing.T) {
	c := fixtureController(t)
	hosts := []string{"192.0.2.10", "Queue.Local"}
	a, err := loadAuthority(c.p, hosts)
	if err != nil {
		t.Fatal(err)
	}
	certificate, err := a.certificate()
	if err != nil {
		t.Fatal(err)
	}
	directory := filepath.Dir(c.p.certificate)
	for name, kind := range map[string]string{"root.crt": "CERTIFICATE", "root.key": "EC PRIVATE KEY", "intermediate.crt": "CERTIFICATE", "intermediate.key": "EC PRIVATE KEY"} {
		path := filepath.Join(directory, name)
		info, err := lstat(path)
		if err != nil || info.Mode().Perm() != 0600 {
			t.Fatal("fresh CA file is not private", name, err)
		}
		body, _ := os.ReadFile(path)
		if block, _ := pem.Decode(body); block == nil || block.Type != kind {
			t.Fatal("fresh CA file does not use the Caddy storage format", name)
		}
	}
	if info, err := lstat(directory); err != nil || info.Mode().Perm() != 0700 {
		t.Fatal("fresh CA directory is not private", err)
	}
	rootPEM, _ := os.ReadFile(c.p.certificate)
	var leaf *x509.Certificate
	for _, host := range []string{"192.0.2.10", "queue.local", "QUEUE.local"} {
		leaf = verifyLeaf(t, certificate, rootPEM, host, time.Now())
	}
	if len(leaf.DNSNames) != 1 || leaf.DNSNames[0] != "queue.local" || len(leaf.IPAddresses) != 1 || !leaf.IPAddresses[0].Equal(net.ParseIP("192.0.2.10")) {
		t.Fatal("leaf SANs differ from configured hosts", leaf.DNSNames, leaf.IPAddresses)
	}
	if err := leaf.VerifyHostname("other.local"); err == nil {
		t.Fatal("leaf covers an unconfigured host")
	}
	key, ok := leaf.PublicKey.(*ecdsa.PublicKey)
	if !ok || key.Curve != elliptic.P256() || leaf.SignatureAlgorithm != x509.ECDSAWithSHA256 {
		t.Fatal("leaf is not ECDSA P-256 with SHA-256")
	}
	if leaf.IsCA || leaf.KeyUsage != x509.KeyUsageDigitalSignature || !slices.Contains(leaf.ExtKeyUsage, x509.ExtKeyUsageServerAuth) {
		t.Fatal("leaf key usage is not a TLS server profile", leaf.KeyUsage, leaf.ExtKeyUsage)
	}
	if lifetime := leaf.NotAfter.Sub(leaf.NotBefore); lifetime > leafLifetime+time.Minute || lifetime < leafLifetime {
		t.Fatal("leaf lifetime changed", lifetime)
	}
	if leaf.SerialNumber.Sign() <= 0 || leaf.SerialNumber.BitLen() < 64 {
		t.Fatal("leaf serial is not a large positive random number")
	}
	for _, name := range []string{"root.crt", "intermediate.crt"} {
		body, _ := os.ReadFile(filepath.Join(directory, name))
		block, _ := pem.Decode(body)
		ca, err := x509.ParseCertificate(block.Bytes)
		if err != nil || !ca.IsCA || ca.KeyUsage&x509.KeyUsageCertSign == 0 {
			t.Fatal("fresh CA certificate profile is invalid", name, err)
		}
	}
	if leaf.NotBefore.Before(a.inter.NotBefore) || a.inter.NotBefore.Before(a.root.NotBefore) || leaf.NotAfter.After(a.inter.NotAfter) || a.inter.NotAfter.After(a.root.NotAfter) {
		t.Fatal("validity windows are not nested inside their issuers")
	}
	for _, name := range []string{"", "queue.local", "192.0.2.10"} {
		if _, err := a.getCertificate(&tls.ClientHelloInfo{ServerName: name}); err != nil {
			t.Fatal("configured server name refused", name, err)
		}
	}
	if _, err := a.getCertificate(&tls.ClientHelloInfo{ServerName: "other.local"}); err == nil {
		t.Fatal("unknown SNI received a certificate")
	}
	reloaded, err := loadAuthority(c.p, hosts)
	if err != nil {
		t.Fatal("generated storage does not reload", err)
	}
	again, err := reloaded.certificate()
	if err != nil || !bytes.Equal(again.Certificate[1], certificate.Certificate[1]) {
		t.Fatal("restart replaced a still-valid intermediate", err)
	}
	if bytes.Equal(again.Certificate[0], certificate.Certificate[0]) || again.Leaf.SerialNumber.Cmp(leaf.SerialNumber) == 0 {
		t.Fatal("leaf serials repeat")
	}
}

func TestAuthorityRenewsLeafAndIntermediateBeforeExpiry(t *testing.T) {
	c := fixtureController(t)
	a, err := loadAuthority(c.p, []string{"queue.local"})
	if err != nil {
		t.Fatal(err)
	}
	clock, now := fixedClock(time.Now())
	a.now = now
	first, err := a.certificate()
	if err != nil {
		t.Fatal(err)
	}
	directory := filepath.Dir(c.p.certificate)
	rootPEM, _ := os.ReadFile(c.p.certificate)
	rootKey, _ := os.ReadFile(filepath.Join(directory, "root.key"))
	*clock = clock.Add(7 * time.Hour)
	if same, _ := a.certificate(); same != first {
		t.Fatal("leaf renewed before two thirds of its lifetime")
	}
	*clock = clock.Add(2 * time.Hour)
	renewed, err := a.certificate()
	if err != nil || renewed == first || !renewed.Leaf.NotAfter.After(first.Leaf.NotAfter) {
		t.Fatal("leaf was not renewed with a third of its lifetime left", err)
	}
	if !first.Leaf.NotAfter.After(*clock) {
		t.Fatal("renewal waited until expiry")
	}
	verifyLeaf(t, renewed, rootPEM, "queue.local", *clock)
	if !bytes.Equal(renewed.Certificate[1], first.Certificate[1]) {
		t.Fatal("intermediate renewed too early")
	}
	for range 12 {
		*clock = clock.Add(10 * time.Hour)
		current, err := a.certificate()
		if err != nil {
			t.Fatal(err)
		}
		verifyLeaf(t, current, rootPEM, "queue.local", *clock)
	}
	latest, _ := a.certificate()
	if bytes.Equal(latest.Certificate[1], first.Certificate[1]) {
		t.Fatal("intermediate was not renewed before expiry")
	}
	stored, _ := os.ReadFile(filepath.Join(directory, "intermediate.crt"))
	if block, _ := pem.Decode(stored); block == nil || !bytes.Equal(block.Bytes, latest.Certificate[1]) {
		t.Fatal("renewed intermediate was not persisted")
	}
	currentRoot, _ := os.ReadFile(c.p.certificate)
	currentKey, _ := os.ReadFile(filepath.Join(directory, "root.key"))
	if !bytes.Equal(currentRoot, rootPEM) || !bytes.Equal(currentKey, rootKey) {
		t.Fatal("renewal replaced the phone-trusted root")
	}
	if _, err := loadAuthority(c.p, []string{"queue.local"}); err != nil {
		t.Fatal("renewed storage does not reload", err)
	}
}

type caddyCertificateLayout struct {
	CommonName     string   `json:"common_name"`
	KeyUsage       []string `json:"key_usage"`
	ExtKeyUsage    []string `json:"ext_key_usage"`
	MaxPathLen     int      `json:"max_path_len"`
	MaxPathLenZero bool     `json:"max_path_len_zero"`
	LifetimeHours  int      `json:"lifetime_hours"`
}

type caddyLayout struct {
	Source        string `json:"source"`
	DirectoryMode string `json:"directory_mode"`
	Files         []struct {
		Path    string `json:"path"`
		Mode    string `json:"mode"`
		PEMType string `json:"pem_type"`
	} `json:"files"`
	Key          string                 `json:"key"`
	Root         caddyCertificateLayout `json:"root"`
	Intermediate caddyCertificateLayout `json:"intermediate"`
	Leaf         caddyCertificateLayout `json:"leaf"`
}

func readCaddyLayout(t *testing.T) caddyLayout {
	t.Helper()
	body, err := os.ReadFile("testdata/caddy-layout.json")
	if err != nil {
		t.Fatal(err)
	}
	var layout caddyLayout
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&layout); err != nil || len(layout.Files) != 4 || layout.Key != "ECDSA P-256" {
		t.Fatal("invalid Caddy layout manifest", err)
	}
	return layout
}

func (l caddyCertificateLayout) template(notBefore time.Time) *x509.Certificate {
	usage := map[string]x509.KeyUsage{"cert_sign": x509.KeyUsageCertSign, "crl_sign": x509.KeyUsageCRLSign, "digital_signature": x509.KeyUsageDigitalSignature}
	template := &x509.Certificate{Subject: pkix.Name{CommonName: l.CommonName}, NotBefore: notBefore, NotAfter: notBefore.Add(time.Duration(l.LifetimeHours) * time.Hour), IsCA: true, BasicConstraintsValid: true, MaxPathLen: l.MaxPathLen, MaxPathLenZero: l.MaxPathLenZero}
	for _, name := range l.KeyUsage {
		template.KeyUsage |= usage[name]
	}
	return template
}

// seedCaddyStorage generates fresh throwaway CA material in the exact layout
// the Caddy-based gateway created (testdata/caddy-layout.json), issued at
// issued, and returns the written files by base name.
func seedCaddyStorage(t *testing.T, p remotePaths, issued time.Time) map[string][]byte {
	t.Helper()
	layout := readCaddyLayout(t)
	root, rootKey, err := sign(layout.Root.template(issued), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	intermediate, interKey, err := sign(layout.Intermediate.template(issued), root, rootKey)
	if err != nil {
		t.Fatal(err)
	}
	der := map[string][]byte{"root.crt": root.Raw, "intermediate.crt": intermediate.Raw}
	for name, key := range map[string]*ecdsa.PrivateKey{"root.key": rootKey, "intermediate.key": interKey} {
		if der[name], err = x509.MarshalECPrivateKey(key); err != nil {
			t.Fatal(err)
		}
	}
	directoryMode, err := strconv.ParseUint(layout.DirectoryMode, 8, 32)
	if err != nil {
		t.Fatal(err)
	}
	files := map[string][]byte{}
	for _, file := range layout.Files {
		mode, err := strconv.ParseUint(file.Mode, 8, 32)
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(p.state, "caddy", file.Path)
		if err := os.MkdirAll(filepath.Dir(path), os.FileMode(directoryMode)); err != nil {
			t.Fatal(err)
		}
		data := pem.EncodeToMemory(&pem.Block{Type: file.PEMType, Bytes: der[filepath.Base(file.Path)]})
		if err := os.WriteFile(path, data, os.FileMode(mode)); err != nil {
			t.Fatal(err)
		}
		files[filepath.Base(file.Path)] = data
	}
	return files
}

func TestAuthorityMigratesCaddyStorageWithoutReplacingRoot(t *testing.T) {
	layout := readCaddyLayout(t)
	issued := time.Now().Truncate(time.Second)
	for _, scenario := range []string{"valid-intermediate", "expired-intermediate"} {
		t.Run(scenario, func(t *testing.T) {
			c := fixtureController(t)
			files := seedCaddyStorage(t, c.p, issued)
			block, _ := pem.Decode(files["intermediate.crt"])
			a, err := loadAuthority(c.p, []string{"127.0.0.1", "queue.local"})
			if err != nil {
				t.Fatal("existing Caddy storage refused", err)
			}
			now := issued.Add(time.Hour)
			if scenario == "expired-intermediate" {
				now = issued.Add(time.Duration(layout.Intermediate.LifetimeHours)*time.Hour + 30*24*time.Hour)
			}
			_, a.now = fixedClock(now)
			certificate, err := a.certificate()
			if err != nil {
				t.Fatal(err)
			}
			var leaf *x509.Certificate
			for _, host := range []string{"127.0.0.1", "queue.local"} {
				leaf = verifyLeaf(t, certificate, files["root.crt"], host, now)
			}
			extended := map[string]x509.ExtKeyUsage{"server_auth": x509.ExtKeyUsageServerAuth, "client_auth": x509.ExtKeyUsageClientAuth}
			for _, name := range layout.Leaf.ExtKeyUsage {
				if !slices.Contains(leaf.ExtKeyUsage, extended[name]) {
					t.Fatal("leaf lacks the Caddy extended key usage", name)
				}
			}
			if leaf.Subject.CommonName != layout.Leaf.CommonName || leaf.KeyUsage != layout.Leaf.template(now).KeyUsage {
				t.Fatal("leaf profile differs from the Caddy leaf")
			}
			directory := filepath.Dir(c.p.certificate)
			for _, name := range []string{"root.crt", "root.key"} {
				body, _ := os.ReadFile(filepath.Join(directory, name))
				if !bytes.Equal(body, files[name]) {
					t.Fatal("migration changed phone trust", name)
				}
			}
			reusedIntermediate := bytes.Equal(certificate.Certificate[1], block.Bytes)
			if reusedIntermediate != (scenario == "valid-intermediate") {
				t.Fatal("intermediate reuse does not follow its validity", reusedIntermediate)
			}
			stored, _ := os.ReadFile(filepath.Join(directory, "intermediate.crt"))
			if reusedIntermediate != bytes.Equal(stored, files["intermediate.crt"]) {
				t.Fatal("stored intermediate does not match the served chain")
			}
		})
	}
}

func TestAuthorityRemintsBrokenIntermediateUnderSameRoot(t *testing.T) {
	for _, scenario := range []string{"missing-intermediate-key", "missing-intermediate-cert", "mismatched-intermediate-key", "foreign-intermediate"} {
		t.Run(scenario, func(t *testing.T) {
			c := fixtureController(t)
			files := makeCAAssets(t, c.p)
			directory := filepath.Dir(c.p.certificate)
			switch scenario {
			case "missing-intermediate-key":
				_ = os.Remove(filepath.Join(directory, "intermediate.key"))
			case "missing-intermediate-cert":
				_ = os.Remove(filepath.Join(directory, "intermediate.crt"))
			case "mismatched-intermediate-key":
				_ = os.WriteFile(filepath.Join(directory, "intermediate.key"), files["root.key"], 0600)
			case "foreign-intermediate":
				foreign := makeCAAssets(t, fixtureController(t).p)
				for _, name := range []string{"intermediate.crt", "intermediate.key"} {
					_ = os.WriteFile(filepath.Join(directory, name), foreign[name], 0600)
				}
			}
			a, err := loadAuthority(c.p, []string{"queue.local"})
			if err != nil || a.inter != nil {
				t.Fatal("broken intermediate was not discarded", err)
			}
			var logged bytes.Buffer
			a.errorLog = &logged
			certificate, err := a.certificate()
			if err != nil {
				t.Fatal(err)
			}
			a.leaf = nil
			if _, err := a.certificate(); err != nil || strings.Count(logged.String(), "discarded a stored intermediate") != 1 {
				t.Fatal("discarded intermediate was not logged exactly once", logged.String(), err)
			}
			verifyLeaf(t, certificate, files["root.crt"], "queue.local", time.Now())
			for _, name := range []string{"root.crt", "root.key"} {
				if body, _ := os.ReadFile(filepath.Join(directory, name)); !bytes.Equal(body, files[name]) {
					t.Fatal("reminting changed phone trust", name)
				}
			}
			if reloaded, err := loadAuthority(c.p, nil); err != nil || reloaded.inter == nil || !bytes.Equal(reloaded.inter.Raw, certificate.Certificate[1]) {
				t.Fatal("reminted intermediate was not stored as a matching pair", err)
			}
		})
	}
}

func TestAuthorityReplacesLoneRootKey(t *testing.T) {
	c := fixtureController(t)
	files := makeCAAssets(t, c.p)
	directory := filepath.Dir(c.p.certificate)
	for _, name := range []string{"root.crt", "intermediate.crt", "intermediate.key"} {
		_ = os.Remove(filepath.Join(directory, name))
	}
	a, err := loadAuthority(c.p, []string{"queue.local"})
	if err != nil || a.root != nil {
		t.Fatal("lone root key was not treated as a fresh install", err)
	}
	certificate, err := a.certificate()
	if err != nil {
		t.Fatal(err)
	}
	rootPEM, _ := os.ReadFile(c.p.certificate)
	verifyLeaf(t, certificate, rootPEM, "queue.local", time.Now())
	if key, _ := os.ReadFile(filepath.Join(directory, "root.key")); bytes.Equal(key, files["root.key"]) {
		t.Fatal("orphaned root key was reused without its certificate")
	}
}

func TestAuthorityKeepsCurrentIntermediateWhenRenewalFails(t *testing.T) {
	c := fixtureController(t)
	a, err := loadAuthority(c.p, []string{"queue.local"})
	if err != nil {
		t.Fatal(err)
	}
	var logged bytes.Buffer
	a.errorLog = &logged
	clock, now := fixedClock(time.Now())
	a.now = now
	first, err := a.certificate()
	if err != nil {
		t.Fatal(err)
	}
	directory := filepath.Dir(c.p.certificate)
	setMode(t, directory, 0500)
	t.Cleanup(func() { setMode(t, directory, 0700) })
	if err := os.WriteFile(filepath.Join(directory, "probe"), nil, 0600); err == nil {
		_ = os.Remove(filepath.Join(directory, "probe"))
		t.Skip("the read-only directory fixture does not apply to this process token")
	}
	*clock = clock.Add(5 * 24 * time.Hour)
	current, err := a.certificate()
	if err != nil || !bytes.Equal(current.Certificate[1], first.Certificate[1]) || current == first {
		t.Fatal("failed renewal stopped leaf issuance with a valid intermediate", err)
	}
	rootPEM, _ := os.ReadFile(c.p.certificate)
	verifyLeaf(t, current, rootPEM, "queue.local", *clock)
	if !strings.Contains(logged.String(), "intermediate renewal failed: ") || !strings.Contains(logged.String(), "permission denied") {
		t.Fatal("failed renewal was not logged")
	}
	*clock = a.inter.NotAfter.Add(time.Minute)
	if _, err := a.certificate(); err == nil || !strings.Contains(err.Error(), "permission denied") {
		t.Fatal("expired intermediate kept signing after renewal failed")
	}
}

func TestAuthorityReissuesLeafAfterClockMovesBack(t *testing.T) {
	c := fixtureController(t)
	a, err := loadAuthority(c.p, []string{"queue.local"})
	if err != nil {
		t.Fatal(err)
	}
	clock, now := fixedClock(time.Now())
	a.now = now
	first, err := a.certificate()
	if err != nil {
		t.Fatal(err)
	}
	*clock = clock.Add(-2 * time.Hour)
	current, err := a.certificate()
	if err != nil || current == first || current.Leaf.NotBefore.After(*clock) {
		t.Fatal("cached leaf served before its validity window", err)
	}
}

func TestAuthorityRefusesExpiredRoot(t *testing.T) {
	c := fixtureController(t)
	seedCaddyStorage(t, c.p, time.Now())
	a, err := loadAuthority(c.p, []string{"queue.local"})
	if err != nil {
		t.Fatal(err)
	}
	_, a.now = fixedClock(a.root.NotAfter.Add(time.Hour))
	if _, err := a.certificate(); err == nil {
		t.Fatal("expired root issued a leaf")
	}
}

func TestGatewayServesTLSWithParityBoundaries(t *testing.T) {
	c := fixtureController(t)
	settings := testSettings()
	settings.Hosts = []string{"127.0.0.1", "queue.local"}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	settings.Port = listener.Addr().(*net.TCPAddr).Port
	// The race detector cannot see ordering through the TCP connection.
	seen := make(chan http.Header, 4)
	g, err := newGateway(&settings, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen <- r.Header.Clone()
		_, _ = io.WriteString(w, r.Proto)
	}))
	if err != nil {
		t.Fatal(err)
	}
	g.auth.compare = func(_, password []byte) (bool, error) { return string(password) == "fixture", nil }
	ca, err := loadAuthority(c.p, settings.Hosts)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ca.certificate(); err != nil {
		t.Fatal(err)
	}
	server, done := serveGateway(listener, ca, g, io.Discard)
	t.Cleanup(func() { _ = server.Close(); <-done })
	if server.ReadHeaderTimeout != 5*time.Second || server.ReadTimeout != 30*time.Second || server.WriteTimeout != gatewayResponseTimeout || server.IdleTimeout != 30*time.Second || server.MaxHeaderBytes != 16384 {
		t.Fatal("gateway timeouts changed")
	}
	rootPEM, _ := os.ReadFile(c.p.certificate)
	roots := x509.NewCertPool()
	roots.AppendCertsFromPEM(rootPEM)
	address := listener.Addr().String()
	request := func(t *testing.T, config *tls.Config, http2 bool, host, password string) *http.Response {
		t.Helper()
		transport := &http.Transport{TLSClientConfig: config, ForceAttemptHTTP2: http2}
		t.Cleanup(transport.CloseIdleConnections)
		r, _ := http.NewRequest("GET", "https://"+address+"/api/csrf", nil)
		r.Host = host
		if password != "" {
			r.SetBasicAuth(username, password)
		}
		r.Header.Set("Forwarded", "for=192.0.2.200")
		r.Header.Set("X-Forwarded-For", "192.0.2.201")
		r.Header.Set("X-Forwarded-Host", "evil.test")
		r.Header.Set("X-Forwarded-Proto", "http")
		response, err := (&http.Client{Transport: transport, Timeout: 5 * time.Second}).Do(r)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { response.Body.Close() })
		return response
	}
	trusted := func() *tls.Config { return &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12} }
	for _, http2 := range []bool{false, true} {
		config := trusted()
		if !http2 {
			config.NextProtos = []string{"http/1.1"}
		}
		response := request(t, config, http2, address, "fixture")
		body, _ := io.ReadAll(response.Body)
		if response.StatusCode != 200 || response.ProtoMajor != map[bool]int{false: 1, true: 2}[http2] || string(body) != response.Proto {
			t.Fatal("authenticated HTTPS failed", http2, response.Status, response.Proto)
		}
		if _, ok := response.Header["Server"]; ok {
			t.Fatal("gateway sent a Server header")
		}
		headers := <-seen
		for _, name := range []string{"Authorization", "Forwarded", "X-Forwarded-For", "X-Forwarded-Host", "X-Forwarded-Proto"} {
			if headers.Get(name) != "" {
				t.Fatal("API received client credential or proxy metadata", name)
			}
		}
	}
	response := request(t, trusted(), true, "QUEUE.local:"+strings.Split(address, ":")[1], "wrong")
	if response.StatusCode != 401 || response.Header.Get("Www-Authenticate") != `Basic realm="restricted"` {
		t.Fatal("wrong credentials did not receive the Basic challenge", response.Status)
	}
	if response := request(t, trusted(), true, "other.local", ""); response.StatusCode != http.StatusMisdirectedRequest {
		t.Fatal("unmatched host reached authentication", response.Status)
	}
	legacy := &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS10, MaxVersion: tls.VersionTLS11}
	if connection, err := tls.Dial("tcp", address, legacy); err == nil {
		connection.Close()
		t.Fatal("gateway accepted TLS below 1.2")
	}
	cbc := &tls.Config{RootCAs: roots, MaxVersion: tls.VersionTLS12, CipherSuites: []uint16{tls.TLS_ECDHE_ECDSA_WITH_AES_128_CBC_SHA, tls.TLS_ECDHE_ECDSA_WITH_AES_128_CBC_SHA256}}
	if connection, err := tls.Dial("tcp", address, cbc); err == nil {
		connection.Close()
		t.Fatal("gateway accepted a CBC cipher suite")
	}
	if connection, err := tls.Dial("tcp", address, &tls.Config{RootCAs: roots, MaxVersion: tls.VersionTLS12}); err != nil {
		t.Fatal("gateway refused TLS 1.2 with AEAD suites", err)
	} else {
		connection.Close()
	}
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	recorder := httptest.NewRecorder()
	g.ServeHTTP(recorder, httptest.NewRequestWithContext(cancelled, "GET", "https://queue.local/", nil))
	if recorder.Code != http.StatusServiceUnavailable {
		t.Fatal("cancelled request got a success status", recorder.Code)
	}
	if connection, err := tls.Dial("tcp", address, &tls.Config{RootCAs: roots, ServerName: "other.local"}); err == nil {
		connection.Close()
		t.Fatal("gateway served a certificate for an unknown SNI name")
	}
	if !gatewayReady(t.Context(), c.p, &settings) {
		t.Fatal("readiness probe rejected the running gateway")
	}
}

func TestGatewayLogRotatesWithBoundedBackups(t *testing.T) {
	c := fixtureController(t)
	path := filepath.Join(c.p.state, "gateway.log")
	for i, body := range []string{"b1", "b2", "b3"} {
		if err := os.WriteFile(fmt.Sprintf("%s.%d", path, i+1), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	old := time.Now().Add(-8 * 24 * time.Hour)
	if err := os.Chtimes(path+".2", old, old); err != nil {
		t.Fatal(err)
	}
	l, err := openGatewayLog(c.p)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if _, err := l.Write(bytes.Repeat([]byte("x"), gatewayLogLimit)); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Write([]byte("y")); err != nil {
		t.Fatal(err)
	}
	expect := map[string]int64{path: 1, path + ".1": gatewayLogLimit, path + ".2": 2}
	for name, size := range expect {
		info, err := lstat(name)
		if err != nil || info.Size() != size || info.Mode().Perm() != 0600 {
			t.Fatal("rotation produced an unexpected log", name, err)
		}
	}
	if body, _ := os.ReadFile(path + ".2"); string(body) != "b1" {
		t.Fatal("backups did not shift")
	}
	for _, name := range []string{path + ".3", path + ".4"} {
		if _, err := os.Lstat(name); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("rotation kept the oldest or a stale backup", name)
		}
	}
}

func TestGatewayLogReopensAfterFailedOpen(t *testing.T) {
	c := fixtureController(t)
	l, err := openGatewayLog(c.p)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	_ = l.file.Close()
	l.file = nil
	if err := os.Remove(l.path); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Write([]byte("after reopen\n")); err != nil {
		t.Fatal("log stayed unavailable after its file could be opened again", err)
	}
	if body, _ := os.ReadFile(l.path); string(body) != "after reopen\n" {
		t.Fatal("reopened log did not receive the write")
	}
}
