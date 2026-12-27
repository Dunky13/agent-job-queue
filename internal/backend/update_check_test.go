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
	"time"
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
		"wrong root":      func(f string) string { return strings.ReplaceAll(f, "rss", "feed") },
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
		report, err := updateCheckReport("0.1.0", c.build, true, fetch)
		if err != nil || report["state"] != c.state || report["build"] != c.build {
			t.Errorf("build %d: %v, %v", c.build, report, err)
		}
	}
	// An untracked build compares nothing and never fetches; --installed never fetches either.
	report, err := updateCheckReport("", 0, true, func() ([]byte, error) { t.Error("an untracked build fetched"); return nil, nil })
	if err != nil || report["state"] != "untracked" || report["build"] != nil || report["version"] != nil || report["latest"] != nil {
		t.Errorf("untracked = %v, %v", report, err)
	}
	report, err = updateCheckReport("0.1.0", 6, true, nil)
	if err != nil || report["state"] != "unchecked" || report["latest"] != nil || report["version"] != "0.1.0" {
		t.Errorf("installed only = %v, %v", report, err)
	}
	// A pull-request or local build has a number (the restart gate needs it) but was not published: it is untracked, keeps its
	// number for display, and never fetches, as on the Mac.
	report, err = updateCheckReport("0.1.0", 6, false, func() ([]byte, error) { t.Error("an unpublished build fetched"); return nil, nil })
	if err != nil || report["state"] != "untracked" || report["build"] != 6 || report["latest"] != nil {
		t.Errorf("unpublished = %v, %v", report, err)
	}
	// A version that is not one is no version; the build number is the identity.
	if report, _ := updateCheckReport("not a version", 6, true, nil); report["version"] != nil {
		t.Errorf("version = %v", report["version"])
	}
	// Fail closed: a bad feed or a failed read is an error, never a state.
	for _, bad := range [][]byte{[]byte(`{}`), bytes.Replace(body, []byte("0.1.0"), []byte("9.9.9"), 1)} {
		if report, err := updateCheckReport("0.1.0", 6, true, func() ([]byte, error) { return bad, nil }); err == nil || report != nil {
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
	// The real redirect rules and timeout, with this server's certificate trusted.
	client := server.Client()
	client.CheckRedirect, client.Timeout = updateFeedClient.CheckRedirect, updateFeedClient.Timeout
	updateFeedURL, updateFeedClient = server.URL+"/appcast.xml", client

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
		version   string
		build     int
		published bool
		fetch     func() ([]byte, error)
	}{
		"update-check-available-linux.json":       {"0.1.0", 6, true, func() ([]byte, error) { return body, nil }},
		"update-check-current-linux.json":         {"0.1.0", 7, true, func() ([]byte, error) { return body, nil }},
		"update-check-installed-linux.json":       {"0.1.0", 6, true, nil},
		"update-check-untracked-linux.json":       {"", 0, false, nil},
		"update-check-untracked-build-linux.json": {"0.1.0", 6, false, nil},
	} {
		report, err := updateCheckReport(c.version, c.build, c.published, c.fetch)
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

// The feed Sparkle really published, byte for byte (internal/backend/testdata/appcast.live.xml, fetched from the live site): it carries
// the sign-warning comment, `standalone="yes"` and the expanded enclosure that Sparkle's own signing writes, none of which the
// rendered template in internal/pages has. It verifies with the real key, and a change of one byte anywhere is refused.
func TestUpdateFeedAcceptsSparklesOwnSignedOutput(t *testing.T) {
	live, err := os.ReadFile("testdata/appcast.live.xml")
	if err != nil {
		t.Fatal(err)
	}
	key, err := base64.StdEncoding.DecodeString(UpdatePublicKey)
	if err != nil {
		t.Fatal(err)
	}
	feed, err := ValidateUpdateFeed(key, live)
	if err != nil || feed.Build != 840 || feed.Version != "0.1.0" || feed.ReleaseURL != "https://github.com/Dunky13/agent-job-queue/releases/tag/build-840-340fe88" {
		t.Fatalf("live feed = %+v, %v", feed, err)
	}
	// Every bit is covered: the signed part by the signature, the trailer by its strict shape, the length field and the strict decoding.
	for i := range live {
		for bit := 0; bit < 8; bit++ {
			changed := bytes.Clone(live)
			changed[i] ^= 1 << bit
			if _, err := ValidateUpdateFeed(key, changed); err == nil {
				t.Fatalf("a change of bit %d at byte %d was accepted", bit, i)
			}
		}
	}
	report, err := updateCheckReport("0.1.0", 839, true, func() ([]byte, error) { return live, nil })
	if err != nil || report["state"] != "available" {
		t.Errorf("839 against the live feed = %v, %v", report, err)
	}
}

// The redirect rules the privacy claim rests on, one case each, through the function the client uses. A case names the rule that must
// refuse it, so removing any rule changes that case's answer: the scheme, the host (a port is part of it) and the count of three.
func TestUpdateFeedRedirectRules(t *testing.T) {
	request := func(url string) *http.Request {
		r, err := http.NewRequest(http.MethodGet, url, nil)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	first := request(UpdateFeedURL)
	for _, c := range []struct {
		name string
		to   string
		sent int // requests made so far, the length of via
		want string
	}{
		{"same host, another path (what a relative Location resolves to)", "https://dunky13.github.io/agent-job-queue/b", 1, ""},
		{"third redirect", "https://dunky13.github.io/b", 3, ""},
		{"fourth redirect", "https://dunky13.github.io/b", 4, "Too many"},
		{"another host", "https://example.invalid/b", 1, "another host"},
		{"same host, another port", "https://dunky13.github.io:8443/b", 1, "another host"},
		{"https to http", "http://dunky13.github.io/b", 1, "HTTPS"},
	} {
		via := make([]*http.Request, c.sent)
		for i := range via {
			via[i] = first
		}
		err := updateFeedRedirects(request(c.to), via)
		if (c.want == "") != (err == nil) || (err != nil && !strings.Contains(err.Error(), c.want)) {
			t.Errorf("%s: %v, want %q", c.name, err, c.want)
		}
	}
}

// Through the real client: a redirect inside the host is followed and a chain stops at the count. (A redirect to http or another host
// cannot be told apart here from a refused connection, so those rules are the table's.)
func TestUpdateCheckFollowsRedirectsWithinTheHost(t *testing.T) {
	body := updateTestFeed(t, nil)
	hops := 0
	var server *httptest.Server
	server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/appcast.xml":
			w.Write(body)
		case "/moved":
			http.Redirect(w, r, "/appcast.xml", http.StatusFound)
		case "/chain":
			hops++
			http.Redirect(w, r, "/chain", http.StatusFound)
		}
	}))
	defer server.Close()
	defer func(url string, client *http.Client) { updateFeedURL, updateFeedClient = url, client }(updateFeedURL, updateFeedClient)
	client := server.Client()
	client.CheckRedirect, client.Timeout = updateFeedClient.CheckRedirect, updateFeedClient.Timeout
	updateFeedClient = client
	fetch := func(path string) error {
		updateFeedURL = server.URL + path
		_, err := fetchUpdateFeed(6)
		return err
	}
	if err := fetch("/moved"); err != nil {
		t.Errorf("a redirect inside the host was refused: %v", err)
	}
	if err := fetch("/chain"); err == nil {
		t.Error("a chain of redirects was followed to its end")
	}
	if hops != 4 {
		t.Errorf("a chain was followed %d times, want the first request and three redirects", hops)
	}
	if updateFeedClient.Timeout != 20*time.Second {
		t.Errorf("timeout = %v", updateFeedClient.Timeout)
	}
}
