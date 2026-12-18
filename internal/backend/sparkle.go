package backend

import "maps"

// SparkleFramework and sparkleLinks describe the only symlinks an app bundle may
// contain: the trimmed Sparkle.framework's version links, relative to the framework.
const SparkleFramework = "Contents/Frameworks/Sparkle.framework"

var sparkleLinks = map[string]string{
	"Versions/Current": "B",
	"Sparkle":          "Versions/Current/Sparkle",
	"Resources":        "Versions/Current/Resources",
	"Autoupdate":       "Versions/Current/Autoupdate",
	"Updater.app":      "Versions/Current/Updater.app",
}

// SparkleLinks returns a copy of the allowed framework links, so no caller can widen
// what setup accepts.
func SparkleLinks() map[string]string {
	return maps.Clone(sparkleLinks)
}
