package backend

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

var updateTestPublic, updateTestPrivate = func() (ed25519.PublicKey, ed25519.PrivateKey) {
	public, private, err := ed25519.GenerateKey(bytes.NewReader(bytes.Repeat([]byte{7}, 32)))
	if err != nil {
		panic(err)
	}
	return public, private
}()

// updateTestFeed is the appcast the Pages job renders (its golden file, `internal/pages/testdata`), signed as Sparkle signs:
// the comment's length is the byte count it signs.
func updateTestFeed(t *testing.T, edit func(string) string) []byte {
	t.Helper()
	raw, err := os.ReadFile("../pages/testdata/appcast.golden.xml")
	if err != nil {
		t.Fatal(err)
	}
	feed := string(raw)
	if edit != nil {
		feed = edit(feed)
	}
	signature := base64.StdEncoding.EncodeToString(ed25519.Sign(updateTestPrivate, []byte(feed)))
	return []byte(fmt.Sprintf("%s<!-- sparkle-signatures:\nedSignature: %s\nlength: %d\n-->\n", feed, signature, len(feed)))
}

func useUpdateTestKey(t *testing.T) {
	t.Helper()
	old := updateFeedKey
	updateFeedKey = base64.StdEncoding.EncodeToString(updateTestPublic)
	t.Cleanup(func() { updateFeedKey = old })
}

// The key the check trusts is the key the Mac's app is built with, and the address is the Mac's feed.
func TestUpdatePublicKeyIsTheMacs(t *testing.T) {
	raw, err := os.ReadFile("../../packaging/sparkle/public-ed-key.txt")
	if err != nil || strings.TrimSpace(string(raw)) != UpdatePublicKey {
		t.Fatalf("key = %q, %v", raw, err)
	}
	script, err := os.ReadFile("../../scripts/build-app.sh")
	if err != nil || !strings.Contains(string(script), "<key>SUFeedURL</key><string>"+UpdateFeedURL+"</string>") {
		t.Fatalf("the Mac's SUFeedURL is not %s (%v)", UpdateFeedURL, err)
	}
}

