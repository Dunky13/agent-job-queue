package pages

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The Windows tests use throwaway keys made here; nothing in them is a real key.
func windowsTestKeys(t testing.TB) (ed25519.PublicKey, ed25519.PrivateKey) {
	t.Helper()
	public, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	return public, private
}

func windowsTestRelease() windowsRelease {
	data := fixtureManifest(2)
	return windowsRelease{Version: data.Version, Build: data.Build, Tag: data.Tag, Installer: "Agent-Queue-Setup-" + data.Version + "-x64.exe"}
}

func TestWindowsFeedMatchesGolden(t *testing.T) {
	got := renderWindowsAppcast(windowsTestRelease(), 1234, testSignature)
	golden, err := os.ReadFile("testdata/appcast-windows.golden.xml")
	if err != nil {
		t.Fatal(err)
	}
	if got != string(golden) {
		t.Fatalf("the Windows feed differs from the golden file:\n%s", got)
	}
	item, err := parseWindowsFeed([]byte(got))
	if err != nil || item.Enclosure.OS != "windows" || item.Version != "2" {
		t.Fatal("the golden feed does not parse the way the app reads it", item, err)
	}
}

func TestWindowsFeedIsSignedAndVerifiedWithTheAppsKey(t *testing.T) {
	public, private := windowsTestKeys(t)
	installer := []byte("installer bytes of build 2")
	release := windowsTestRelease()
	delivery := &windowsDelivery{installer: filepath.Join(t.TempDir(), release.Installer), sha256: sumHex(installer), public: public, private: private}
	if err := os.WriteFile(delivery.installer, installer, 0o600); err != nil {
		t.Fatal(err)
	}
	files, got, read, err := delivery.files(fixtureManifest(2), func(name string) int {
		if name == release.Installer {
			return 1
		}
		return 0
	})
	if err != nil || got != release || !bytes.Equal(read, installer) {
		t.Fatal(err, got)
	}
	feed, detached := files[windowsAppcastName], string(files[windowsSignatureName])
	if !windowsSignaturePattern.MatchString(detached) || len(files) != 2 {
		t.Fatalf("the detached signature is %q", detached)
	}
	if err := verifyWindowsFeed(public, feed, detached, installer, release); err != nil {
		t.Fatal(err)
	}
	// One trailing newline is read the way NetSparkle reads a signature file.
	if err := verifyWindowsFeed(public, feed, detached+"\n", installer, release); err != nil {
		t.Fatal(err)
	}
	other, _ := windowsTestKeys(t)
	flipped := []byte(detached)
	flipped[3] ^= 1
	cases := map[string]func() error{
		"another key": func() error { return verifyWindowsFeed(other, feed, detached, installer, release) },
		"no key":      func() error { return verifyWindowsFeed(nil, feed, detached, installer, release) },
		"a tampered feed": func() error {
			return verifyWindowsFeed(public, bytes.Replace(feed, []byte("Windows"), []byte("Mac"), 1), detached, installer, release)
		},
		"a tampered signature":     func() error { return verifyWindowsFeed(public, feed, string(flipped), installer, release) },
		"a signature of the Mac's": func() error { return verifyWindowsFeed(public, feed, strings.Repeat("A", 86)+"==", installer, release) },
		"no signature":             func() error { return verifyWindowsFeed(public, feed, "", installer, release) },
		"a tampered installer": func() error {
			return verifyWindowsFeed(public, feed, detached, append([]byte("x"), installer...), release)
		},
		"a truncated installer": func() error { return verifyWindowsFeed(public, feed, detached, installer[:len(installer)-1], release) },
		"another release": func() error {
			moved := release
			moved.Build = 3
			return verifyWindowsFeed(public, feed, detached, installer, moved)
		},
	}
	for name, run := range cases {
		if run() == nil {
			t.Errorf("accepted %s", name)
		}
	}
	// A feed the right key signed that names another file, another system or two items is still refused.
	resign := func(body string) error {
		return verifyWindowsFeed(public, []byte(body), signWindows(private, []byte(body)), installer, release)
	}
	valid := string(feed)
	for name, body := range map[string]string{
		"another url":   strings.Replace(valid, "/download/", "/download/x/", 1),
		"a mac item":    strings.Replace(valid, `sparkle:os="windows"`, `sparkle:os="macos"`, 1),
		"a doctype":     strings.Replace(valid, "<rss", "<!DOCTYPE rss><rss", 1),
		"a second item": strings.Replace(valid, "</channel>", "<item></item></channel>", 1),
		"another build": strings.Replace(valid, "<sparkle:version>2<", "<sparkle:version>02<", 1),
		"a length lie":  strings.Replace(valid, `length="`, `length="9`, 1),
	} {
		if resign(body) == nil {
			t.Errorf("accepted a signed feed with %s", name)
		}
	}
	if err := resign(valid); err != nil {
		t.Fatal(err)
	}
}

