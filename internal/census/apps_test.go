package census

import (
	"errors"
	"reflect"
	"testing"
)

func TestAppsKeepsSpacesInPathsAndNames(t *testing.T) {
	listing := "  101     1   100   501  2048   1.5 /Applications/Rex Server.app/Contents/MacOS/rex\n" +
		"  102   101   100     0     0   0.0 npm exec tool --flag\n" +
		"  103     1   103   501    10   0.0 \n"
	names := "  101 Rex Server\n  102 node\n"
	got, err := Apps(listing, names)
	want := []AppProcess{
		{PID: 101, PPID: 1, PGID: 100, UID: 501, RSSBytes: 2048 * 1024, CPUPercent: 1.5, Command: "/Applications/Rex Server.app/Contents/MacOS/rex", Name: "Rex Server"},
		{PID: 102, PPID: 101, PGID: 100, UID: 0, Command: "npm exec tool --flag", Name: "node"},
		{PID: 103, PPID: 1, PGID: 103, UID: 501, RSSBytes: 10 * 1024},
	}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("%v\n%+v", err, got)
	}
}

func TestAppsRejectsUntrustedListings(t *testing.T) {
	for _, test := range []struct {
		name, listing, names string
		want                 error
	}{
		{"empty", "", "1 launchd", ErrTruncated},
		{"cut row", "101 1 100 501 20", "101 a", ErrTruncated},
		{"bad number", "101 1 100 501 x 0.0 /bin/a", "101 a", ErrInvalid},
		{"negative cpu", "101 1 100 501 1 -1 /bin/a", "101 a", ErrInvalid},
		{"nan cpu", "101 1 100 501 1 NaN /bin/a", "101 a", ErrInvalid},
		{"empty names", "101 1 100 501 1 0.0 /bin/a", "", ErrInvalid},
	} {
		if _, err := Apps(test.listing, test.names); !errors.Is(err, test.want) {
			t.Errorf("%s: %v", test.name, err)
		}
	}
}