// Only a feed the Mac's key signed is believed; every other shape is an error and no state.
func TestUpdateFeedIsTrustedOnlyWhenSigned(t *testing.T) {
	feed, err := ValidateUpdateFeed(updateTestPublic, updateTestFeed(t, nil))
	if err != nil || feed.Build != 7 || feed.Version != "0.1.0" || feed.ReleaseURL != "https://github.com/Dunky13/agent-job-queue/releases/tag/build-7-7777777" {
		t.Fatalf("signed golden = %+v, %v", feed, err)
	}
	good := string(updateTestFeed(t, nil))
	other, _, _ := ed25519.GenerateKey(bytes.NewReader(bytes.Repeat([]byte{9}, 32)))
	for name, c := range map[string]struct {
		key  ed25519.PublicKey
		body []byte
	}{
		"another key":        {other, []byte(good)},
		"no key":             {nil, []byte(good)},
		"unsigned":           {updateTestPublic, []byte(strings.SplitN(good, "<!-- sparkle", 2)[0])},
		"tampered build":     {updateTestPublic, []byte(strings.Replace(good, "<sparkle:version>7<", "<sparkle:version>9<", 1))},
		"tampered link":      {updateTestPublic, []byte(strings.Replace(good, "build-7-7777777", "build-7-8888888", 1))},
		"wrong length":       {updateTestPublic, []byte(strings.Replace(good, "length: ", "length: 1", 1))},
		"oversize":           {updateTestPublic, append(bytes.Repeat([]byte(" "), updateFeedLimit), good...)},
		"trailing after sig": {updateTestPublic, []byte(good + "<x/>")},
	} {
		if _, err := ValidateUpdateFeed(c.key, c.body); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	// Signed, but not an item this check can use.
	for name, edit := range map[string]func(string) string{
		"two items": func(f string) string {
			return strings.Replace(f, "</channel>", "<item>"+strings.SplitN(strings.SplitN(f, "<item>", 2)[1], "</item>", 2)[0]+"</item></channel>", 1)
		},
		"no item":         func(f string) string { return strings.SplitN(f, "<item>", 2)[0] + "</channel></rss>\n" },
		"build zero":      func(f string) string { return strings.Replace(f, "<sparkle:version>7<", "<sparkle:version>0<", 1) },
		"build as text":   func(f string) string { return strings.Replace(f, "<sparkle:version>7<", "<sparkle:version>seven<", 1) },
		"link of another": func(f string) string { return strings.Replace(f, "build-7-7777777", "build-8-7777777", 1) },
		"link elsewhere":  func(f string) string { return strings.Replace(f, "github.com/Dunky13", "example.invalid/Dunky13", -1) },
		"version not one": func(f string) string { return strings.Replace(f, ">0.1.0<", ">latest<", 2) },
	} {
		if _, err := ValidateUpdateFeed(updateTestPublic, updateTestFeed(t, edit)); err == nil {
			t.Errorf("signed %s was accepted", name)
		}
	}
}

func TestUpdateCheckDecidesByBuildNumber(t *testing.T) {
	useUpdateTestKey(t)
	body := updateTestFeed(t, nil)
	fetch := func() ([]byte, error) { return body, nil }
	for _, c := range []struct {
		build int
		state string
	}{{6, "available"}, {7, "current"}, {9, "current"}} {
		report, err := updateCheckReport("0.1.0", c.build, fetch)
		if err != nil || report["state"] != c.state || report["build"] != c.build {
			t.Errorf("build %d: %v, %v", c.build, report, err)
		}
	}
	// An untracked build compares nothing and never fetches; --installed never fetches either.
	report, err := updateCheckReport("", 0, func() ([]byte, error) { t.Error("an untracked build fetched"); return nil, nil })
	if err != nil || report["state"] != "untracked" || report["build"] != nil || report["version"] != nil || report["latest"] != nil {
		t.Errorf("untracked = %v, %v", report, err)
	}
	report, err = updateCheckReport("0.1.0", 6, nil)
	if err != nil || report["state"] != "unchecked" || report["latest"] != nil || report["version"] != "0.1.0" {
		t.Errorf("installed only = %v, %v", report, err)
	}
	// A version that is not one is no version; the build number is the identity.
	if report, _ := updateCheckReport("not a version", 6, nil); report["version"] != nil {
		t.Errorf("version = %v", report["version"])
	}
	// Fail closed: a bad feed or a failed read is an error, never a state.
	for _, bad := range [][]byte{[]byte(`{}`), bytes.Replace(body, []byte("0.1.0"), []byte("9.9.9"), 1)} {
		if report, err := updateCheckReport("0.1.0", 6, func() ([]byte, error) { return bad, nil }); err == nil || report != nil {
			t.Errorf("a bad feed gave %v", report)
		}
	}
}

// One real request against a TLS server: what the check sends, how it refuses, and that it reads only that file.
func TestUpdateCheckReadsOnlyTheFeedAndSendsNothingElse(t *testing.T) {
	body := updateTestFeed(t, nil)
	var seen *http.Request
	status := http.StatusOK
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = r
		w.WriteHeader(status)
		w.Write(body)
	}))
	defer server.Close()
	defer func(url string, client *http.Client) { updateFeedURL, updateFeedClient = url, client }(updateFeedURL, updateFeedClient)
	updateFeedURL, updateFeedClient = server.URL+"/latest.json", server.Client()

	got, err := fetchUpdateFeed(6)
	if err != nil || !bytes.Equal(got, body) {
		t.Fatalf("fetch = %v", err)
	}
	if seen.Method != http.MethodGet || seen.URL.RawQuery != "" || seen.Header.Get("User-Agent") != "agent-heavy-update-check/6" || len(seen.Header.Values("Cookie")) != 0 || len(seen.Header.Values("Authorization")) != 0 {
		t.Errorf("request = %v %v %v", seen.Method, seen.URL, seen.Header)
	}
	status = http.StatusNotFound
	if _, err := fetchUpdateFeed(6); err == nil || !strings.Contains(err.Error(), "404") {
		t.Errorf("404 = %v", err)
	}
	status = http.StatusOK
	body = bytes.Repeat([]byte("x"), updateFeedLimit+1)
	if _, err := fetchUpdateFeed(6); err == nil {
		t.Error("an oversize feed was read")
	}
	updateFeedURL = "http://example.invalid/latest.json"
	if _, err := fetchUpdateFeed(6); err == nil || !strings.Contains(err.Error(), "HTTPS") {
		t.Errorf("plain http = %v", err)
	}
}

// The Linux shell's contract: fixtures generated from Go's own answers, which the Rust tests parse.
func TestUpdateCheckContractGolden(t *testing.T) {
	useUpdateTestKey(t)
	body := updateTestFeed(t, nil)
	for name, c := range map[string]struct {
		version string
		build   int
		fetch   func() ([]byte, error)
	}{
		"update-check-available-linux.json": {"0.1.0", 6, func() ([]byte, error) { return body, nil }},
		"update-check-current-linux.json":   {"0.1.0", 7, func() ([]byte, error) { return body, nil }},
		"update-check-installed-linux.json": {"0.1.0", 6, nil},
		"update-check-untracked-linux.json": {"", 0, nil},
	} {
		report, err := updateCheckReport(c.version, c.build, c.fetch)
		if err != nil {
			t.Fatal(err)
		}
		encoded, err := json.MarshalIndent(report, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		encoded = append(encoded, '\n')
		path := filepath.Join("../../native/tests/fixtures", name)
		if *updateStatusContract {
			if err := os.WriteFile(path, encoded, 0o644); err != nil {
				t.Fatal(err)
			}
			continue
		}
		if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, encoded) {
			t.Errorf("%s is stale (%v). Regenerate it with: go test -p 2 ./internal/backend -run '^TestUpdateCheckContractGolden$' -update", path, err)
		}
	}
}
