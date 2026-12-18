//go:build windows

package winsec

import (
	"io/fs"
	"testing"

	"golang.org/x/sys/windows"
)

func dacl(t *testing.T, sddl string) *windows.ACL {
	t.Helper()
	me, err := CurrentSID()
	if err != nil {
		t.Fatal(err)
	}
	sd, err := windows.SecurityDescriptorFromString("D:P" + sddl + "(A;;FA;;;" + me.String() + ")")
	if err != nil {
		t.Fatal(err)
	}
	acl, _, err := sd.DACL()
	if err != nil {
		t.Fatal(err)
	}
	return acl
}

func TestPermissionsOfOtherPrincipals(t *testing.T) {
	me, _ := CurrentSID()
	for name, test := range map[string]struct {
		sddl string
		want fs.FileMode
	}{
		"only the owner":              {"", 0o600},
		"deny ACE is ignored":         {"(D;;FA;;;WD)", 0o600},
		"read attributes only":        {"(A;;0x80;;;WD)", 0o600},
		"everyone reads":              {"(A;;FR;;;WD)", 0o644},
		"everyone writes":             {"(A;;FW;;;WD)", 0o666},
		"delete child only":           {"(A;;0x40;;;WD)", 0o666},
		"write attributes only":       {"(A;;0x100;;;WD)", 0o666},
		"write extended attributes":   {"(A;;0x10;;;WD)", 0o666},
		"administrators write":        {"(A;;FA;;;BA)", 0o644},
		"system full":                 {"(A;;FA;;;SY)", 0o644},
		"inherit only ACE is ignored": {"(A;OICIIO;FA;;;WD)", 0o600},
		"object ACE fails closed":     {"(OA;;CC;bf967aba-0de6-11d0-a285-00aa00304900;;WD)", 0o677},
	} {
		got, _ := permissions(dacl(t, test.sddl), me, false, true)
		if got != test.want {
			t.Errorf("%s: mode %o, want %o", name, got, test.want)
		}
	}
	if got, _ := permissions(nil, me, false, true); got != 0o677 {
		t.Errorf("null DACL: mode %o, want 677", got)
	}
	if got, _ := permissions(nil, me, true, false); got != 0o777 {
		t.Errorf("missing DACL on a directory: mode %o, want 777", got)
	}
}

func TestProtectDirectoryIsIdempotent(t *testing.T) {
	directory := t.TempDir()
	if err := ProtectDirectory(directory); err != nil {
		t.Fatal(err)
	}
	info, err := Lstat(directory)
	if err != nil {
		t.Fatal(err)
	}
	inspected := info.(*Info)
	if !inspected.Inherits || inspected.mode.Perm() != 0o700 {
		t.Fatalf("protected directory: inherits=%v mode=%v", inspected.Inherits, inspected.mode)
	}
	// A second call must see the directory is already private and leave it alone.
	if err = ProtectDirectory(directory); err != nil {
		t.Fatal(err)
	}
}
