package pages

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"html"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

// The Windows feed (ADR 0015). The Windows app reads appcast-windows.xml through NetSparkle in strict mode: the feed is the
// same Sparkle format as the Mac's, but its signature is a detached file, appcast-windows.xml.signature, and its key is a
// separate Ed25519 key (WINDOWS_UPDATE_ED_PRIVATE_KEY), so one leaked key never reaches the other platform. Both are
// signed here with Go's crypto/ed25519; nothing in this file is cryptography of its own.
const (
	windowsAppcastName    = "appcast-windows.xml"
	windowsSignatureName  = windowsAppcastName + ".signature"
	windowsKeyVariable    = "WINDOWS_UPDATE_ED_PRIVATE_KEY"
	windowsInstallerLimit = 300 << 20
	windowsDescription    = "Agent Queue %s (build %d). What changed is on the release page."
)

var windowsSignaturePattern = regexp.MustCompile(`^[A-Za-z0-9+/]{86}==$`)

// windowsRelease is what the Windows feed says about one release: the release identity (the Mac's manifest), and the installer.
type windowsRelease struct {
	Version   string
	Build     int
	Tag       string
	Installer string // file name of the release asset
	// Base replaces the public releases address in an acceptance run against a local server; a delivery never sets it.
	Base string
}

func (r windowsRelease) releases() string {
	if r.Base != "" {
		return r.Base
	}
	return releasesURL
}
func (r windowsRelease) releaseURL() string { return r.releases() + "/tag/" + r.Tag }
func (r windowsRelease) downloadURL() string {
	return r.releases() + "/download/" + r.Tag + "/" + r.Installer
}

// installerNameFor is the only installer a release of this version may publish to the feed. An installer built without a certificate is named
// "-unsigned" and is refused here: the feed is for builds a certificate signed. To let an unsigned one through, which the owner decides,
// widen this pattern to `-x64(-unsigned)?` (ADR 0015 and docs/windows-signing.md say where); the app then also has to be built without -UpdateSigner.
func installerNameFor(version string) *regexp.Regexp {
	return regexp.MustCompile("^Agent-Queue-Setup-" + regexp.QuoteMeta(version) + `-x64\.exe$`)
}

// renderWindowsAppcast renders the one-item feed for the installer, with the enclosure's signature already made.
func renderWindowsAppcast(r windowsRelease, length int64, signature string) string {
	return fmt.Sprintf(`<?xml version="1.0" encoding="utf-8"?>
<rss version="2.0" xmlns:sparkle="`+sparkleNamespace+`">
  <channel>
    <title>Agent Queue</title>
    <link>%[1]s</link>
    <description>Agent Queue updates for Windows</description>
    <language>en</language>
    <item>
      <title>Version %[2]s (%[3]d)</title>
      <link>%[4]s</link>
      <sparkle:version>%[3]d</sparkle:version>
      <sparkle:shortVersionString>%[2]s</sparkle:shortVersionString>
      <sparkle:releaseNotesLink>%[4]s</sparkle:releaseNotesLink>
      <description>%[5]s</description>
      <enclosure url="%[6]s" length="%[7]d" type="application/octet-stream" sparkle:os="windows" sparkle:edSignature="%[8]s"/>
    </item>
  </channel>
</rss>
`, r.releases(), html.EscapeString(r.Version), r.Build, html.EscapeString(r.releaseURL()),
		html.EscapeString(fmt.Sprintf(windowsDescription, r.Version, r.Build)), html.EscapeString(r.downloadURL()), length, signature)
}

// parseWindowsPrivateKey reads the secret: one base64 line holding the 32-byte Ed25519 seed (Sparkle's own key format).
func parseWindowsPrivateKey(text string) (ed25519.PrivateKey, error) {
	text = strings.TrimSpace(text)
	seed, err := base64.StdEncoding.DecodeString(text)
	if err != nil || strings.ContainsAny(text, "\r\n") || len(seed) != ed25519.SeedSize {
		return nil, errors.New(windowsKeyVariable + " must hold one base64 line with a 32-byte Ed25519 seed. " + docsPointer)
	}
	return ed25519.NewKeyFromSeed(seed), nil
}

// signWindows signs bytes with the Windows key, as the base64 text the feed and its signature file carry.
func signWindows(key ed25519.PrivateKey, body []byte) string {
	return base64.StdEncoding.EncodeToString(ed25519.Sign(key, body))
}