func TestWindowsDeliveryRefusesAnInstallerThatIsNotTheReleases(t *testing.T) {
	public, private := windowsTestKeys(t)
	directory := t.TempDir()
	write := func(name string) *windowsDelivery {
		path := filepath.Join(directory, name)
		if err := os.WriteFile(path, []byte("installer"), 0o600); err != nil {
			t.Fatal(err)
		}
		return &windowsDelivery{installer: path, sha256: sumHex([]byte("installer")), public: public, private: private}
	}
	always := func(string) int { return 1 }
	if _, _, _, err := write("Agent-Queue-Setup-0.1.0-x64.exe").files(fixtureManifest(2), always); err != nil {
		t.Errorf("refused the release's installer: %v", err)
	}
	// An installer built without a certificate is named so and is not published to the feed (installerNameFor says where that is decided).
	for _, name := range []string{"Agent-Queue-Setup-0.1.0-x64-unsigned.exe", "Agent-Queue-Setup-0.2.0-x64.exe", "Setup.exe", "Agent-Queue-Setup-0.1.0-x64.exe.exe", "Agent-Queue-Setup-0.1.0-arm64.exe"} {
		if _, _, _, err := write(name).files(fixtureManifest(2), always); err == nil {
			t.Errorf("accepted the name %s", name)
		}
	}
	if _, _, _, err := write("Agent-Queue-Setup-0.1.0-x64.exe").files(fixtureManifest(2), func(string) int { return 0 }); err == nil {
		t.Error("published a feed for an installer the release does not carry")
	}
	if _, _, _, err := write("Agent-Queue-Setup-0.1.0-x64.exe").files(fixtureManifest(2), func(string) int { return 2 }); err == nil {
		t.Error("accepted a duplicated release asset")
	}
	empty := write("Agent-Queue-Setup-0.1.0-x64.exe")
	if err := os.WriteFile(empty.installer, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := empty.files(fixtureManifest(2), always); err == nil {
		t.Error("signed an empty installer")
	}
}

func TestTheWindowsKeyComesFromTheEnvironmentAndNothingIsWrittenWithoutIt(t *testing.T) {
	public, private := windowsTestKeys(t)
	directory := t.TempDir()
	keyFile := filepath.Join(directory, "key.txt")
	installer := filepath.Join(directory, "Agent-Queue-Setup-0.1.0-x64.exe")
	for path, body := range map[string]string{keyFile: base64.StdEncoding.EncodeToString(public) + "\n", installer: "installer"} {
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	seed := base64.StdEncoding.EncodeToString(private.Seed())
	load := func(secret, installer string) (*windowsDelivery, error, bool) {
		unset := false
		got, err := loadWindowsDelivery(installer, sumHex([]byte("installer")), keyFile, func(name string) string {
			if name != windowsKeyVariable {
				t.Fatalf("read the variable %s", name)
			}
			return secret
		}, func(name string) { unset = unset || name == windowsKeyVariable })
		return got, err, unset
	}
	// Switched off: no installer, so nothing is signed, whatever the environment holds, and the secret is removed all the same.
	if got, err, unset := load(seed, ""); got != nil || err != nil || !unset {
		t.Fatal("no installer must publish nothing", got, err, unset)
	}
	if got, err, _ := load("", ""); got != nil || err != nil {
		t.Fatal("no installer and no secret is the switched-off state, not an error", got, err)
	}
	// Asked for a feed without a secret: refused, not skipped.
	if _, err, _ := load("", installer); err == nil || !strings.Contains(err.Error(), windowsKeyVariable) {
		t.Fatal("a feed without the secret must fail visibly", err)
	}
	got, err, unset := load(seed+"\n", installer)
	if err != nil || got == nil || !unset || !bytes.Equal(got.public, public) {
		t.Fatal(err, got, unset)
	}
	other, _ := windowsTestKeys(t)
	if _, err, _ := load(base64.StdEncoding.EncodeToString(otherSeed(t)), installer); err == nil || !strings.Contains(err.Error(), "does not match") {
		t.Fatal("a secret that is not the public file's key must be refused", err, other)
	}
	for _, bad := range []string{"not base64!", base64.StdEncoding.EncodeToString([]byte("short")), seed + "\n" + seed} {
		if _, err, _ := load(bad, installer); err == nil {
			t.Errorf("accepted the secret %q", bad)
		}
	}
	// The error never repeats the secret.
	if _, err, _ := load("A"+seed, installer); err != nil && strings.Contains(err.Error(), seed) {
		t.Fatal("the error names the secret")
	}
}

func otherSeed(t testing.TB) []byte {
	_, private := windowsTestKeys(t)
	return private.Seed()
}

// windowsFixture is the delivery fixture with a Windows installer attached to the build-2 release.
func windowsFixture(t *testing.T, signed bool) (*fixture, ed25519.PublicKey) {
	t.Helper()
	x := newFixture(t)
	public, private := windowsTestKeys(t)
	name := "Agent-Queue-Setup-0.1.0-x64.exe"
	if !signed {
		name = "Agent-Queue-Setup-0.1.0-x64-unsigned.exe" // refused by the feed; the fixture exists to show it
	}
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte("installer of build 2"), 0o600); err != nil {
		t.Fatal(err)
	}
	x.d.windows = &windowsDelivery{installer: path, sha256: sumHex([]byte("installer of build 2")), public: public, private: private}
	tag := fixtureManifest(2).Tag
	x.source[tag]["assets"] = append(x.source[tag]["assets"].([]any), map[string]any{"name": name})
	return x, public
}

func TestPrepareAddsTheWindowsFeedOnlyWhenAnInstallerIsGiven(t *testing.T) {
	for _, signed := range []bool{true} {
		x, public := windowsFixture(t, signed)
		if err := x.prepareLatest(); err != nil {
			t.Fatal(err)
		}
		feed, _ := os.ReadFile(filepath.Join(x.outDir, windowsAppcastName))
		detached, _ := os.ReadFile(filepath.Join(x.outDir, windowsSignatureName))
		installer, _ := os.ReadFile(x.d.windows.installer)
		if err := verifyWindowsFeed(public, feed, string(detached), installer, windowsRelease{Version: "0.1.0", Build: 2, Tag: fixtureManifest(2).Tag, Installer: filepath.Base(x.d.windows.installer)}); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(filepath.Join(x.outDir, appcastName)); err != nil {
			t.Fatal("the Mac's feed is still assembled", err)
		}
		if !strings.Contains(x.output.String(), "Windows feed: published") {
			t.Fatal(x.output.String())
		}
	}
	// Switched off: no Windows file, and the summary says so.
	x := newFixture(t)
	if err := x.prepareLatest(); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{windowsAppcastName, windowsSignatureName} {
		if _, err := os.Stat(filepath.Join(x.outDir, name)); err == nil {
			t.Fatalf("%s was written without an installer", name)
		}
	}
	if !strings.Contains(x.output.String(), "Windows feed: not written by this run") {
		t.Fatal(x.output.String())
	}
	// An installer the release does not carry stops the delivery.
	x, _ = windowsFixture(t, true)
	x.source[fixtureManifest(2).Tag]["assets"] = fixtureRelease(fixtureManifest(2))["assets"]
	if err := x.prepareLatest(); err == nil || x.deployed() == "deploy=true" {
		t.Fatal("delivered a feed for an installer the release does not carry", err)
	}
}

func TestAnIdenticalWindowsFeedIsCurrentAndAMissingOneIsNot(t *testing.T) {
	x, _ := windowsFixture(t, true)
	if err := x.prepareLatest(); err != nil {
		t.Fatal(err)
	}
	site := fixtureSite(t, 2)
	for _, name := range []string{windowsAppcastName, windowsSignatureName} {
		body, _ := os.ReadFile(filepath.Join(x.outDir, name))
		site[name] = body
	}
	x.site = site
	x.outDir = filepath.Join(t.TempDir(), "again")
	if err := x.prepareLatest(); err != nil || x.deployed() != "deploy=true\ndeploy=false" && !strings.HasSuffix(x.deployed(), "deploy=false") {
		t.Fatal("an identical live site is already current", err, x.deployed())
	}
	delete(site, windowsSignatureName)
	x.outDir = filepath.Join(t.TempDir(), "third")
	if err := x.prepareLatest(); err != nil || !strings.HasSuffix(x.deployed(), "deploy=true") {
		t.Fatal("a live site missing the Windows signature must be delivered again", err, x.deployed())
	}
}

func TestVerifyLiveReadsTheWindowsFeedBackToo(t *testing.T) {
	x, public := windowsFixture(t, true)
	if err := x.prepareLatest(); err != nil {
		t.Fatal(err)
	}
	site := fixtureSite(t, 2)
	for _, name := range []string{windowsAppcastName, windowsSignatureName} {
		body, _ := os.ReadFile(filepath.Join(x.outDir, name))
		site[name] = body
	}
	x.site = site
	if err := x.d.verifyLive(x.outDir, x.artifact(2)); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(){
		"a feed that differs":         func() { x.site[windowsAppcastName] = append(append([]byte{}, x.site[windowsAppcastName]...), ' ') },
		"a signature that differs":    func() { x.site[windowsSignatureName] = []byte(strings.Repeat("A", 86) + "==") },
		"a missing Windows feed":      func() { delete(x.site, windowsAppcastName) },
		"a missing Windows signature": func() { delete(x.site, windowsSignatureName) },
	} {
		saved := map[string][]byte{}
		for k, v := range site {
			saved[k] = v
		}
		x.site = saved
		change()
		if err := x.d.verifyLive(x.outDir, x.artifact(2)); err == nil {
			t.Errorf("read back %s", name)
		}
	}
	// A deployed site with a Windows feed and nothing to check it against is an error, not a skip.
	x.site = site
	x.d.windows = nil
	if err := x.d.verifyLive(x.outDir, x.artifact(2)); err == nil {
		t.Error("verified a Windows feed with no key or installer")
	}
	x.d.windows = &windowsDelivery{installer: "x", public: public}
}

func sumHex(body []byte) string {
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])
}

