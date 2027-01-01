//go:build windows

package backend

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"

	"github.com/Dunky13/agent-job-queue/internal/winsec"
	"github.com/Dunky13/agent-job-queue/internal/wintest"
)

// windowsInstallFixture is a temporary profile with the installer's directory in it, empty, and a directory outside the
// install that a link can point at. The names are short because the walk keeps paths under MAX_PATH.
type windowsInstallFixture struct{ root, home, app, target string }

func windowsInstallSetup(t *testing.T) windowsInstallFixture {
	t.Helper()
	root := t.TempDir()
	home := filepath.Join(root, "h 'q")
	f := windowsInstallFixture{root, home, filepath.Join(home, "AppData", "Local", "Programs", "Agent Queue"), filepath.Join(root, "target")}
	for _, directory := range []string{f.app, f.target} {
		if err := os.MkdirAll(directory, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("AGENT_HEAVY_TEST_HOME", home)
	return f
}

func windowsInstallWrite(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

// windowsInstallPrograms puts the three programs the installer places in the install directory.
func windowsInstallPrograms(t *testing.T, app string) {
	t.Helper()
	for _, name := range []string{"AgentQueue.exe", "agent-heavy.exe", "agent-remote.exe"} {
		windowsInstallWrite(t, filepath.Join(app, name), []byte("MZ "+name))
	}
}

func windowsInstallLink(t *testing.T, link, target string) {
	t.Helper()
	if output, err := exec.Command("cmd", "/c", "mklink", "/J", link, target).CombinedOutput(); err != nil {
		t.Fatalf("mklink: %v: %s", err, output)
	}
}

// windowsInstallHook sets a seam for one test and restores it.
func windowsInstallHook[T any](t *testing.T, seam *T, value T) {
	t.Helper()
	before := *seam
	*seam = value
	t.Cleanup(func() { *seam = before })
}

// windowsInstallMain runs InstallMain with its two output streams in files.
func windowsInstallMain(t *testing.T, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	directory := t.TempDir()
	out, err := os.Create(filepath.Join(directory, "out"))
	if err != nil {
		t.Fatal(err)
	}
	errs, err := os.Create(filepath.Join(directory, "err"))
	if err != nil {
		t.Fatal(err)
	}
	before := [2]*os.File{os.Stdout, os.Stderr}
	os.Stdout, os.Stderr = out, errs
	code = InstallMain(args)
	os.Stdout, os.Stderr = before[0], before[1]
	for _, file := range []*os.File{out, errs} {
		if err := file.Close(); err != nil {
			t.Fatal(err)
		}
	}
	read := func(name string) string {
		data, err := os.ReadFile(filepath.Join(directory, name))
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	return code, read("out"), read("err")
}

func TestWindowsInstallLocationIsTheInstallersOwn(t *testing.T) {
	f := windowsInstallSetup(t)
	local := filepath.Join(f.home, "AppData", "Local")
	for name, test := range map[string]struct {
		app string
		ok  bool
	}{
		"the installer's folder":  {f.app, true},
		"another spelling":        {strings.ToUpper(f.app), true},
		"its parent":              {filepath.Dir(f.app), false},
		"the local data folder":   {local, false},
		"a sibling":               {f.app + " 2", false},
		"a directory inside it":   {filepath.Join(f.app, "bin"), false},
		"a trailing separator":    {f.app + `\`, false},
		"a dot dot":               {f.app + `\..\Agent Queue`, false},
		"relative":                {`Programs\Agent Queue`, false},
		"no drive":                {`\Programs\Agent Queue`, false},
		"drive relative":          {`C:Programs\Agent Queue`, false},
		"a share":                 {`\\host\share\Programs\Agent Queue`, false},
		"an extended path":        {`\\?\` + f.app, false},
		"another profile":         {filepath.Join(f.root, "other", "AppData", "Local", "Programs", "Agent Queue"), false},
		"the same name elsewhere": {filepath.Join(f.home, "Programs", "Agent Queue"), false},
	} {
		if err := installValidateAppPath(f.home, test.app); (err == nil) != test.ok {
			t.Errorf("%s: %v, want ok = %v", name, err, test.ok)
		}
	}
	if err := installValidateAppPath("", f.app); err == nil || !strings.Contains(err.Error(), "profile folder cannot be found") {
		t.Errorf("with no profile: %v", err)
	}
	// Folders are compared the way the file system does, and only as whole names.
	for _, test := range []struct {
		parent, child string
		under         bool
	}{
		{`C:\a`, `C:\a\b`, true}, {`C:\a`, `C:\A\B`, true}, {`C:\a`, `C:\ab`, false}, {`C:\a`, `C:\a`, false}, {`C:\a\b`, `C:\a`, false}, {"", `C:\a`, false},
	} {
		if installUnder(test.parent, test.child) != test.under {
			t.Errorf("installUnder(%q, %q) = %v, want %v", test.parent, test.child, !test.under, test.under)
		}
	}
}

// The location is the known folder, never LOCALAPPDATA or USERPROFILE, which any process can point elsewhere.
func TestWindowsInstallLocationIgnoresTheEnvironment(t *testing.T) {
	t.Setenv("AGENT_HEAVY_TEST_HOME", "")
	decoy := t.TempDir()
	t.Setenv("LOCALAPPDATA", decoy)
	t.Setenv("USERPROFILE", decoy)
	home, err := winsec.Home()
	if err != nil {
		t.Fatal(err)
	}
	local, err := winsec.LocalAppData()
	if err != nil {
		t.Fatal(err)
	}
	got, err := installLocation(home)
	if err != nil || !samePath(got, filepath.Join(local, "Programs", "Agent Queue")) {
		t.Fatalf("installLocation = %q, %v", got, err)
	}
	if err := installValidateAppPath(home, filepath.Join(decoy, "Programs", "Agent Queue")); err == nil {
		t.Fatal("a location named by the environment was accepted")
	}
}

// A profile or Local AppData folder that was moved (another drive, a junction) is the installer's folder all the same: Inno installs into the known folder, and the
// check follows it to where it really is and checks that chain, owner and write access of every folder in it, with no reparse point below the install folder.
func TestWindowsInstallFollowsAMovedLocalAppData(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "h")
	moved := filepath.Join(root, "moved", "Local")
	app := filepath.Join(moved, "Programs", "Agent Queue")
	for _, directory := range []string{app, filepath.Join(home, "AppData")} {
		if err := os.MkdirAll(directory, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	windowsInstallLink(t, filepath.Join(home, "AppData", "Local"), moved)
	t.Setenv("AGENT_HEAVY_TEST_HOME", home)
	windowsInstallPrograms(t, app)
	through := filepath.Join(home, "AppData", "Local", "Programs", "Agent Queue")
	state := t.TempDir()
	for name, spelling := range map[string]string{"as it really is": app, "through the junction": through} {
		if report := installPreflight(spelling); len(report.Issues) != 0 {
			t.Errorf("%s: a sound installation in a moved Local AppData reports %+v", name, report.Issues)
		}
		if got := windowsSetupJSON(t, windowsSetupAnswer(spelling, state)); got != `{"schemaVersion":1,"action":"none"}` {
			t.Errorf("%s: setup answers %s", name, got)
		}
	}
	// Somewhere else is still somewhere else, however it is reached.
	elsewhere := filepath.Join(root, "Apps", "Agent Queue")
	windowsInstallPrograms(t, elsewhere)
	if report := installPreflight(elsewhere); len(report.Issues) != 1 || report.Issues[0].ID != "app-location" {
		t.Errorf("a copy outside the installer's folder reports %+v", report.Issues)
	}
	// And the rules for a safe owner and for write access apply to the real chain: a program others may write is refused.
	if err := wintest.SetMode(filepath.Join(app, "agent-heavy.exe"), 0o666); err != nil {
		t.Fatal(err)
	}
	if report := installPreflight(through); len(report.Issues) != 1 || report.Issues[0].ID != "app-file" {
		t.Errorf("a writable program in a moved Local AppData reports %+v", report.Issues)
	}
}

// windowsInstallEveryoneMay gives everyone full control of a directory: others may replace what is in it.
func windowsInstallEveryoneMay(t *testing.T, directory string) {
	t.Helper()
	me, err := winsec.CurrentSID()
	if err != nil {
		t.Fatal(err)
	}
	descriptor, err := windows.SecurityDescriptorFromString("D:P(A;OICI;FA;;;" + me.String() + ")(A;OICI;FA;;;WD)")
	if err != nil {
		t.Fatal(err)
	}
	dacl, _, err := descriptor.DACL()
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.SetNamedSecurityInfo(directory, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil); err != nil {
		t.Fatal(err)
	}
}

// The installer puts the app where the known folders say, and the folders are the person's to arrange: the profile can be a junction (C:\Users\me to another drive), so
// can Programs or Agent Queue itself. Each is the installer's folder all the same, reached either way, and the walk checks the real chain. What holds the junction is
// checked too: a folder that others can replace is no safe place for a link that says where the programs are.
func TestWindowsInstallFollowsEveryJunctionLayout(t *testing.T) {
	layouts := map[string]func(root string) (home, app, through string){
		"the profile folder": func(root string) (string, string, string) {
			real := filepath.Join(root, "real")
			app := filepath.Join(real, "AppData", "Local", "Programs", "Agent Queue")
			windowsInstallPrograms(t, app)
			windowsInstallLink(t, filepath.Join(root, "h"), real)
			return filepath.Join(root, "h"), app, filepath.Join(root, "h", "AppData", "Local", "Programs", "Agent Queue")
		},
		"Local Programs": func(root string) (string, string, string) {
			app := filepath.Join(root, "elsewhere", "Programs", "Agent Queue")
			windowsInstallPrograms(t, app)
			local := filepath.Join(root, "h", "AppData", "Local")
			if err := os.MkdirAll(local, 0o700); err != nil {
				t.Fatal(err)
			}
			windowsInstallLink(t, filepath.Join(local, "Programs"), filepath.Join(root, "elsewhere", "Programs"))
			return filepath.Join(root, "h"), app, filepath.Join(local, "Programs", "Agent Queue")
		},
		"Programs and Agent Queue inside it": func(root string) (string, string, string) {
			app := filepath.Join(root, "elsewhere", "AQ")
			windowsInstallPrograms(t, app)
			target := filepath.Join(root, "elsewhere", "Programs")
			if err := os.MkdirAll(target, 0o700); err != nil {
				t.Fatal(err)
			}
			windowsInstallLink(t, filepath.Join(target, "Agent Queue"), app)
			local := filepath.Join(root, "h", "AppData", "Local")
			if err := os.MkdirAll(local, 0o700); err != nil {
				t.Fatal(err)
			}
			windowsInstallLink(t, filepath.Join(local, "Programs"), target)
			return filepath.Join(root, "h"), app, filepath.Join(local, "Programs", "Agent Queue")
		},
		"Agent Queue itself": func(root string) (string, string, string) {
			app := filepath.Join(root, "elsewhere", "AQ")
			windowsInstallPrograms(t, app)
			programs := filepath.Join(root, "h", "AppData", "Local", "Programs")
			if err := os.MkdirAll(programs, 0o700); err != nil {
				t.Fatal(err)
			}
			windowsInstallLink(t, filepath.Join(programs, "Agent Queue"), app)
			return filepath.Join(root, "h"), app, filepath.Join(programs, "Agent Queue")
		},
	}
	for name, build := range layouts {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			home, app, through := build(root)
			t.Setenv("AGENT_HEAVY_TEST_HOME", home)
			state := t.TempDir()
			for how, spelling := range map[string]string{"as it really is": app, "through the junction": through} {
				if report := installPreflight(spelling); len(report.Issues) != 0 {
					t.Errorf("%s: a sound installation behind a junction reports %+v", how, report.Issues)
				}
				if got := windowsSetupJSON(t, windowsSetupAnswer(spelling, state)); got != `{"schemaVersion":1,"action":"none"}` {
					t.Errorf("%s: setup answers %s", how, got)
				}
			}
			// The real chain keeps its rules.
			if err := wintest.SetMode(filepath.Join(app, "agent-heavy.exe"), 0o666); err != nil {
				t.Fatal(err)
			}
			if report := installPreflight(through); len(report.Issues) != 1 || report.Issues[0].ID != "app-file" {
				t.Errorf("a writable program reports %+v", report.Issues)
			}
		})
	}
	t.Run("a folder that holds the junction and others can replace", func(t *testing.T) {
		root := t.TempDir()
		home, app, through := layouts["Local Programs"](root)
		t.Setenv("AGENT_HEAVY_TEST_HOME", home)
		windowsInstallEveryoneMay(t, filepath.Join(home, "AppData", "Local"))
		for how, spelling := range map[string]string{"as it really is": app, "through the junction": through} {
			report := installPreflight(spelling)
			if len(report.Issues) != 1 || report.Issues[0].ID != "app-location" || !strings.Contains(report.Issues[0].Detail, "Programs") {
				t.Errorf("%s: a junction held by a folder others can change reports %+v", how, report.Issues)
			}
			// The installation check says so, as it always did; the start is not stopped by it.
			answer := windowsSetupAnswer(spelling, t.TempDir())
			if answer.Action != setupNone || !strings.Contains(answer.Reason, "Agent Queue starts, though ") {
				t.Errorf("%s: setup answers %+v for a folder above that others can change", how, answer)
			}
		}
	})
}

// The default access list of a data drive's root gives Authenticated Users Modify, so a profile or Local AppData moved to one has a folder above the install that others may
// replace, and starts today. The installation check says so as it always did (#250), and the start is not stopped by it; what is wrong with the install folder or its files still is.
func TestWindowsSetupStartsBehindAFolderOthersMayReplace(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "h")
	data := filepath.Join(root, "data") // stands for D:\, whose root grants Authenticated Users Modify
	app := filepath.Join(data, "Local", "Programs", "Agent Queue")
	if err := os.MkdirAll(data, 0o700); err != nil {
		t.Fatal(err)
	}
	me, err := winsec.CurrentSID()
	if err != nil {
		t.Fatal(err)
	}
	descriptor, err := windows.SecurityDescriptorFromString("D:P(A;;FA;;;" + me.String() + ")(A;;0x1301bf;;;AU)")
	if err != nil {
		t.Fatal(err)
	}
	dacl, _, err := descriptor.DACL()
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.SetNamedSecurityInfo(data, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil); err != nil {
		t.Fatal(err)
	}
	windowsInstallPrograms(t, app)
	if err := os.MkdirAll(filepath.Join(home, "AppData"), 0o700); err != nil {
		t.Fatal(err)
	}
	windowsInstallLink(t, filepath.Join(home, "AppData", "Local"), filepath.Join(data, "Local"))
	t.Setenv("AGENT_HEAVY_TEST_HOME", home)
	state := t.TempDir()
	through := filepath.Join(home, "AppData", "Local", "Programs", "Agent Queue")

	// As merged: the installation check reports it, once for each program it cannot clear.
	if report := installPreflight(app); len(report.Issues) != 3 || report.Issues[0].ID != "app-file" {
		t.Fatalf("the installation check reports %+v", report.Issues)
	}
	// And the start goes on, saying so.
	for how, spelling := range map[string]string{"as it really is": app, "through the junction": through} {
		answer := windowsSetupAnswer(spelling, state)
		if answer.Action != setupNone || len(answer.Issues) != 0 || !strings.Contains(answer.Reason, "Agent Queue starts, though others can write or replace ") {
			t.Errorf("%s: setup answers %+v", how, answer)
		}
	}
	// What is wrong with the install folder or its files is refused all the same, and for its own reason: first a program others may write, under the folder that is passed
	// over, which is that program alone; then the install folder itself.
	if err := wintest.SetMode(filepath.Join(app, "agent-heavy.exe"), 0o666); err != nil {
		t.Fatal(err)
	}
	answer := windowsSetupAnswer(app, state)
	if answer.Action != setupAsk || len(answer.Issues) != 1 || !strings.HasPrefix(answer.Issues[0].Detail, "agent-heavy.exe:") {
		t.Errorf("a program others may write: setup answers %+v", answer)
	}
	windowsInstallAllowOthers(t, app)
	if answer := windowsSetupAnswer(app, state); answer.Action != setupAsk || len(answer.Issues) != 3 {
		t.Errorf("an install folder others may write: setup answers %+v", answer)
	}
}

func TestWindowsInstallValidInstallation(t *testing.T) {
	f := windowsInstallSetup(t)
	windowsInstallPrograms(t, f.app)
	if report := installPreflight(f.app); len(report.Issues) != 0 {
		t.Fatalf("a sound installation reports %+v", report.Issues)
	}
	code, stdout, stderr := windowsInstallMain(t, "--app-dir", f.app, "--preflight", "--json")
	if code != 0 || stdout != "{\"schemaVersion\":1,\"issues\":[]}\n" || stderr != "" {
		t.Fatalf("InstallMain = %d, %q, %q", code, stdout, stderr)
	}
	for _, name := range []string{"AgentQueue.exe", "agent-heavy.exe", "agent-remote.exe"} {
		raw, err := installReadPayload(f.app, filepath.Join(f.app, name), 16384)
		if err != nil || string(raw) != "MZ "+name {
			t.Fatalf("%s = %q, %v", name, raw, err)
		}
	}
	parent, err := installPayloadParent(f.app, filepath.Join(f.app, ".version-probe"))
	if err != nil {
		t.Fatal(err)
	}
	// The returned handle is the installation directory: no program of it can be renamed away while it is open.
	if err := os.Rename(f.app, f.app+".moved"); err == nil {
		t.Error("the pinned install directory was renamed")
	}
	if err := parent.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestWindowsInstallMainCommandLines(t *testing.T) {
	f := windowsInstallSetup(t)
	const usage = "Usage: agent-heavy install --app-dir ABSOLUTE_INSTALL_DIRECTORY --preflight --json"
	for name, args := range map[string][]string{
		"none":                {},
		"no preflight":        {"--app-dir", f.app},
		"the macOS flag":      {"--app-bundle", f.app, "--preflight", "--json"},
		"no json":             {"--app-dir", f.app, "--preflight"},
		"a recovery":          {"--app-dir", f.app, "--recover", "wait"},
		"a relative path":     {"--app-dir", `Programs\Agent Queue`, "--preflight", "--json"},
		"a dot dot":           {"--app-dir", f.app + `\..\x`, "--preflight", "--json"},
		"an extra argument":   {"--app-dir", f.app, "--preflight", "--json", "--repair-and-continue"},
		"flags out of order":  {"--app-dir", f.app, "--json", "--preflight"},
		"a repeated argument": {"--app-dir", f.app, "--app-dir", f.app},
	} {
		code, stdout, stderr := windowsInstallMain(t, args...)
		if code != exitUsage || stdout != "" || strings.TrimSpace(stderr) != usage {
			t.Errorf("%s: %d, %q, %q", name, code, stdout, stderr)
		}
	}
}

func windowsInstallReport(t *testing.T, app string) installPreflightReport {
	t.Helper()
	code, stdout, stderr := windowsInstallMain(t, "--app-dir", app, "--preflight", "--json")
	if code != 0 || stderr != "" {
		t.Fatalf("InstallMain = %d, %q", code, stderr)
	}
	var report installPreflightReport
	if err := json.Unmarshal([]byte(stdout), &report); err != nil {
		t.Fatalf("%v: %q", err, stdout)
	}
	return report
}

func TestWindowsInstallPreflightReportsWhatIsWrong(t *testing.T) {
	t.Run("outside the location", func(t *testing.T) {
		f := windowsInstallSetup(t)
		elsewhere := filepath.Join(f.root, "Apps", "Agent Queue")
		windowsInstallPrograms(t, elsewhere)
		report := windowsInstallReport(t, elsewhere)
		if len(report.Issues) != 1 || report.Issues[0].ID != "app-location" || report.Issues[0].Path != elsewhere || len(report.Issues[0].Actions) != 1 || report.Issues[0].Actions[0].ID != "download-release" {
			t.Fatalf("report = %+v", report)
		}
	})
	t.Run("a missing program", func(t *testing.T) {
		f := windowsInstallSetup(t)
		windowsInstallPrograms(t, f.app)
		if err := os.Remove(filepath.Join(f.app, "agent-remote.exe")); err != nil {
			t.Fatal(err)
		}
		report := windowsInstallReport(t, f.app)
		if len(report.Issues) != 1 || report.Issues[0].ID != "app-file" || report.Issues[0].Path != filepath.Join(f.app, "agent-remote.exe") || len(report.Issues[0].Actions) != 2 {
			t.Fatalf("report = %+v", report)
		}
		// It says the file is missing and names it, not "cannot be verified" with the system's error, and offers the same two recoveries as for a file that is there and unsound.
		issue := report.Issues[0]
		if issue.Title != "Agent Queue is missing a file" || issue.Detail != "agent-remote.exe is missing from the install folder. Run the installer again to put it back." || issue.Actions[0].ID != "download-release" || issue.Actions[1].ID != "reveal" {
			t.Fatalf("a missing program is reported as %+v", issue)
		}
	})
	t.Run("two unsound programs", func(t *testing.T) {
		f := windowsInstallSetup(t)
		windowsInstallPrograms(t, f.app)
		if err := wintest.SetMode(filepath.Join(f.app, "AgentQueue.exe"), 0o666); err != nil {
			t.Fatal(err)
		}
		if err := os.Link(filepath.Join(f.app, "agent-heavy.exe"), filepath.Join(f.root, "second")); err != nil {
			t.Fatal(err)
		}
		report := windowsInstallReport(t, f.app)
		if len(report.Issues) != 2 || report.Issues[0].ID == report.Issues[1].ID {
			t.Fatalf("report = %+v", report)
		}
		for _, issue := range report.Issues {
			if !strings.Contains(issue.Detail, errInstallFile.Error()) {
				t.Errorf("issue %+v does not say why", issue)
			}
		}
	})
}

func TestWindowsInstallReadPayloadLimits(t *testing.T) {
	f := windowsInstallSetup(t)
	file := filepath.Join(f.app, "build-info.json")
	windowsInstallWrite(t, file, []byte("0123456789"))
	for limit, want := range map[int64]string{10: "", 100: "", 9: "Installer payload exceeds its size limit", 0: "Installer payload exceeds its size limit"} {
		raw, err := installReadPayload(f.app, file, limit)
		if want == "" && (err != nil || string(raw) != "0123456789") || want != "" && (err == nil || err.Error() != want || raw != nil) {
			t.Errorf("limit %d: %q, %v, want %q", limit, raw, err, want)
		}
	}
	windowsInstallWrite(t, file, nil)
	if raw, err := installReadPayload(f.app, file, 0); err != nil || len(raw) != 0 {
		t.Errorf("an empty file: %q, %v", raw, err)
	}
	if _, err := installReadPayload(f.app, filepath.Join(f.app, "missing"), 10); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a missing file: %v", err)
	}
	if err := os.Mkdir(filepath.Join(f.app, "directory"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := installReadPayload(f.app, filepath.Join(f.app, "directory"), 10); !errors.Is(err, errInstallFile) {
		t.Errorf("a directory: %v", err)
	}
}

func TestWindowsInstallReadStaysInsideItsRoot(t *testing.T) {
	f := windowsInstallSetup(t)
	windowsInstallWrite(t, filepath.Join(f.app, "inside"), []byte("x"))
	windowsInstallWrite(t, filepath.Join(f.home, "outside"), []byte("x"))
	const escapes = "Installer read escapes its canonical payload boundary"
	for name, test := range map[string]struct{ root, file string }{
		"a file beside the root":     {f.app, filepath.Join(f.home, "outside")},
		"a sibling by prefix":        {f.app, f.app + " 2" + `\inside`},
		"the root itself":            {f.app, f.app},
		"a dot dot":                  {f.app, f.app + `\..\..\..\outside`},
		"a root with a separator":    {f.app + `\`, filepath.Join(f.app, "inside")},
		"a relative file":            {f.app, "inside"},
		"a share":                    {`\\host\share`, `\\host\share\inside`},
		"a file named by its stream": {f.app, filepath.Join(f.app, "inside") + ":stream"},
	} {
		if _, err := installReadPayload(test.root, test.file, 10); err == nil {
			t.Errorf("%s: read", name)
		} else if err.Error() != escapes && !strings.HasPrefix(err.Error(), "Installer payload path must be") {
			t.Errorf("%s: %v", name, err)
		}
		if parent, err := installPayloadParent(test.root, test.file); err == nil {
			_ = parent.Close()
			t.Errorf("%s: a directory was opened", name)
		}
	}
	// A different spelling of the root's case is the same root.
	if raw, err := installReadPayload(strings.ToUpper(f.app), filepath.Join(f.app, "inside"), 10); err != nil || string(raw) != "x" {
		t.Errorf("the root in another case: %q, %v", raw, err)
	}
}

// A link already in the path, as a junction or a symbolic link, at any depth, is refused, and nothing in its target is read.
func TestWindowsInstallRefusesLinks(t *testing.T) {
	for _, kind := range []string{"junction below", "junction root", "junction above", "symlink file", "symlink below", "hard link"} {
		t.Run(kind, func(t *testing.T) {
			f := windowsInstallSetup(t)
			windowsInstallWrite(t, filepath.Join(f.target, "payload.txt"), []byte("decoy"))
			root, file := f.app, filepath.Join(f.app, "bin", "payload.txt")
			var want error = errInstallReparse
			switch kind {
			case "junction below":
				windowsInstallLink(t, filepath.Join(f.app, "bin"), f.target)
			case "junction root":
				root = filepath.Join(f.home, "AppData", "Local", "Programs", "Linked")
				windowsInstallLink(t, root, f.app)
				windowsInstallWrite(t, filepath.Join(f.app, "bin", "payload.txt"), []byte("real"))
				file = filepath.Join(root, "bin", "payload.txt")
			case "junction above":
				windowsInstallWrite(t, filepath.Join(f.target, "Agent Queue", "bin", "payload.txt"), []byte("decoy"))
				if err := os.Remove(f.app); err != nil {
					t.Fatal(err)
				}
				windowsInstallLink(t, filepath.Join(filepath.Dir(f.app), "Agent Queue"), filepath.Join(f.target, "Agent Queue"))
			case "symlink file":
				windowsInstallWrite(t, filepath.Join(f.app, "bin", "real.txt"), []byte("real"))
				if err := os.Symlink(filepath.Join(f.app, "bin", "real.txt"), file); err != nil {
					t.Skipf("this account cannot create symbolic links: %v", err)
				}
			case "symlink below":
				if err := os.Symlink(f.target, filepath.Join(f.app, "bin")); err != nil {
					t.Skipf("this account cannot create symbolic links: %v", err)
				}
			case "hard link":
				windowsInstallWrite(t, file, []byte("real"))
				if err := os.Link(file, filepath.Join(f.root, "second")); err != nil {
					t.Fatal(err)
				}
				want = errInstallFile
			}
			if raw, err := installReadPayload(root, file, 100); !errors.Is(err, want) || raw != nil {
				t.Errorf("read = %q, %v, want %v", raw, err, want)
			}
			// The directory that holds the file is a real one when only the file is a link.
			if parent, err := installPayloadParent(root, file); kind != "hard link" && kind != "symlink file" && (!errors.Is(err, want) || parent != nil) {
				t.Errorf("parent = %v, %v, want %v", parent, err, want)
			} else if parent != nil {
				_ = parent.Close()
			}
		})
	}
}

// The name of a directory below the pinned one is swapped for a junction after the pinned one was checked and before the
// next is opened. The next is opened relative to the pinned handle, so the junction is met as a link, not followed.
func TestWindowsInstallDirectorySwappedForAJunction(t *testing.T) {
	f := windowsInstallSetup(t)
	windowsInstallWrite(t, filepath.Join(f.app, "bin", "payload.txt"), []byte("real"))
	windowsInstallWrite(t, filepath.Join(f.target, "payload.txt"), []byte("decoy"))
	swapped := 0
	windowsInstallHook(t, &installSettled, func(path string) {
		if path != f.app {
			return
		}
		swapped++
		if err := os.Rename(filepath.Join(f.app, "bin"), filepath.Join(f.app, "bin.real")); err != nil {
			t.Error(err)
			return
		}
		if err := os.Mkdir(filepath.Join(f.app, "bin"), 0o700); err != nil {
			t.Error(err)
			return
		}
		if err := windowsIntegrationJunction(filepath.Join(f.app, "bin"), f.target); err != nil {
			t.Errorf("junction: %v", err)
		}
	})
	raw, err := installReadPayload(f.app, filepath.Join(f.app, "bin", "payload.txt"), 100)
	if swapped != 1 || !errors.Is(err, errInstallReparse) || raw != nil {
		t.Fatalf("swapped %d times; read = %q, %v", swapped, raw, err)
	}
}

// The last directory is empty, so a second handle can turn it into a junction after it was checked. The walk asks each pin
// again at its end, the kernel refuses an open relative to a pin that became a junction, and both the read and the
// preflight's inspection ask the pins once more after the file is open.
func TestWindowsInstallPinnedDirectoryBecomesAJunction(t *testing.T) {
	operations := map[string]func(f windowsInstallFixture) ([]byte, error){
		"read": func(f windowsInstallFixture) ([]byte, error) {
			return installReadPayload(f.app, filepath.Join(f.app, "payload.txt"), 100)
		},
		"inspect": func(f windowsInstallFixture) ([]byte, error) {
			return nil, installInspectPayload(f.app, filepath.Join(f.app, "payload.txt"))
		},
	}
	for operation, run := range operations {
		for _, when := range []string{"walk end", "file open"} {
			t.Run(operation+", "+when, func(t *testing.T) {
				f := windowsInstallSetup(t)
				windowsInstallWrite(t, filepath.Join(f.target, "payload.txt"), []byte("decoy"))
				turn := func() {
					if err := windowsIntegrationJunction(f.app, f.target); err != nil {
						t.Skipf("this account cannot turn a directory into a junction: %v", err)
					}
				}
				if when == "walk end" {
					windowsInstallHook(t, &installSettled, func(path string) {
						if path == f.app {
							turn()
						}
					})
				} else {
					windowsInstallHook(t, &installOpening, turn)
				}
				// The kernel answers an open under the junction with ERROR_CANT_RESOLVE_FILENAME, which is the refusal, or opens
				// the target's file, which the pins' last check refuses. Either way it is the reparse refusal.
				raw, err := run(f)
				if raw != nil || !errors.Is(err, errInstallReparse) {
					t.Fatalf("%s = %q, %v", operation, raw, err)
				}
				if names := windowsIntegrationEntries(t, f.target); len(names) != 1 {
					t.Fatalf("the target holds %v", names)
				}
			})
		}
	}
}

// Only the preflight's last check can see this: the file moves out of its directory while the preflight holds it open (the
// share mode allows a rename), the empty directory becomes a junction, and the kernel has nothing left to refuse. The open
// handle still reads the real file, so without the second look at the pins the inspection would pass.
func TestWindowsInstallInspectAsksThePinsAfterOpening(t *testing.T) {
	f := windowsInstallSetup(t)
	file := filepath.Join(f.app, "payload.txt")
	windowsInstallWrite(t, file, []byte("real"))
	windowsInstallHook(t, &installOpened, func() {
		if err := os.Rename(file, filepath.Join(f.root, "moved.txt")); err != nil {
			t.Error(err)
			return
		}
		if err := windowsIntegrationJunction(f.app, f.target); err != nil {
			t.Errorf("junction: %v", err)
		}
	})
	if err := installInspectPayload(f.app, file); !errors.Is(err, errInstallReparse) {
		t.Fatalf("inspect = %v, want the reparse refusal", err)
	}
	if names := windowsIntegrationEntries(t, f.target); len(names) != 0 {
		t.Fatalf("the junction's target holds %v", names)
	}
}

// A profile that cannot be read is its own issue: fail closed, and no download or reveal action, which would not help.
func TestWindowsInstallReportsAnUnreadableProfileApart(t *testing.T) {
	f := windowsInstallSetup(t)
	windowsInstallPrograms(t, f.app)
	if _, err := installLocation(""); !errors.As(err, new(installProfileError)) {
		t.Fatalf("no profile: %v", err)
	}
	if err := installValidateAppPath("", f.app); !errors.As(err, new(installProfileError)) {
		t.Fatalf("no profile: %v", err)
	}
	if err := installValidateAppPath(f.home, f.root); errors.As(err, new(installProfileError)) || err == nil {
		t.Fatalf("a wrong folder is the installation's fault: %v", err)
	}
	report := installReport(f.app, installProfileError{errors.New("Your profile folder cannot be read")})
	if len(report.Issues) != 1 || report.Issues[0].ID != "profile-folder" || len(report.Issues[0].Actions) != 0 || report.Issues[0].Path != "" || !strings.Contains(report.Issues[0].Detail, "profile folder cannot be read") {
		t.Fatalf("report = %+v", report)
	}
	if report := installReport(f.app, installValidateAppPath(f.home, f.root)); len(report.Issues) != 1 || report.Issues[0].ID != "app-location" {
		t.Fatalf("report = %+v", report)
	}
	if report := installReport(f.app, nil); len(report.Issues) != 0 {
		t.Fatalf("report = %+v", report)
	}
}

// A directory that others can write, or whose parents they can replace, or a file they can write, is refused. The checks
// take plain values for what a test account cannot create: an owner that is another account.
func TestWindowsInstallRefusesAccessOthersHold(t *testing.T) {
	for _, kind := range []string{"file", "directory inside", "directory above the install", "profile directory"} {
		t.Run(kind, func(t *testing.T) {
			f := windowsInstallSetup(t)
			file := filepath.Join(f.app, "bin", "payload.txt")
			windowsInstallWrite(t, file, []byte("real"))
			want := errInstallParent
			switch kind {
			case "file":
				want = errInstallFile
				if err := wintest.SetMode(file, 0o666); err != nil {
					t.Fatal(err)
				}
			case "directory inside":
				if err := wintest.SetMode(filepath.Dir(file), 0o777); err != nil {
					t.Fatal(err)
				}
			case "directory above the install":
				if err := wintest.SetMode(filepath.Dir(f.app), 0o777); err != nil {
					t.Fatal(err)
				}
			case "profile directory":
				if err := wintest.SetMode(f.home, 0o777); err != nil {
					t.Fatal(err)
				}
			}
			if raw, err := installReadPayload(f.app, file, 100); !errors.Is(err, want) || raw != nil {
				t.Errorf("read = %q, %v, want %v", raw, err, want)
			}
		})
	}

	file := integrationIdentity{regular: true, owned: true, installOwner: true, links: 1}
	for name, test := range map[string]struct {
		change func(*integrationIdentity)
		ok     bool
	}{
		"yours":                        {func(*integrationIdentity) {}, true},
		"Administrators or SYSTEM own": {func(i *integrationIdentity) { i.owned = false }, true},
		"another owner":                {func(i *integrationIdentity) { i.owned, i.installOwner = false, false }, false},
		"another trusted owner":        {func(i *integrationIdentity) { i.owned, i.installOwner, i.trustedOwner = false, false, true }, false},
		"two links":                    {func(i *integrationIdentity) { i.links = 2 }, false},
		"not regular":                  {func(i *integrationIdentity) { i.regular = false }, false},
		"others write":                 {func(i *integrationIdentity) { i.writable = true }, false},
	} {
		changed := file
		test.change(&changed)
		if err := installFileSafe(changed); (err == nil) != test.ok || err != nil && err != errInstallFile {
			t.Errorf("file, %s: %v", name, err)
		}
	}
	directory := integrationIdentity{directory: true, owned: true, installOwner: true, trustedOwner: true}
	for name, test := range map[string]struct {
		change         func(*integrationIdentity)
		strict, inside bool
		ok             bool
	}{
		"inside, yours":                        {func(*integrationIdentity) {}, true, true, true},
		"inside, Administrators or SYSTEM":     {func(i *integrationIdentity) { i.owned = false }, true, true, true},
		"inside, another owner":                {func(i *integrationIdentity) { i.owned, i.installOwner, i.trustedOwner = false, false, false }, true, true, false},
		"inside, another trusted owner":        {func(i *integrationIdentity) { i.owned, i.installOwner = false, false }, true, true, false},
		"inside, Administrators, others write": {func(i *integrationIdentity) { i.owned, i.foreignWrite = false, true }, true, true, false},
		"inside, Administrators, coarse mode":  {func(i *integrationIdentity) { i.owned, i.writable = false, true }, true, true, false},
		"inside, above the anchor":             {func(*integrationIdentity) {}, false, true, false},
		"inside, others write":                 {func(i *integrationIdentity) { i.foreignWrite = true }, true, true, false},
		"inside, a file":                       {func(i *integrationIdentity) { i.directory = false }, true, true, false},
		"above, SYSTEM owns":                   {func(i *integrationIdentity) { i.owned = false }, true, false, true},
		"above, another owner":                 {func(i *integrationIdentity) { i.owned, i.trustedOwner = false, false }, true, false, false},
		"above, others write":                  {func(i *integrationIdentity) { i.foreignWrite = true }, true, false, false},
		"above the profile, others add":        {func(i *integrationIdentity) { i.foreignWrite = true }, false, false, true},
		"above the profile, others delete":     {func(i *integrationIdentity) { i.foreignWrite, i.foreignReplace = true, true }, false, false, false},
	} {
		changed := directory
		test.change(&changed)
		if err := installDirectorySafe(changed, test.strict, test.inside); (err == nil) != test.ok || err != nil && err != errInstallParent {
			t.Errorf("directory, %s: %v", name, err)
		}
	}
}

// A name whose deletion is pending (its last handle is still open) is refused with its own words, not read as a file that
// is there or one that never was.
func TestWindowsInstallDeletePendingName(t *testing.T) {
	f := windowsInstallSetup(t)
	file := filepath.Join(f.app, "agent-heavy.exe")
	windowsInstallWrite(t, file, []byte("MZ"))
	name, err := windows.UTF16PtrFromString(file)
	if err != nil {
		t.Fatal(err)
	}
	handle, err := windows.CreateFile(name, windows.GENERIC_READ|windows.DELETE, integrationShareAll, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(handle)
	if err := winsec.DeleteHandle(handle); err != nil {
		t.Fatal(err)
	}
	if raw, err := installReadPayload(f.app, file, 10); err == nil || err.Error() != "Installer payload is being deleted" || raw != nil {
		t.Fatalf("read = %q, %v", raw, err)
	}
	report := installPreflight(f.app)
	if len(report.Issues) != 3 || !strings.Contains(report.Issues[1].Detail, "Installer payload is being deleted") {
		t.Fatalf("report = %+v", report.Issues)
	}
}

// windowsInstallAllowOthers gives everyone the one right FILE_WRITE_ATTRIBUTES on a directory, and the user full control. That
// makes the directory writable by others in winsec's reading without any right to add, delete or replace, which is the one
// thing the rules inside the install and above it differ on besides the owner.
func windowsInstallAllowOthers(t *testing.T, directory string) {
	t.Helper()
	me, err := winsec.CurrentSID()
	if err != nil {
		t.Fatal(err)
	}
	descriptor, err := windows.SecurityDescriptorFromString("D:P(A;OICI;FA;;;" + me.String() + ")(A;;0x100;;;WD)")
	if err != nil {
		t.Fatal(err)
	}
	dacl, _, err := descriptor.DACL()
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.SetNamedSecurityInfo(directory, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil); err != nil {
		t.Fatal(err)
	}
}

// The directories inside the install are held to the strict rule and those above it to the looser one, and the walk puts the
// line at the install directory itself: the same access list is refused on the install directory and accepted on its parent.
func TestWindowsInstallRuleChangesAtTheInstallDirectory(t *testing.T) {
	for _, where := range []string{"the install directory", "its parent", "a directory below it"} {
		t.Run(where, func(t *testing.T) {
			f := windowsInstallSetup(t)
			file := filepath.Join(f.app, "bin", "payload.txt")
			windowsInstallWrite(t, file, []byte("real"))
			directory, ok := map[string]string{"the install directory": f.app, "its parent": filepath.Dir(f.app), "a directory below it": filepath.Dir(file)}[where], where == "its parent"
			windowsInstallAllowOthers(t, directory)
			raw, err := installReadPayload(f.app, file, 100)
			if ok && (err != nil || string(raw) != "real") || !ok && (!errors.Is(err, errInstallParent) || raw != nil) {
				t.Fatalf("read = %q, %v, want accepted = %v", raw, err, ok)
			}
		})
	}
}

// Who may own what the installer made, by well-known SID: the user, Administrators and SYSTEM; not another user, another group,
// TrustedInstaller or CREATOR OWNER. A name never decides.
func TestWindowsInstallOwnerSIDs(t *testing.T) {
	me, err := winsec.CurrentSID()
	if err != nil {
		t.Fatal(err)
	}
	sid := func(text string) *windows.SID {
		t.Helper()
		value, err := windows.StringToSid(text)
		if err != nil {
			t.Fatal(err)
		}
		return value
	}
	for name, test := range map[string]struct {
		owner *windows.SID
		ok    bool
	}{
		"the user":            {me, true},
		"Administrators":      {sid("S-1-5-32-544"), true},
		"SYSTEM":              {sid("S-1-5-18"), true},
		"another user":        {sid("S-1-5-21-1-2-3-1001"), false},
		"Users":               {sid("S-1-5-32-545"), false},
		"Authenticated Users": {sid("S-1-5-11"), false},
		"Everyone":            {sid("S-1-1-0"), false},
		"TrustedInstaller":    {sid("S-1-5-80-956008885-3418522649-1831038044-1853292631-2271478464"), false},
		"CREATOR OWNER":       {sid("S-1-3-0"), false},
		"LOCAL SERVICE":       {sid("S-1-5-19"), false},
		"no owner":            {nil, false},
	} {
		if installOwnerSID(test.owner, me) != test.ok {
			t.Errorf("%s: %v, want %v", name, !test.ok, test.ok)
		}
	}
}

// What the installed files look like to the check when an elevated install made them: the install directory is owned by
// Administrators. Setting that owner needs the right to give it, which an elevated administrator has; another account does
// not, and the case is covered above on plain values.
func TestWindowsInstallAdministratorsOwnedInstallation(t *testing.T) {
	f := windowsInstallSetup(t)
	windowsInstallPrograms(t, f.app)
	administrators, err := windows.StringToSid("S-1-5-32-544")
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{filepath.Join(f.app, "agent-heavy.exe"), f.app} {
		if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION, administrators, nil, nil, nil); err != nil {
			t.Skipf("this account cannot give Administrators the ownership: %v", err)
		}
	}
	if raw, err := installReadPayload(f.app, filepath.Join(f.app, "agent-heavy.exe"), 100); err != nil || string(raw) != "MZ agent-heavy.exe" {
		t.Fatalf("read = %q, %v", raw, err)
	}
	if report := installPreflight(f.app); len(report.Issues) != 0 {
		t.Fatalf("an installation Administrators own reports %+v", report.Issues)
	}
	// Owning it is not enough: a right for anyone else to write what Administrators own is still refused.
	if err := wintest.SetMode(filepath.Join(f.app, "agent-heavy.exe"), 0o666); err != nil {
		t.Fatal(err)
	}
	if _, err := installReadPayload(f.app, filepath.Join(f.app, "agent-heavy.exe"), 100); !errors.Is(err, errInstallFile) {
		t.Fatalf("a writable file Administrators own: %v", err)
	}
}

// What the kernel answers to an open under a directory that became a junction reads as the reparse refusal.
func TestWindowsInstallOpenFailureWords(t *testing.T) {
	for _, kernel := range []error{windows.ERROR_CANT_RESOLVE_FILENAME, &fs.PathError{Op: "open", Path: "x", Err: windows.ERROR_CANT_RESOLVE_FILENAME}, &fs.PathError{Op: "open", Path: "x", Err: winsec.ErrReparse}, errIntegrationReparse} {
		if installOpenFailure(kernel) != errInstallReparse {
			t.Errorf("%v is not worded as the reparse refusal", kernel)
		}
	}
	if err := installOpenFailure(windows.ERROR_ACCESS_DENIED); err != windows.ERROR_ACCESS_DENIED {
		t.Errorf("another error changed: %v", err)
	}
	if installAction("reveal").Title != "Show affected file" || installAction("download-release").Title != "Download current release" {
		t.Error("an action lost its title")
	}
}
