#!/bin/bash
# Produce the self-contained drag-and-drop app. End users do not need Xcode.
set -euo pipefail
root=$(cd -- "$(dirname -- "$0")/.." && pwd)
# shellcheck source=scripts/macos-signing.sh
source "$root/scripts/macos-signing.sh"
# shellcheck source=packaging/sparkle/public-key.sh
source "$root/packaging/sparkle/public-key.sh"
# Reject partial production configuration before starting any compilation.
macos_signing_configure
version=${VERSION:-$(cat "$root/VERSION")}
destination=${DIST_DIR:-"$root/dist"}
mkdir -p "$destination"
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
sdk=$(xcrun --sdk macosx --show-sdk-path)
(cd "$root" && go run -p 2 ./cmd/queue-build-info --version "$version" --output "$work/build-info.json")
bundle_build=$(cd "$root" && go run -p 2 ./cmd/queue-build-info --version "$version" --field build)
# The value is linked into every binary below: a decimal number. 0 is accepted for an untracked local
# build (an untracked Linux CLI never probes), which CI and releases never produce.
[[ $bundle_build =~ ^(0|[1-9][0-9]*)$ ]] || { printf 'Invalid build number: %s\n' "$bundle_build" >&2; exit 1; }
app="$work/Agent Queue.app"
source_dir="$app/Contents/Resources/payload/source"
mkdir -p "$app/Contents/MacOS" "$app/Contents/Resources" "$app/Contents/Library/LaunchAgents" "$source_dir"
SPARKLE_DIR=$(bash "$root/packaging/sparkle/fetch.sh")
export SPARKLE_DIR
sparkle_key_plist=$(sparkle_public_key_plist "$root/packaging/sparkle/public-ed-key.txt") || exit 1
ARCHS='arm64 x86_64' "$root/native/build.sh" "$app/Contents/MacOS/AgentQueue"
for architecture in arm64 x86_64; do
  goarch=$architecture
  [[ "$architecture" != x86_64 ]] || goarch=amd64
  for command in agent-heavy agent-remote; do
    (cd "$root" && GOOS=darwin GOARCH="$goarch" CGO_ENABLED=1 CC="$(xcrun --find clang)" SDKROOT="$sdk" \
      CGO_CFLAGS="-arch $architecture -isysroot \"$sdk\" -mmacosx-version-min=15.0" \
      CGO_LDFLAGS="-arch $architecture -isysroot \"$sdk\" -mmacosx-version-min=15.0" \
      go build -p 2 -trimpath -ldflags="-s -w -X github.com/Dunky13/agent-job-queue/internal/buildinfo.build=$bundle_build" -o "$work/$command-$architecture" "./cmd/$command")
  done
done
# What each binary prints must be what was linked in; the host architecture can run here.
host_architecture=arm64
[[ "$(uname -m)" != x86_64 ]] || host_architecture=x86_64
linked=$("$work/agent-heavy-$host_architecture" version --build)
[[ "$linked" == "$bundle_build" ]] || { printf 'agent-heavy links build %s, expected %s\n' "$linked" "$bundle_build" >&2; exit 1; }
# Helpers run from the bundle itself: launchd starts them through BundleProgram
# and the CLI wrappers exec them in place. Nothing is copied out at setup.
for command in agent-heavy agent-remote; do
  xcrun lipo -create "$work/$command-arm64" "$work/$command-x86_64" -output "$app/Contents/MacOS/$command"
done
cp "$root/native/Resources/AppIcon.icns" "$app/Contents/Resources/AppIcon.icns"
cp "$work/build-info.json" "$app/Contents/Resources/build-info.json"
cp "$work/build-info.json" "$source_dir/build-info.json"
(cd "$root" && go run -p 2 ./cmd/queue-tool licenses --output "$source_dir/licenses")
cp "$SPARKLE_DIR/LICENSE" "$source_dir/licenses/Sparkle-LICENSE"
# Sparkle is not sandboxed here, so its XPC services, headers and modules are not needed. Remove the
# links to them too, and sign what remains inside out later.
mkdir -p "$app/Contents/Frameworks"
ditto "$SPARKLE_DIR/Sparkle.framework" "$app/Contents/Frameworks/Sparkle.framework"
for trimmed in XPCServices PrivateHeaders Headers Modules; do
  rm -rf "$app/Contents/Frameworks/Sparkle.framework/Versions/B/$trimmed" "$app/Contents/Frameworks/Sparkle.framework/$trimmed"
done
for document in README.md LICENSE THIRD-PARTY-NOTICES.md; do
  [[ ! -f "$root/$document" ]] || cp "$root/$document" "$source_dir/$document"
done
printf '%s\n' "$version" > "$source_dir/VERSION"
# Dashboard assets are embedded in the Go remote command.
cat > "$app/Contents/Info.plist" <<PLIST
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>CFBundleExecutable</key><string>AgentQueue</string>
<key>CFBundleIdentifier</key><string>io.went.agent-queue</string>
<key>CFBundleName</key><string>Agent Queue</string>
<key>CFBundleDisplayName</key><string>Agent Queue</string>
<key>CFBundlePackageType</key><string>APPL</string>
<key>CFBundleIconFile</key><string>AppIcon</string>
<key>CFBundleShortVersionString</key><string>$version</string>
<key>CFBundleVersion</key><string>$bundle_build</string>
<key>LSMinimumSystemVersion</key><string>15.0</string>
<key>LSUIElement</key><true/>
<key>NSHighResolutionCapable</key><true/>
<key>NSDocumentsFolderUsageDescription</key><string>A command running in Agent Queue wants to access your Documents folder. Agent Queue does not access it itself.</string>
<key>NSDesktopFolderUsageDescription</key><string>A command running in Agent Queue wants to access your Desktop folder. Agent Queue does not access it itself.</string>
<key>NSRemovableVolumesUsageDescription</key><string>A command running in Agent Queue wants to access files on a removable volume. Agent Queue does not access them itself.</string>
<key>NSNetworkVolumesUsageDescription</key><string>A command running in Agent Queue wants to access files on a network volume. Agent Queue does not access them itself.</string>
<key>NSAppleEventsUsageDescription</key><string>A command running in Agent Queue wants to control another app. Agent Queue does not control other apps itself.</string>
<key>AgentQueueEmbeddedPayload</key><true/>
<key>AgentQueueServiceManagement</key><true/>
<key>SUFeedURL</key><string>https://dunky13.github.io/agent-job-queue/appcast.xml</string>
<key>SURequireSignedFeed</key><true/>
<key>SUVerifyUpdateBeforeExtraction</key><true/>
$sparkle_key_plist
</dict></plist>
PLIST
cp "$root"/native/LaunchAgents/*.plist "$app/Contents/Library/LaunchAgents/"
plutil -lint "$app/Contents/Info.plist" "$app"/Contents/Library/LaunchAgents/*.plist
macos_package_app "$app" "$destination" "$version"