// windowsFeedItem is the one item of a Windows feed, read the way the app reads it.
type windowsFeedItem struct {
	Link      string `xml:"link"`
	Version   string `xml:"http://www.andymatuschak.org/xml-namespaces/sparkle version"`
	Short     string `xml:"http://www.andymatuschak.org/xml-namespaces/sparkle shortVersionString"`
	Notes     string `xml:"http://www.andymatuschak.org/xml-namespaces/sparkle releaseNotesLink"`
	Enclosure struct {
		URL       string `xml:"url,attr"`
		Length    string `xml:"length,attr"`
		Type      string `xml:"type,attr"`
		OS        string `xml:"http://www.andymatuschak.org/xml-namespaces/sparkle os,attr"`
		Signature string `xml:"http://www.andymatuschak.org/xml-namespaces/sparkle edSignature,attr"`
	} `xml:"enclosure"`
}

func parseWindowsFeed(feed []byte) (windowsFeedItem, error) {
	if len(feed) > appcastLimit || !utf8.Valid(feed) || bytes.HasPrefix(feed, []byte("\xef\xbb\xbf")) || bytes.Contains(feed, []byte("<!DOCTYPE")) {
		return windowsFeedItem{}, errors.New("The Windows feed is oversize, not plain UTF-8, or declares a document type")
	}
	var parsed struct {
		Items []windowsFeedItem `xml:"channel>item"`
	}
	decoder := xml.NewDecoder(bytes.NewReader(feed))
	if err := decoder.Decode(&parsed); err != nil || len(parsed.Items) != 1 {
		return windowsFeedItem{}, errors.New("The Windows feed must be well-formed and contain exactly one item")
	}
	for {
		token, err := decoder.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if text, ok := token.(xml.CharData); err != nil || !ok || len(bytes.TrimSpace(text)) != 0 {
			return windowsFeedItem{}, errors.New("The Windows feed has content after its root")
		}
	}
	return parsed.Items[0], nil
}

// verifyWindowsDetached proves the detached signature covers these exact feed bytes and that the feed is well formed, and returns its one item.
func verifyWindowsDetached(key ed25519.PublicKey, feed []byte, detached string) (windowsFeedItem, error) {
	signature, err := base64.StdEncoding.Strict().DecodeString(strings.TrimSuffix(detached, "\n"))
	if err != nil || !windowsSignaturePattern.MatchString(strings.TrimSuffix(detached, "\n")) || !ed25519.Verify(key, feed, signature) {
		return windowsFeedItem{}, errors.New("The Windows feed signature does not verify against the Windows public key; " + windowsKeyVariable + " may not match it. " + docsPointer)
	}
	return parseWindowsFeed(feed)
}

// verifyWindowsFeed proves the app, which trusts only the Windows public key, accepts this feed and installer: the detached
// signature covers the exact feed bytes, the enclosure signature covers the exact installer, the length is the installer's,
// and the item says what the release is.
func verifyWindowsFeed(key ed25519.PublicKey, feed []byte, detached string, installer []byte, want windowsRelease) error {
	if len(key) != ed25519.PublicKeySize {
		return errors.New("The Windows public key is not loaded")
	}
	item, err := verifyWindowsDetached(key, feed, detached)
	if err != nil {
		return err
	}
	enclosure := item.Enclosure
	archiveSignature, err := base64.StdEncoding.Strict().DecodeString(enclosure.Signature)
	if err != nil || !windowsSignaturePattern.MatchString(enclosure.Signature) || !ed25519.Verify(key, installer, archiveSignature) {
		return errors.New("The Windows installer signature does not verify against the Windows public key; " + windowsKeyVariable + " may not match it. " + docsPointer)
	}
	if enclosure.Length != strconv.Itoa(len(installer)) || item.Version != strconv.Itoa(want.Build) || item.Short != want.Version ||
		item.Link != want.releaseURL() || item.Notes != want.releaseURL() || enclosure.URL != want.downloadURL() ||
		enclosure.OS != "windows" || enclosure.Type != "application/octet-stream" {
		return errors.New("The signed Windows feed does not describe the produced release")
	}
	return nil
}

// windowsDelivery is the optional Windows half of a delivery. Without it nothing Windows is written or signed.
type windowsDelivery struct {
	installer string // the installer to publish, a file of this run
	sha256    string // the hash the windows job recorded for the installer it built, which is the only one that may be signed
	public    ed25519.PublicKey
	private   ed25519.PrivateKey
	// carry keeps the Windows feed that is live (checked with the public key) in a site this run assembles for the Mac, so a Mac delivery never removes it.
	// It signs nothing, reads no secret and needs no installer.
	carry bool
}

