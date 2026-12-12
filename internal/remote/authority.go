package remote

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Lifetimes match the Caddy local CA defaults the stored trust came from.
const (
	rootLifetime         = 24 * time.Hour * 30 * 12 * 10
	intermediateLifetime = 7 * 24 * time.Hour
	leafLifetime         = 12 * time.Hour
)

// authority signs short-lived LAN leaf certificates under the phone-trusted
// root. It keeps Caddy's storage layout so existing phones need no new root.
type authority struct {
	directory string
	hosts     []string
	now       func() time.Time
	errorLog  io.Writer
	// discarded marks a broken stored intermediate, logged once when reminted.
	discarded bool

	mu       sync.Mutex
	root     *x509.Certificate
	rootKey  crypto.Signer
	inter    *x509.Certificate
	interKey crypto.Signer
	leaf     *tls.Certificate
}

func readCAAsset(path string, private bool) ([]byte, bool, error) {
	fd, err := syscall.Open(path, syscall.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, errors.New("Existing remote certificate material could not be verified")
	}
	file := os.NewFile(uintptr(fd), path)
	defer file.Close()
	info, err := file.Stat()
	var links uint64
	if err == nil {
		if stat, ok := info.Sys().(*syscall.Stat_t); ok {
			links = uint64(stat.Nlink)
		}
	}
	if err != nil || !info.Mode().IsRegular() || !ownedByCurrentUser(info) || links != 1 || info.Mode().Perm()&0022 != 0 || private && info.Mode().Perm()&0077 != 0 || info.Size() > 131072 {
		return nil, false, errors.New("Unsafe existing remote certificate material")
	}
	body, err := io.ReadAll(io.LimitReader(file, 131073))
	if err != nil || len(body) > 131072 {
		return nil, false, errors.New("Existing remote certificate material could not be read")
	}
	return body, true, nil
}

func parseCAPair(certificate, key []byte) (*x509.Certificate, crypto.Signer, bool) {
	pair, err := tls.X509KeyPair(certificate, key)
	if err != nil || len(pair.Certificate) != 1 {
		return nil, nil, false
	}
	signer, ok := pair.PrivateKey.(crypto.Signer)
	parsed, err := x509.ParseCertificate(pair.Certificate[0])
	return parsed, signer, ok && err == nil
}

// loadAuthority reads and validates existing CA storage without writing. It
// refuses a partial or mismatched root so an upgrade never silently replaces
// phone trust. Phones trust only the root, so an intermediate that is partial,
// mismatched or not signed by that root is discarded and reminted, and a lone
// root.key without root.crt or intermediate files was never trusted and is
// replaced like a fresh install.
func loadAuthority(p remotePaths, hosts []string) (*authority, error) {
	a := &authority{directory: filepath.Dir(p.certificate), now: time.Now}
	for _, host := range hosts {
		a.hosts = append(a.hosts, strings.ToLower(host))
	}
	for current := a.directory; current != p.state && current != filepath.Dir(current); current = filepath.Dir(current) {
		info, err := os.Lstat(current)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil || !info.IsDir() || !ownedByCurrentUser(info) || info.Mode().Perm()&0022 != 0 {
			return nil, errors.New("Unsafe existing remote certificate directory")
		}
	}
	rootCert, hasRootCert, err := readCAAsset(filepath.Join(a.directory, "root.crt"), false)
	if err != nil {
		return nil, err
	}
	rootKey, hasRootKey, err := readCAAsset(filepath.Join(a.directory, "root.key"), true)
	if err != nil {
		return nil, err
	}
	interCert, hasInterCert, err := readCAAsset(filepath.Join(a.directory, "intermediate.crt"), false)
	if err != nil {
		return nil, err
	}
	interKey, hasInterKey, err := readCAAsset(filepath.Join(a.directory, "intermediate.key"), true)
	if err != nil {
		return nil, err
	}
	if hasRootCert && !hasRootKey || !hasRootCert && (hasInterCert || hasInterKey) {
		return nil, errors.New("Remote certificate authority storage is incomplete; restore its matching existing certificates and keys before enabling access")
	}
	if !hasRootCert {
		return a, nil
	}
	var ok bool
	if a.root, a.rootKey, ok = parseCAPair(rootCert, rootKey); !ok {
		return nil, errors.New("Remote certificate authority root certificate and key do not match")
	}
	if !a.root.IsCA || !a.root.BasicConstraintsValid {
		return nil, errors.New("Remote certificate authority root is invalid")
	}
	if hasInterCert || hasInterKey {
		a.inter, a.interKey, ok = parseCAPair(interCert, interKey)
		if !ok || !a.inter.IsCA || a.inter.CheckSignatureFrom(a.root) != nil {
			a.inter, a.interKey, a.discarded = nil, nil, true
		}
	}
	return a, nil
}

// renewDue reports whether less than a third of the certificate lifetime remains.
func renewDue(certificate *x509.Certificate, now time.Time) bool {
	return !now.Before(certificate.NotAfter.Add(-certificate.NotAfter.Sub(certificate.NotBefore) / 3))
}

func earliest(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

func randomSerial() (*big.Int, error) {
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 127))
	if err != nil {
		return nil, err
	}
	return serial.Add(serial, big.NewInt(1)), nil
}

