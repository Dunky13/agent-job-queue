package tooling

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Dunky13/agent-job-queue/internal/backend"
)

func buildArtifactFixture(t *testing.T, change func(map[string][]byte)) (string, string, string, string) {
	t.Helper()
	commit, build := strings.Repeat("a", 40), 21
	info := backend.BuildInfo{SchemaVersion: 1, Repository: backend.ReleaseRepository, Version: "0.1.0", Commit: &commit, Build: &build}
	metadata, err := json.Marshal(info)
	if err != nil {
		t.Fatal(err)
	}
	base := "Agent Queue.app/"
	contents := map[string][]byte{
		base + "Contents/Resources/build-info.json":                metadata,
		base + "Contents/Resources/payload/source/build-info.json": metadata,
		base + "Contents/Resources/payload/source/VERSION":         []byte("0.1.0\n"),
		base + "Contents/MacOS/AgentQueue":                         []byte("original executable bytes"),
	}
	for name, target := range archiveLinks {
		contents[name] = []byte(target)
	}
	if change != nil {
		change(contents)
	}
	var entries []zipEntry
	for name, data := range contents {
		mode := os.FileMode(0755)
		if _, link := archiveLinks[name]; link {
			mode |= os.ModeSymlink
		}
		entries = append(entries, zipEntry{name, data, mode})
	}
	inner := testZIP(t, entries...)
	asset := "Agent-Queue-0.1.0-universal.zip"
	image := strings.TrimSuffix(asset, ".zip") + ".dmg"
	manifest := backend.Manifest{BuildInfo: info, Tag: "build-21-aaaaaaa", Asset: asset, SHA256: fmt.Sprintf("%x", sha256.Sum256(inner))}
	data, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	outer := testZIP(t,
		zipEntry{asset, inner, 0600}, zipEntry{image, []byte("original disk image"), 0600},
		zipEntry{asset + ".sha256", []byte(fmt.Sprintf("%x  %s\n", sha256.Sum256(inner), asset)), 0600},
		zipEntry{image + ".sha256", []byte(fmt.Sprintf("%x  %s\n", sha256.Sum256([]byte("original disk image")), image)), 0600},
		zipEntry{"agent-job-queue.json", data, 0600})
	root := t.TempDir()
	archive := filepath.Join(root, "artifact.zip")
	if err := os.WriteFile(archive, outer, 0600); err != nil {
		t.Fatal(err)
	}
	return archive, fmt.Sprintf("sha256:%x", sha256.Sum256(outer)), commit, filepath.Join(root, "verified")
}

func TestBuildArtifactVerifiesOriginalBytesAndEmbeddedIdentity(t *testing.T) {
	archive, digest, commit, output := buildArtifactFixture(t, nil)
	version, err := VerifyBuildArtifact(archive, digest, commit, 21, output)
	if err != nil || version != "0.1.0" {
		t.Fatalf("verify original: version=%s err=%v", version, err)
	}
	if _, err := os.Stat(filepath.Join(output, "Agent-Queue-0.1.0-universal.zip")); err != nil {
		t.Fatal(err)
	}
	// An automation checkout's VERSION is deliberately not consulted.
	if _, err := VerifyBuildArtifact(archive, digest, commit, 21, output); err == nil {
		t.Fatal("existing destination overwritten")
	}
}

