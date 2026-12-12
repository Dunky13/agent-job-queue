package remote

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/crypto/bcrypt"
)

const embeddedGateway = "embedded-stdlib-v1"
const gatewayResponseTimeout = 30 * time.Second

// Rotation matches the replaced Caddy file writer: 2 MiB, three backups, seven days.
const (
	gatewayLogLimit   = 2 << 20
	gatewayLogBackups = 3
	gatewayLogMaxAge  = 7 * 24 * time.Hour
)

type gatewayLog struct {
	mu   sync.Mutex
	path string
	file *os.File
	size int64
}

func openGatewayLog(p remotePaths) (*gatewayLog, error) {
	l := &gatewayLog{path: filepath.Join(p.state, "gateway.log")}
	return l, l.open()
}

func (l *gatewayLog) open() error {
	fd, err := syscall.Open(l.path, syscall.O_CREAT|syscall.O_WRONLY|syscall.O_APPEND|syscall.O_NONBLOCK|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0600)
	if err != nil {
		return errors.New("Private gateway log could not be opened safely")
	}
	file := os.NewFile(uintptr(fd), l.path)
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || !ownedByCurrentUser(info) || info.Mode().Perm()&0077 != 0 {
		file.Close()
		return errors.New("Unsafe private gateway log")
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || stat.Nlink != 1 {
		file.Close()
		return errors.New("Unsafe private gateway log links")
	}
	l.file, l.size = file, info.Size()
	return nil
}

func (l *gatewayLog) Write(b []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.file != nil && l.size > 0 && l.size+int64(len(b)) > gatewayLogLimit {
		_ = l.file.Close()
		l.file = nil
		for i := gatewayLogBackups; i > 0; i-- {
			newer := l.path
			if i > 1 {
				newer = fmt.Sprintf("%s.%d", l.path, i-1)
			}
			_ = os.Rename(newer, fmt.Sprintf("%s.%d", l.path, i))
		}
		for i := 1; i <= gatewayLogBackups; i++ {
			name := fmt.Sprintf("%s.%d", l.path, i)
			if info, err := os.Lstat(name); err == nil && time.Since(info.ModTime()) > gatewayLogMaxAge {
				_ = os.Remove(name)
			}
		}
		_ = l.open()
	}
	if l.file == nil {
		if err := l.open(); err != nil {
			return 0, err
		}
	}
	n, err := l.file.Write(b)
	l.size += int64(n)
	return n, err
}

func (l *gatewayLog) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.file == nil {
		return nil
	}
	err := l.file.Close()
	l.file = nil
	return err
}

// basicAuth checks the single `agent` account against the stored cost-14
// bcrypt hash. Like the Caddy basic_auth cache it replaces, results (including
// failures) are cached, bounded to authCacheLimit, and concurrent checks of
// one credential share a single bcrypt run. Keys are HMACs under a per-process
// random key, so plaintext passwords are never retained.
type basicAuth struct {
	hash    []byte
	compare func(hash, password []byte) (bool, error)
	key     [32]byte
	mu      sync.Mutex
	cache   map[[32]byte]bool
	flights map[[32]byte]*authFlight
}

type authFlight struct {
	done chan struct{}
	same bool
	err  error
}

const authCacheLimit = 1000

func bcryptCompare(hash, password []byte) (bool, error) {
	err := bcrypt.CompareHashAndPassword(hash, password)
	if errors.Is(err, bcrypt.ErrMismatchedHashAndPassword) {
		return false, nil
	}
	return err == nil, err
}

func newBasicAuth(hash string) (*basicAuth, error) {
	b := &basicAuth{hash: []byte(hash), compare: bcryptCompare, cache: make(map[[32]byte]bool), flights: make(map[[32]byte]*authFlight)}
	_, err := rand.Read(b.key[:])
	return b, err
}

func (b *basicAuth) verify(password string) (bool, error) {
	mac := hmac.New(sha256.New, b.key[:])
	mac.Write([]byte(password))
	var key [32]byte
	mac.Sum(key[:0])
	b.mu.Lock()
	if same, ok := b.cache[key]; ok {
		b.mu.Unlock()
		return same, nil
	}
	if flight := b.flights[key]; flight != nil {
		b.mu.Unlock()
		<-flight.done
		return flight.same, flight.err
	}
	flight := &authFlight{done: make(chan struct{}), err: errors.New("Remote credential check failed")}
	b.flights[key] = flight
	b.mu.Unlock()
	defer func() {
		b.mu.Lock()
		delete(b.flights, key)
		if flight.err == nil {
			if len(b.cache) >= authCacheLimit {
				for old := range b.cache {
					delete(b.cache, old)
					break
				}
			}
			b.cache[key] = flight.same
		}
		b.mu.Unlock()
		close(flight.done)
	}()
	flight.same, flight.err = b.compare(b.hash, []byte(password))
	return flight.same, flight.err
}

