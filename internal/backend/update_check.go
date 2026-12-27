package backend

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/Dunky13/agent-job-queue/internal/buildinfo"
)

// UpdateFeedURL is the one address an update check reads: the Sparkle feed the Mac's app reads (`SUFeedURL`, docs/updates.md).
// The check is a plain GET of that file. It sends no identifier, no cookie and no query, only the request itself and a
// User-Agent that names this build. It never downloads or installs anything: the Linux package manager installs (ADR 0016).
const UpdateFeedURL = "https://dunky13.github.io/agent-job-queue/appcast.xml"

// UpdatePublicKey is the EdDSA public key the Mac's app trusts (`SUPublicEDKey`), the one line of
// packaging/sparkle/public-ed-key.txt; TestUpdatePublicKeyIsTheMacs keeps the two the same. A feed is believed only when
// this key verifies the signature Sparkle wrote into it, as the Mac's `SURequireSignedFeed` requires.
const UpdatePublicKey = "PeTfL30D6+jRkYSyJlw0WgWzGiP1gR62lHP+b9bVvPE="

const updateFeedLimit = 65536

// updateFeedRedirects keeps the request one GET of that file: a redirect is followed only within the same host, over HTTPS, at
// most three times, so the request and its User-Agent never go to a third party.
func updateFeedRedirects(req *http.Request, via []*http.Request) error {
	if len(via) > 3 {
		return errors.New("Too many redirects")
	}
	if req.URL.Scheme != "https" {
		return errors.New("Refusing a redirect away from HTTPS")
	}
	if req.URL.Host != via[0].URL.Host {
		return errors.New("Refusing a redirect to another host")
	}
	return nil
}

// updateFeedClient is replaced only by tests.
var updateFeedClient = &http.Client{Timeout: 20 * time.Second, CheckRedirect: updateFeedRedirects}

// updateFeedURL and updateFeedKey are replaced only by tests.
var updateFeedURL = UpdateFeedURL
var updateFeedKey = UpdatePublicKey

// UpdateFeed is what the check takes from a verified appcast.
type UpdateFeed struct {
	Version    string
	Build      int
	ReleaseURL string
}

// Sparkle signs the feed bytes that precede its trailing comment, and the comment's length field is that byte count. Checked against
// sign_update 2.10.1 and the live feed (testdata/appcast.live.xml).
var feedSignatureComment = regexp.MustCompile(`<!-- sparkle-signatures:\nedSignature: ([A-Za-z0-9+/]{86}==)\nlength: ([0-9]+)\n-->\s*$`)

// ErrFeedSignatureMismatch is a well-formed signature the key does not verify: the key and the signing key differ, or the feed changed.
var ErrFeedSignatureMismatch = errors.New("The feed signature does not verify against the public key")

// VerifyFeedSignature proves the key signed these exact feed bytes, as Sparkle's `SURequireSignedFeed` does, and returns how many
// of them are signed: only those may be read. internal/pages uses it too, so the publisher and the check cannot disagree.
func VerifyFeedSignature(key ed25519.PublicKey, signedFeed []byte) (int, error) {
	if len(key) != ed25519.PublicKeySize {
		return 0, errors.New("The public key is not valid")
	}
	match := feedSignatureComment.FindSubmatchIndex(signedFeed)
	if match == nil {
		return 0, errors.New("The feed signature comment is missing or malformed")
	}
	length, err := strconv.Atoi(string(signedFeed[match[4]:match[5]]))
	if err != nil || length != match[0] {
		return 0, errors.New("The feed signature does not cover the feed content")
	}
	// Strict: bits after the last full byte must be zero, so one signature has one spelling.
	signature, err := base64.StdEncoding.Strict().DecodeString(string(signedFeed[match[2]:match[3]]))
	if err != nil || !ed25519.Verify(key, signedFeed[:length], signature) {
		return 0, ErrFeedSignatureMismatch
	}
	return length, nil
}

var updateReleaseLink = regexp.MustCompile("^https://github\\.com/" + regexp.QuoteMeta(ReleaseRepository) + "/releases/tag/build-([1-9][0-9]{0,8})-[0-9a-f]{7}$")

type appcast struct {
	XMLName xml.Name `xml:"rss"`
	Items   []struct {
		Link    string `xml:"link"`
		Version string `xml:"http://www.andymatuschak.org/xml-namespaces/sparkle version"`
		Short   string `xml:"http://www.andymatuschak.org/xml-namespaces/sparkle shortVersionString"`
	} `xml:"channel>item"`
}