func TestBuildArtifactRejectsUntrustedIdentityAndArchivePaths(t *testing.T) {
	for _, variant := range []string{"digest", "commit", "build", "embedded repository", "embedded SHA", "embedded build", "embedded version", "source version", "traversal", "newline", "shadowed directory", "installer layout"} {
		t.Run(variant, func(t *testing.T) {
			archive, digest, commit, output := buildArtifactFixture(t, func(contents map[string][]byte) {
				name := "Agent Queue.app/Contents/Resources/payload/source/build-info.json"
				if strings.HasPrefix(variant, "embedded ") {
					var info map[string]any
					if err := json.Unmarshal(contents[name], &info); err != nil {
						t.Fatal(err)
					}
					switch variant {
					case "embedded repository":
						info["repository"] = "fork/project"
					case "embedded SHA":
						info["commit"] = strings.Repeat("b", 40)
					case "embedded build":
						info["build"] = 22
					case "embedded version":
						info["version"] = "9.9.9"
					}
					data, err := json.Marshal(info)
					if err != nil {
						t.Fatal(err)
					}
					contents[name] = data
				}
				switch variant {
				case "source version":
					contents["Agent Queue.app/Contents/Resources/payload/source/VERSION"] = []byte("9.9.9\n")
				case "traversal":
					contents["../escaped"] = []byte("bad")
				case "newline":
					contents["Agent Queue.app/a\nb"] = []byte("bad")
				case "shadowed directory":
					contents["Agent Queue.app/Contents"] = []byte("bad")
				case "installer layout":
					contents["Agent Job Queue Installer.app/Contents/Resources/build-info.json"] = contents["Agent Queue.app/Contents/Resources/build-info.json"]
				}
			})
			switch variant {
			case "digest":
				digest = "sha256:" + strings.Repeat("0", 64)
			case "commit":
				commit = strings.Repeat("b", 40)
			}
			build := 21
			if variant == "build" {
				build = 22
			}
			if _, err := VerifyBuildArtifact(archive, digest, commit, build, output); err == nil {
				t.Fatal("invalid original accepted")
			}
			if _, err := os.Lstat(output); !os.IsNotExist(err) {
				t.Fatalf("rejected artifact left output: %v", err)
			}
		})
	}
}

// Only Sparkle's version links pass, each with its exact target, and nothing may sit beneath one.
func TestCheckedZIPAcceptsOnlySparkleLinks(t *testing.T) {
	framework := "Agent Queue.app/" + backend.SparkleFramework + "/"
	link := func(name, target string) zipEntry {
		return zipEntry{name, []byte(target), os.ModeSymlink | 0755}
	}
	for variant, want := range map[string]string{
		"exact":                "",
		"retargeted":           "Unexpected symlink",
		"stray":                "Unexpected symlink",
		"outside the app":      "Unexpected symlink",
		"named as a directory": "Unexpected symlink",
		"beneath a link":       "shadows a directory",
		"case-folded beneath":  "shadows a directory",
		"case-folded link":     "Duplicate",
	} {
		t.Run(variant, func(t *testing.T) {
			var entries []zipEntry
			for name, target := range archiveLinks {
				if variant == "retargeted" && name == framework+"Versions/Current" {
					target = "A" // the same length as "B", so only the target comparison refuses it
				}
				entries = append(entries, link(name, target))
			}
			switch variant {
			case "stray":
				entries = append(entries, link(framework+"Headers", "Versions/Current/Headers"))
			case "outside the app":
				entries = append(entries, link("Versions/Current", "B"))
			case "named as a directory":
				// A ZIP directory entry cannot carry data, so its declared size cannot match the target either.
				entries = append(entries, zipEntry{framework + "Versions/Current/", nil, os.ModeSymlink | 0755})
			case "beneath a link":
				entries = append(entries, zipEntry{framework + "Versions/Current/Sparkle", []byte("shadowed"), 0755})
			case "case-folded beneath":
				entries = append(entries, zipEntry{framework + "versions/current/Sparkle", []byte("shadowed"), 0755})
			case "case-folded link":
				entries = append(entries, zipEntry{framework + "sparkle", []byte("replaces the link"), 0755})
			}
			data := testZIP(t, entries...)
			reader, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
			if err != nil {
				t.Fatal(err)
			}
			files, err := checkedZIP(reader.File)
			if want == "" {
				if err != nil || len(files) != len(archiveLinks) {
					t.Fatalf("exact links: %d entries, err %v", len(files), err)
				}
			} else if err == nil || !strings.Contains(err.Error(), want) {
				t.Fatalf("got %v, want an error containing %q", err, want)
			}
		})
	}
}