func TestAnInstallerThatIsNotTheOneTheWindowsJobBuiltIsNeverSigned(t *testing.T) {
	// A hash that is not the installer's, or none, stops the delivery before anything is signed or written.
	for name, hash := range map[string]string{"another build's bytes": sumHex([]byte("another installer")), "no hash": "", "a hash in capitals": strings.ToUpper(sumHex([]byte("installer of build 2")))} {
		x, _ := windowsFixture(t, true)
		x.d.windows.sha256 = hash
		if err := x.prepareLatest(); err == nil || !strings.Contains(err.Error(), "windows job") || x.deployed() == "deploy=true" {
			t.Errorf("signed %s: %v", name, err)
		}
		if _, err := os.Stat(filepath.Join(x.outDir, windowsAppcastName)); err == nil {
			t.Errorf("wrote a Windows feed for %s", name)
		}
	}
	// The same hash is required again for the published asset when the live site is read back.
	x, _ := windowsFixture(t, true)
	if err := x.prepareLatest(); err != nil {
		t.Fatal(err)
	}
	site := fixtureSite(t, 2)
	for _, name := range []string{windowsAppcastName, windowsSignatureName} {
		body, _ := os.ReadFile(filepath.Join(x.outDir, name))
		site[name] = body
	}
	x.site = site
	x.d.windows.sha256 = sumHex([]byte("another installer"))
	if err := x.d.verifyLive(x.outDir, x.artifact(2)); err == nil || !strings.Contains(err.Error(), "windows job") {
		t.Fatal("read back a feed whose installer is not the job's", err)
	}
	// And the tool refuses to start a signing run with no hash at all.
	if _, err := loadWindowsDelivery("x", "", "y", func(string) string { return "" }, func(string) {}); err == nil {
		t.Fatal("loaded a delivery without the windows job's hash")
	}
}