// ValidateUpdateFeed believes an appcast only after the key has verified its signature, then reads its one item. The item's
// build number is the identity that is compared, and its link must name that build's own release page.
func ValidateUpdateFeed(key ed25519.PublicKey, data []byte) (UpdateFeed, error) {
	if len(data) > updateFeedLimit {
		return UpdateFeed{}, errors.New("The update feed exceeds its size limit")
	}
	signed, err := VerifyFeedSignature(key, data)
	if err != nil {
		return UpdateFeed{}, err
	}
	// Only the signed bytes are read, and the root must be the feed's own.
	var parsed appcast
	if err := xml.Unmarshal(data[:signed], &parsed); err != nil || len(parsed.Items) != 1 {
		return UpdateFeed{}, errors.New("The update feed must contain exactly one item")
	}
	item := parsed.Items[0]
	build, err := strconv.Atoi(item.Version)
	link := updateReleaseLink.FindStringSubmatch(item.Link)
	if err != nil || build < 1 || build > MaxReleaseBuild || strconv.Itoa(build) != item.Version || !metadataVersion.MatchString(item.Short) || link == nil || link[1] != item.Version {
		return UpdateFeed{}, errors.New("The update feed has invalid fields")
	}
	return UpdateFeed{Version: item.Short, Build: build, ReleaseURL: item.Link}, nil
}

// fetchUpdateFeed reads the feed once, over HTTPS, bounded in time and size.
func fetchUpdateFeed(build int) ([]byte, error) {
	if !strings.HasPrefix(updateFeedURL, "https://") {
		return nil, errors.New("The update feed must be read over HTTPS")
	}
	request, err := http.NewRequest(http.MethodGet, updateFeedURL, nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("User-Agent", fmt.Sprintf("agent-heavy-update-check/%d", build))
	response, err := updateFeedClient.Do(request)
	if err != nil {
		return nil, errors.New("The update feed could not be reached")
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("The update feed answered HTTP %d", response.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, updateFeedLimit+1))
	if err != nil {
		return nil, errors.New("The update feed could not be read")
	}
	if len(body) > updateFeedLimit {
		return nil, errors.New("The update feed exceeds its size limit")
	}
	return body, nil
}

// updateCheckReport is the answer. `state` is "unchecked" (the installed side only, nothing was fetched), "untracked" (nothing is
// compared and nothing is fetched: the build has no number, or it is a pull-request or local build, which the Mac never updates
// either), "current" or "available". Whether a newer build exists is decided here, by comparing build numbers: a feed that lags a
// build just installed is current, never a downgrade. A replayed older signed feed reads as current, as it does for Sparkle.
func updateCheckReport(version string, build int, published bool, fetch func() ([]byte, error)) (Object, error) {
	report := Object{"schemaVersion": 1, "state": "unchecked", "version": nil, "build": nil, "latest": nil}
	if metadataVersion.MatchString(version) {
		report["version"] = version
	}
	if build >= 1 {
		report["build"] = build
	}
	if build < 1 || !published {
		report["state"] = "untracked"
		return report, nil
	}
	if fetch == nil {
		return report, nil
	}
	body, err := fetch()
	if err != nil {
		return nil, err
	}
	key, err := base64.StdEncoding.DecodeString(updateFeedKey)
	if err != nil {
		return nil, errors.New("The update public key is not valid")
	}
	feed, err := ValidateUpdateFeed(key, body)
	if err != nil {
		return nil, err
	}
	report["latest"] = Object{"version": feed.Version, "build": feed.Build, "releaseUrl": feed.ReleaseURL}
	report["state"] = "current"
	if feed.Build > build {
		report["state"] = "available"
	}
	return report, nil
}

// UpdateCheckMain prints whether a newer build exists: `update-check [--json] [--installed]`. `--installed` reads only this
// build's own version and number and touches no network. Any failure exits 125 with its reason on standard error and prints
// no state, so a caller never takes a guess for an answer.
func UpdateCheckMain(args []string) int {
	// The feed is the Mac's. The Mac's Sparkle and Windows' NetSparkle (its own feed and key, ADR 0015) update themselves, so only
	// the Linux build, which notifies and never installs, asks.
	if runtime.GOOS != "linux" {
		fmt.Fprintln(os.Stderr, "agent-heavy: update-check is for the Linux build, which the package manager updates")
		return 125
	}
	// An unknown argument is a usage error (exit 2); every other failure exits 125.
	jsonOutput, installed := false, false
	for _, argument := range args {
		switch argument {
		case "--json":
			jsonOutput = true
		case "--installed":
			installed = true
		default:
			fmt.Fprintln(os.Stderr, "agent-heavy: use update-check [--json] [--installed]")
			return 2
		}
	}
	build := buildinfo.Number()
	var fetch func() ([]byte, error)
	if !installed {
		fetch = func() ([]byte, error) { return fetchUpdateFeed(build) }
	}
	report, err := updateCheckReport(buildinfo.Version(), build, buildinfo.Published(), fetch)
	if err != nil {
		fmt.Fprintf(os.Stderr, "agent-heavy: %v\n", err)
		return 125
	}
	if jsonOutput {
		if err := json.NewEncoder(os.Stdout).Encode(report); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 125
		}
		return 0
	}
	switch report["state"] {
	case "available":
		latest := report["latest"].(Object)
		fmt.Printf("Build %d is available. Update it with your package manager. Release notes: %s\n", latest["build"], latest["releaseUrl"])
	case "current":
		fmt.Println("Agent Queue is up to date.")
	case "untracked":
		fmt.Println("This is an untracked build. Only published builds check for updates.")
	default:
		fmt.Printf("Installed build %v\n", report["build"])
	}
	return 0
}