// matches requires these bytes to be the installer the windows job of this run built, by the hash that job passed on.
func (w *windowsDelivery) matches(installer []byte) error {
	sum := sha256.Sum256(installer)
	if w.sha256 == "" || hex.EncodeToString(sum[:]) != w.sha256 {
		return errors.New("The Windows installer is not the one this run's windows job built (its SHA-256 differs from the job's); nothing is signed. " + docsPointer)
	}
	return nil
}

// windowsFiles reads and checks the installer, signs it and the feed, verifies both with the public key the app ships, and
// returns the two files to deploy. The installer must already be an asset of the public release, so the feed never names a
// download that does not exist.
func (w *windowsDelivery) files(data manifest, assets func(string) int) (map[string][]byte, windowsRelease, []byte, error) {
	name := filepath.Base(w.installer)
	if !installerNameFor(data.Version).MatchString(name) {
		return nil, windowsRelease{}, nil, errors.New("The Windows installer " + name + " is not named for release " + data.Version)
	}
	if assets(name) != 1 {
		return nil, windowsRelease{}, nil, errors.New("The public release does not contain exactly one " + name + "; attach the installer to the release before delivering its feed")
	}
	installer, err := boundedFile(w.installer, windowsInstallerLimit)
	if err != nil || len(installer) == 0 {
		return nil, windowsRelease{}, nil, errors.New("The Windows installer is missing, empty or over its size limit")
	}
	if err := w.matches(installer); err != nil {
		return nil, windowsRelease{}, nil, err
	}
	release := windowsRelease{Version: data.Version, Build: data.Build, Tag: data.Tag, Installer: name}
	feed := []byte(renderWindowsAppcast(release, int64(len(installer)), signWindows(w.private, installer)))
	detached := signWindows(w.private, feed)
	if err := verifyWindowsFeed(w.public, feed, detached, installer, release); err != nil {
		return nil, windowsRelease{}, nil, err
	}
	return map[string][]byte{windowsAppcastName: feed, windowsSignatureName: []byte(detached)}, release, installer, nil
}

// loadWindowsDelivery reads the secret from the environment (and removes it, so no child inherits it) and the public key file.
// With no installer there is nothing to publish: an installer without the secret is an error, because someone asked for a
// feed that cannot be signed.
func loadWindowsDelivery(installer, installerSHA256, publicKeyPath string, getenv func(string) string, unset func(string)) (*windowsDelivery, error) {
	secret := strings.TrimSpace(getenv(windowsKeyVariable))
	unset(windowsKeyVariable)
	if installer == "" {
		return nil, nil
	}
	if secret == "" {
		return nil, errors.New(windowsKeyVariable + " is required to deliver the Windows feed. " + docsPointer)
	}
	if !sha256Pattern.MatchString(installerSHA256) {
		return nil, errors.New("--windows-sha256 must be the lower-case SHA-256 the windows job recorded for the installer; without it nothing is signed. " + docsPointer)
	}
	private, err := parseWindowsPrivateKey(secret)
	if err != nil {
		return nil, err
	}
	body, err := boundedFile(publicKeyPath, 256)
	if err != nil {
		return nil, errors.New("The Windows public key file " + publicKeyPath + " is missing or unreadable. " + docsPointer)
	}
	text := strings.TrimSpace(string(body))
	public, err := base64.StdEncoding.DecodeString(text)
	if err != nil || strings.ContainsAny(text, "\r\n") || len(public) != ed25519.PublicKeySize {
		return nil, errors.New("The Windows public key file " + publicKeyPath + " must hold one base64 line with a 32-byte Ed25519 key. " + docsPointer)
	}
	if !bytes.Equal(private.Public().(ed25519.PublicKey), public) {
		return nil, errors.New(windowsKeyVariable + " does not match the Windows public key file. " + docsPointer)
	}
	if _, err := os.Stat(installer); err != nil {
		return nil, errors.New("The Windows installer " + installer + " does not exist")
	}
	return &windowsDelivery{installer: installer, sha256: installerSHA256, public: ed25519.PublicKey(public), private: private}, nil
}

// windowsFiles is the Windows half of prepare: nothing when no installer was given, else the two files to deploy. A carrying delivery (a Mac-only run that
// must not remove the Windows feed) returns the live two, checked, or nothing.
func (d *delivery) windowsFiles(data manifest) (map[string][]byte, error) {
	if d.windows == nil {
		return nil, nil
	}
	if d.windows.carry {
		return d.carriedWindows(), nil
	}
	public, err := d.releaseByTag(data.Tag)
	if err != nil {
		return nil, err
	}
	files, _, _, err := d.windows.files(data, public.count)
	return files, err
}

