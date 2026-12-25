package backend

import (
	"runtime"
	"strings"
)

// platformWordPairs are the Mac's words for the machine and what every other
// platform says in their place (spec section 1, platform words). The shared copy
// (`platformWords` in native/tests/fixtures/ui-copy.json) lists the same pairs,
// and the shells that format the Mac's static copy read it from there.
var platformWordPairs = [][2]string{
	{"This Mac", "This computer"},
	{"this Mac", "this computer"},
	{"The Mac", "The computer"},
	{"the Mac", "the computer"},
}

// platformWords words a sentence for the platform it runs on: macOS keeps the Mac,
// everywhere else it is the computer.
func platformWords(goos, text string) string {
	if goos == "darwin" {
		return text
	}
	for _, pair := range platformWordPairs {
		text = strings.ReplaceAll(text, pair[0], pair[1])
	}
	return text
}

// hostWords is platformWords for the platform this build runs on.
func hostWords(text string) string { return platformWords(runtime.GOOS, text) }