// authenticate answers missing or wrong credentials with the same Basic
// challenge Caddy sent. Missing credentials never reach bcrypt.
func (b *basicAuth) authenticate(w http.ResponseWriter, r *http.Request) error {
	user, password, ok := r.BasicAuth()
	if ok {
		same, err := b.verify(password)
		if err == nil && same && subtle.ConstantTimeCompare([]byte(user), []byte(username)) == 1 {
			return nil
		}
	}
	w.Header().Set("Www-Authenticate", `Basic realm="restricted"`)
	return statusError{http.StatusUnauthorized, errors.New("Remote authentication failed")}
}

// gateway is the HTTPS request chain: host match, authentication admission,
// Basic auth, then the queue API with credentials and proxy metadata removed.
type gateway struct {
	hosts     map[string]bool
	auth      *basicAuth
	admission *authAdmission
	next      http.Handler
}

// newGateway validates settings and builds the request chain. It does not
// bind ports, create certificate material, or touch service state.
func newGateway(settings *Settings, next http.Handler) (*gateway, error) {
	if settings == nil || len(settings.Hosts) == 0 || settings.Port < 1024 || settings.Port > 65535 || settings.Username != username || !bcryptHash.MatchString(settings.PasswordHash) {
		return nil, errors.New("Invalid embedded gateway settings")
	}
	g := &gateway{hosts: make(map[string]bool), next: next}
	for _, host := range settings.Hosts {
		if !hostPattern.MatchString(host) {
			return nil, errors.New("Invalid remote host configuration")
		}
		g.hosts[strings.ToLower(host)] = true
	}
	if cost, err := bcrypt.Cost([]byte(settings.PasswordHash)); err != nil || cost != 14 {
		return nil, errors.New("Invalid remote credential configuration")
	}
	limits := defaultAuthAdmission()
	if settings.AuthAdmission != nil {
		limits = *settings.AuthAdmission
	}
	var err error
	if g.auth, err = newBasicAuth(settings.PasswordHash); err != nil {
		return nil, err
	}
	if g.admission, err = newAuthAdmission(limits, g.auth.authenticate); err != nil {
		return nil, err
	}
	return g, nil
}

func (g *gateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	host := r.Host
	if name, _, err := net.SplitHostPort(host); err == nil {
		host = name
	}
	if !g.hosts[strings.ToLower(host)] {
		w.WriteHeader(http.StatusMisdirectedRequest)
		return
	}
	err := g.admission.ServeHTTP(w, r, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for _, name := range []string{"Authorization", "Forwarded", "X-Forwarded-For", "X-Forwarded-Host", "X-Forwarded-Proto"} {
			r.Header.Del(name)
		}
		g.next.ServeHTTP(w, r)
	}))
	var status statusError
	if errors.As(err, &status) {
		w.WriteHeader(status.status)
	} else if err != nil {
		w.WriteHeader(http.StatusServiceUnavailable)
	}
}

// serveGateway serves the chain over HTTPS (HTTP/1.1 and HTTP/2, TLS 1.2+)
// on listener with the former Caddy timeouts. TLS 1.2 is limited to the
// ECDHE AEAD suites, matching Caddy's default; TLS 1.3 suites are AEAD only.
func serveGateway(listener net.Listener, ca *authority, handler http.Handler, errorLog io.Writer) (*http.Server, <-chan error) {
	server := &http.Server{
		Handler: handler,
		TLSConfig: &tls.Config{MinVersion: tls.VersionTLS12, GetCertificate: ca.getCertificate, CipherSuites: []uint16{
			tls.TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256, tls.TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256,
			tls.TLS_ECDHE_ECDSA_WITH_AES_256_GCM_SHA384, tls.TLS_ECDHE_RSA_WITH_AES_256_GCM_SHA384,
			tls.TLS_ECDHE_ECDSA_WITH_CHACHA20_POLY1305_SHA256, tls.TLS_ECDHE_RSA_WITH_CHACHA20_POLY1305_SHA256,
		}},
		ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 30 * time.Second, WriteTimeout: gatewayResponseTimeout, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 16384,
		ErrorLog: log.New(errorLog, "", log.LstdFlags),
	}
	done := make(chan error, 1)
	go func() { done <- server.ServeTLS(listener, "", "") }()
	return server, done
}

// gatewayReady validates the root-trusted HTTPS Basic challenge. Stored bcrypt
// hashes cannot reconstruct a password; authenticated mutations are checked by
// the isolated real-gateway acceptance suite.
func gatewayReady(ctx context.Context, p remotePaths, settings *Settings) bool {
	certificate, exists, err := readCAAsset(p.certificate, false)
	if err != nil || !exists {
		return false
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(certificate) {
		return false
	}
	transport := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}, DisableKeepAlives: true}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	request, err := http.NewRequestWithContext(ctx, "GET", fmt.Sprintf("https://%s:%d/api/csrf", settings.Hosts[0], settings.Port), nil)
	if err != nil {
		return false
	}
	response, err := client.Do(request)
	if err != nil {
		return false
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 4096))
	_ = response.Body.Close()
	return response.StatusCode == http.StatusUnauthorized && strings.HasPrefix(response.Header.Get("Www-Authenticate"), "Basic ")
}