// carriedWindows reads the live Windows feed and its signature and keeps them when the app's key accepts them. Whatever is wrong with them, the Mac's delivery goes on
// without them and says so: a Windows feed that cannot be read never holds up the Mac, and the Windows delivery writes it again.
func (d *delivery) carriedWindows() map[string][]byte {
	feed, err := d.fetch(siteURL + "/" + windowsAppcastName)
	if errors.Is(err, errNotFound) {
		fmt.Fprintln(d.output, "Windows feed: none is live, so none is carried.")
		return nil
	}
	var signature []byte
	if err == nil {
		signature, err = d.fetch(siteURL + "/" + windowsSignatureName)
	}
	if err == nil {
		_, err = verifyWindowsDetached(d.windows.public, feed, string(signature))
	}
	if err != nil {
		fmt.Fprintf(d.output, "Windows feed: the live one is not carried (%v); the next Windows delivery writes it again.\n", err)
		return nil
	}
	fmt.Fprintln(d.output, "Windows feed: the live one is carried over unchanged.")
	return map[string][]byte{windowsAppcastName: feed, windowsSignatureName: signature}
}

// windowsRead is what verify-live checks on the deployed site: the two files this run assembled, and the installer they sign.
type windowsRead struct {
	feed, signature, installer []byte
	release                    windowsRelease
}

// windowsDeployed reads the assembled Windows files back from the output directory and proves the app's key accepts them.
// A site without them needs no Windows check; a site with them and no installer or key to check them against is an error.
func (d *delivery) windowsDeployed(outDir string, expected latest) (*windowsRead, error) {
	feed, feedErr := boundedFile(filepath.Join(outDir, windowsAppcastName), appcastLimit)
	if errors.Is(feedErr, os.ErrNotExist) {
		return nil, nil
	}
	if feedErr != nil {
		return nil, feedErr
	}
	if d.windows == nil {
		return nil, errors.New("The deployed site carries a Windows feed, but no Windows installer and public key were given to check it. " + docsPointer)
	}
	signature, err := boundedFile(filepath.Join(outDir, windowsSignatureName), 256)
	if err != nil {
		return nil, err
	}
	if d.windows.carry {
		// A carried feed is the live one, checked for its signature; the installer it names belongs to an earlier build and is not here.
		if _, err := verifyWindowsDetached(d.windows.public, feed, string(signature)); err != nil {
			return nil, err
		}
		return &windowsRead{feed: feed, signature: signature}, nil
	}
	installer, err := boundedFile(d.windows.installer, windowsInstallerLimit)
	if err != nil {
		return nil, err
	}
	if err := d.windows.matches(installer); err != nil {
		return nil, err
	}
	release := windowsRelease{Version: expected.Version, Build: expected.Build, Tag: expected.Tag, Installer: filepath.Base(d.windows.installer)}
	if err := verifyWindowsFeed(d.windows.public, feed, string(signature), installer, release); err != nil {
		return nil, err
	}
	return &windowsRead{feed, signature, installer, release}, nil
}

// checkLiveWindows reads the deployed Windows files back and requires them to be the assembled bytes, which verify.
func (d *delivery) checkLiveWindows(want *windowsRead) error {
	if want == nil {
		return nil
	}
	feed, err := d.fetch(siteURL + "/" + windowsAppcastName)
	if err != nil {
		return err
	}
	signature, err := d.fetch(siteURL + "/" + windowsSignatureName)
	if err != nil {
		return err
	}
	if !bytes.Equal(feed, want.feed) || !bytes.Equal(signature, want.signature) {
		return errors.New("The live Windows feed differs from the deployed one")
	}
	if d.windows.carry {
		_, err := verifyWindowsDetached(d.windows.public, feed, string(signature))
		return err
	}
	return verifyWindowsFeed(d.windows.public, feed, string(signature), want.installer, want.release)
}

// loadWindowsVerifier is the public half of loadWindowsDelivery, for the read-back: no secret is read. With carry it is the verifier of a Mac-only run.
func loadWindowsVerifier(installer, installerSHA256, publicKeyPath string, carry bool) (*windowsDelivery, error) {
	if installer == "" && !carry {
		return nil, nil
	}
	if !carry && !sha256Pattern.MatchString(installerSHA256) {
		return nil, errors.New("--windows-sha256 must be the lower-case SHA-256 the windows job recorded for the installer. " + docsPointer)
	}
	key, err := loadPublicKey(publicKeyPath)
	if err != nil {
		return nil, errors.New(strings.ReplaceAll(err.Error(), "Sparkle", "Windows update"))
	}
	return &windowsDelivery{installer: installer, sha256: installerSHA256, public: key, carry: carry}, nil
}