// sign creates a P-256 key and a certificate for it signed by parent, or
// self-signed when parent is nil.
func sign(template, parent *x509.Certificate, parentKey crypto.Signer) (*x509.Certificate, *ecdsa.PrivateKey, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	if template.SerialNumber, err = randomSerial(); err != nil {
		return nil, nil, err
	}
	if parent == nil {
		parent, parentKey = template, key
	}
	der, err := x509.CreateCertificate(rand.Reader, template, parent, &key.PublicKey, parentKey)
	if err != nil {
		return nil, nil, err
	}
	certificate, err := x509.ParseCertificate(der)
	return certificate, key, err
}

// persist writes the key before its certificate, both 0600 via writePrivate.
func (a *authority) persist(name string, certificate *x509.Certificate, key *ecdsa.PrivateKey) error {
	der, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(a.directory, 0700); err != nil {
		return err
	}
	if err := writePrivate(filepath.Join(a.directory, name+".key"), pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: der})); err != nil {
		return err
	}
	return writePrivate(filepath.Join(a.directory, name+".crt"), pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: certificate.Raw}))
}

func (a *authority) certificate() (*tls.Certificate, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := a.now()
	if a.leaf != nil && !renewDue(a.leaf.Leaf, now) && !a.leaf.Leaf.NotBefore.After(now) {
		return a.leaf, nil
	}
	if a.root == nil {
		template := &x509.Certificate{Subject: pkix.Name{CommonName: "Agent Queue Local Authority - ECC Root"}, NotBefore: now.Add(-time.Hour).Truncate(time.Second), NotAfter: now.Add(rootLifetime), IsCA: true, BasicConstraintsValid: true, MaxPathLen: 1, KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageCRLSign}
		root, key, err := sign(template, nil, nil)
		if err == nil {
			err = a.persist("root", root, key)
		}
		if err != nil {
			a.logf(now, "root creation failed: %v", err)
			return nil, fmt.Errorf("Remote certificate authority root could not be created: %w", err)
		}
		a.root, a.rootKey = root, key
	}
	if !now.Before(a.root.NotAfter) {
		return nil, errors.New("Remote certificate authority root has expired")
	}
	// Backdating nests each validity window inside its issuer's: root, then
	// intermediate, then the leaf's one-minute clock-skew allowance.
	if a.inter == nil || renewDue(a.inter, now) || a.inter.NotBefore.After(now) {
		if a.discarded {
			a.logf(now, "discarded a stored intermediate that was partial, mismatched or not signed by the root; minting a new one")
			a.discarded = false
		}
		template := &x509.Certificate{Subject: pkix.Name{CommonName: "Agent Queue Local Authority - ECC Intermediate"}, NotBefore: now.Add(-time.Minute).Truncate(time.Second), NotAfter: earliest(now.Add(intermediateLifetime), a.root.NotAfter), IsCA: true, BasicConstraintsValid: true, MaxPathLenZero: true, KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageCRLSign}
		intermediate, key, err := sign(template, a.root, a.rootKey)
		if err == nil {
			err = a.persist("intermediate", intermediate, key)
		}
		switch {
		case err == nil:
			a.inter, a.interKey = intermediate, key
		case a.inter != nil && now.Before(a.inter.NotAfter) && !a.inter.NotBefore.After(now):
			// Keep signing with the still-valid intermediate; the next leaf retries.
			a.logf(now, "intermediate renewal failed: %v; using the current intermediate until %s", err, a.inter.NotAfter.Format(time.RFC3339))
		default:
			a.logf(now, "intermediate renewal failed: %v", err)
			return nil, fmt.Errorf("Remote certificate authority intermediate could not be renewed: %w", err)
		}
	}
	// Leaf profile matches the Caddy internal issuer: empty subject with
	// critical SANs, digitalSignature, serverAuth and clientAuth.
	template := &x509.Certificate{NotBefore: now.Add(-time.Minute), NotAfter: earliest(now.Add(leafLifetime), a.inter.NotAfter), BasicConstraintsValid: true, KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth}}
	for _, host := range a.hosts {
		if ip := net.ParseIP(host); ip != nil {
			template.IPAddresses = append(template.IPAddresses, ip)
		} else {
			template.DNSNames = append(template.DNSNames, host)
		}
	}
	leaf, key, err := sign(template, a.inter, a.interKey)
	if err != nil {
		a.logf(now, "leaf issuance failed: %v", err)
		return nil, fmt.Errorf("Remote leaf certificate could not be issued: %w", err)
	}
	a.leaf = &tls.Certificate{Certificate: [][]byte{leaf.Raw, a.inter.Raw}, PrivateKey: key, Leaf: leaf}
	return a.leaf, nil
}

// logf records certificate authority events. Errors never carry key material.
func (a *authority) logf(now time.Time, format string, args ...any) {
	if a.errorLog != nil {
		fmt.Fprintf(a.errorLog, "%s certificate authority: %s\n", now.Format(time.RFC3339), fmt.Sprintf(format, args...))
	}
}

// getCertificate refuses unknown SNI names, like Caddy without on-demand TLS.
// Clients connecting to an IP address send no SNI.
func (a *authority) getCertificate(hello *tls.ClientHelloInfo) (*tls.Certificate, error) {
	if hello.ServerName != "" && !slices.Contains(a.hosts, strings.ToLower(hello.ServerName)) {
		return nil, errors.New("Unknown remote TLS server name")
	}
	return a.certificate()
}
