package pages

import (
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"flag"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// The Windows acceptance helper (scripts/test-windows-update.ps1). It makes a throwaway Ed25519 key and a throwaway TLS certificate for localhost, and serves the Windows
// feed of an installer from this computer over HTTPS, signed the way a delivery signs it, so the app can be updated from build N to N+1 with nothing published. It binds
// the loopback address only and never reads WINDOWS_UPDATE_ED_PRIVATE_KEY: nothing it makes can sign for the project.

const localBuildLimit = 999_999_999

// localKeys writes the throwaway key pair and certificate into dir, and prints the public key line the app under test is built with.
func localKeys(dir string, output io.Writer) error {
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	certificate, key, err := localCertificate()
	if err != nil {
		return err
	}
	for name, body := range map[string][]byte{
		"update.private": []byte(base64.StdEncoding.EncodeToString(private.Seed()) + "\n"),
		"update.public":  []byte(base64.StdEncoding.EncodeToString(public) + "\n"),
		"tls.crt":        certificate,
		"tls.key":        key,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), body, 0o600); err != nil {
			return err
		}
	}
	_, err = fmt.Fprintln(output, base64.StdEncoding.EncodeToString(public))
	return err
}

func localCertificate() (certificate, key []byte, err error) {
	private, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(time.Now().UnixNano()), Subject: pkix.Name{CommonName: "localhost"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames: []string{"localhost"}, IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)}, BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &private.PublicKey, private)
	if err != nil {
		return nil, nil, err
	}
	keyDER, err := x509.MarshalECPrivateKey(private)
	if err != nil {
		return nil, nil, err
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}), nil
}

// localFeed builds the feed and signature for the installer at the local server, signed with the throwaway key and verified with its public half.
func localFeed(dir, installerPath, version string, build int, base string) (files map[string][]byte, installer []byte, err error) {
	if build < 1 || build > localBuildLimit || !installerNameFor(version).MatchString(filepath.Base(installerPath)) {
		return nil, nil, errors.New("The installer must be named for the version, and the build must be a positive number")
	}
	secret, err := os.ReadFile(filepath.Join(dir, "update.private"))
	if err != nil {
		return nil, nil, err
	}
	private, err := parseWindowsPrivateKey(string(secret))
	if err != nil {
		return nil, nil, err
	}
	installer, err = boundedFile(installerPath, windowsInstallerLimit)
	if err != nil {
		return nil, nil, err
	}
	release := windowsRelease{Version: version, Build: build, Tag: "build-" + strconv.Itoa(build) + "-0000000", Installer: filepath.Base(installerPath), Base: base}
	feed := []byte(renderWindowsAppcast(release, int64(len(installer)), signWindows(private, installer)))
	detached := signWindows(private, feed)
	if err := verifyWindowsFeed(private.Public().(ed25519.PublicKey), feed, detached, installer, release); err != nil {
		return nil, nil, err
	}
	return map[string][]byte{"/" + windowsAppcastName: feed, "/" + windowsSignatureName: []byte(detached)}, installer, nil
}

// localAddress requires the loopback interface and a port: the helper never listens on anything a network can reach.
func localAddress(listen string) (string, error) {
	host, port, err := net.SplitHostPort(listen)
	if err != nil || (host != "127.0.0.1" && host != "localhost") {
		return "", errors.New("--listen must be 127.0.0.1:<port> or localhost:<port>")
	}
	if number, err := strconv.Atoi(port); err != nil || number < 1 || number > 65535 {
		return "", errors.New("--listen needs a port")
	}
	return "localhost:" + port, nil
}

// localServe serves the feed of one installer until the process is ended.
func localServe(dir, installerPath, version string, build int, listen string, output io.Writer) error {
	authority, err := localAddress(listen)
	if err != nil {
		return err
	}
	base := "https://" + authority + "/releases"
	files, installer, err := localFeed(dir, installerPath, version, build, base)
	if err != nil {
		return err
	}
	name := filepath.Base(installerPath)
	tag := "build-" + strconv.Itoa(build) + "-0000000"
	mux := http.NewServeMux()
	for path, body := range files {
		mux.HandleFunc(path, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(body) })
	}
	mux.HandleFunc("/releases/download/"+tag+"/"+name, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", strconv.Itoa(len(installer)))
		_, _ = w.Write(installer)
	})
	mux.HandleFunc("/releases/tag/"+tag, func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "release "+tag) })
	pair, err := tls.LoadX509KeyPair(filepath.Join(dir, "tls.crt"), filepath.Join(dir, "tls.key"))
	if err != nil {
		return err
	}
	listener, err := tls.Listen("tcp", strings.Replace(authority, "localhost", "127.0.0.1", 1), &tls.Config{Certificates: []tls.Certificate{pair}, MinVersion: tls.VersionTLS12})
	if err != nil {
		return err
	}
	fmt.Fprintf(output, "Serving build %d from https://%s/%s\n", build, authority, windowsAppcastName)
	server := &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	return server.Serve(listener)
}

// LocalWindowsFeed runs the acceptance helper: `keys --dir D` or `serve --dir D --installer F --version V --build N --listen 127.0.0.1:P`.
func LocalWindowsFeed(arguments []string, output io.Writer) error {
	if len(arguments) == 0 {
		return errors.New("Expected keys or serve")
	}
	flags := flag.NewFlagSet("queue-pages windows-acceptance "+arguments[0], flag.ContinueOnError)
	dir := flags.String("dir", "", "Directory for the throwaway key and certificate")
	installer := flags.String("installer", "", "Installer to serve")
	version := flags.String("version", "", "Release version the installer is named for")
	build := flags.Int("build", 0, "Build number of the installer")
	listen := flags.String("listen", "127.0.0.1:0", "Loopback address to listen on")
	if err := flags.Parse(arguments[1:]); err != nil {
		return err
	}
	if *dir == "" || flags.NArg() != 0 {
		return errors.New("--dir is required")
	}
	switch arguments[0] {
	case "keys":
		return localKeys(*dir, output)
	case "serve":
		return localServe(*dir, *installer, *version, *build, *listen, output)
	}
	return errors.New("Expected keys or serve")
}