func TestAMacOnlyRunCarriesTheLiveWindowsFeedAndNeverHoldsTheMacUp(t *testing.T) {
	x, public := windowsFixture(t, true)
	if err := x.prepareLatest(); err != nil {
		t.Fatal(err)
	}
	live := map[string][]byte{}
	for _, name := range []string{windowsAppcastName, windowsSignatureName} {
		live[name], _ = os.ReadFile(filepath.Join(x.outDir, name))
	}
	// A Mac-only run: no installer, no secret, the public key and --windows-keep-live.
	mac := func(site map[string][]byte) *fixture {
		y := newFixture(t)
		y.d.windows = &windowsDelivery{public: public, carry: true}
		y.site = map[string][]byte{}
		for name, body := range site {
			y.site[name] = body
		}
		return y
	}
	y := mac(live)
	if err := y.prepareLatest(); err != nil {
		t.Fatal(err)
	}
	for name, want := range live {
		got, err := os.ReadFile(filepath.Join(y.outDir, name))
		if err != nil || !bytes.Equal(got, want) {
			t.Fatalf("%s was not carried unchanged: %v", name, err)
		}
	}
	if !strings.Contains(y.output.String(), "carried over unchanged") {
		t.Fatal(y.output.String())
	}
	// What the deployed site then reads back is the same bytes, checked with the public key and with no installer.
	y.site = fixtureSite(t, 2)
	for name, body := range live {
		y.site[name] = body
	}
	if err := y.d.verifyLive(y.outDir, y.artifact(2)); err != nil {
		t.Fatal(err)
	}
	// None live, or one that does not verify (a damaged file, another key), is left out with a sentence, and the Mac's delivery still succeeds.
	other, _ := windowsTestKeys(t)
	for name, site := range map[string]map[string][]byte{
		"none live":           {},
		"a damaged signature": {windowsAppcastName: live[windowsAppcastName], windowsSignatureName: []byte(strings.Repeat("A", 86) + "==")},
		"a signature missing": {windowsAppcastName: live[windowsAppcastName]},
		"another public key":  live,
	} {
		z := mac(site)
		if name == "another public key" {
			z.d.windows.public = other
		}
		if err := z.prepareLatest(); err != nil || z.deployed() != "deploy=true" {
			t.Fatalf("%s held up the Mac: %v %s", name, err, z.deployed())
		}
		if _, err := os.Stat(filepath.Join(z.outDir, windowsAppcastName)); err == nil {
			t.Errorf("carried %s", name)
		}
	}
	// A Windows-signing run and a carrying run are not the same run.
	if err := Run([]string{"prepare", "--windows-keep-live", "--windows-installer", "x"}, io.Discard); err == nil || !strings.Contains(err.Error(), "exclude each other") {
		t.Fatal("accepted both, or refused for another reason", err)
	}
}
