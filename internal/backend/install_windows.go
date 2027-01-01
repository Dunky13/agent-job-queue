//go:build windows

package backend

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"golang.org/x/sys/windows"

	"github.com/Dunky13/agent-job-queue/internal/winsec"
)

// What `agent-heavy install` is on Windows (ADR 0015). The per-user Inno Setup installer puts the files in place; Go does
// not copy or register anything. This reads: it says whether the installation in the one place the installer uses is
// sound, so a shell never has to decide that itself (ADR 0014, "Shells render, Go decides"). Where the Unix installer
// starts and stops services, Windows has none to register: the app starts `supervise` itself, and a holder that the
// installer's rename left behind is classified by installWindowsHolderState, which `setup next` calls (setup_next_windows.go).

// installReadInfo reads the installed build identity through a handle. The Windows installer writes no build-info.json, so
// this only serves what a test or a manual install put under the data directory.
func installReadInfo(filename string) (BuildInfo, error) {
	file, err := openPrivate(filename, openReadNoFollow)
	if err != nil {
		return BuildInfo{}, err
	}
	defer file.Close()
	info, err := fstat(file)
	if err != nil {
		return BuildInfo{}, err
	}
	// Owned by the user and writable by nobody else, as the Unix reader requires.
	if !fileOwned(info, false) || linkCount(info) != 1 {
		return BuildInfo{}, errors.New("build-info.json is not a private file of this user")
	}
	raw, err := io.ReadAll(io.LimitReader(file, 16385))
	if err != nil {
		return BuildInfo{}, err
	}
	if len(raw) > 16384 {
		return BuildInfo{}, errors.New("build-info.json exceeds its size limit")
	}
	return ValidateBuildInfo(raw)
}

// installApp is the installer's directory under the user's local application data folder: DefaultDirName in
// windows/installer/AgentQueue.iss.
var installApp = filepath.Join("Programs", "Agent Queue")

// installProfileError says the folders the location is made from could not be established. That is no fault of the
// installation, so the preflight reports it as its own issue, with no recovery that would not help.
type installProfileError struct{ error }

// installRealPath is the path a directory really has: resolved once through its handle, so a junction or a symbolic link anywhere above it (a moved profile, a
// Local AppData folder on another drive) is replaced by the folders it leads to, and spelled the way the file system spells it. The walk then checks that real chain,
// owner and write access of every folder in it, and refuses any reparse point it meets there. A network path is never resolved.
func installRealPath(path string) (string, error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return "", err
	}
	handle, err := windows.CreateFile(name, windows.FILE_READ_ATTRIBUTES, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return "", err
	}
	defer windows.CloseHandle(handle)
	buffer := make([]uint16, windows.MAX_LONG_PATH)
	length, err := windows.GetFinalPathNameByHandle(handle, &buffer[0], uint32(len(buffer)), 0 /* FILE_NAME_NORMALIZED */)
	if err != nil {
		return "", err
	}
	if int(length) > len(buffer) {
		return "", errors.New("the path is too long to resolve")
	}
	final := windows.UTF16ToString(buffer[:length])
	switch {
	case strings.HasPrefix(final, `\\?\UNC\`):
		return "", errors.New("a network path is not an installation")
	case strings.HasPrefix(final, `\\?\`) && len(final) > 6 && final[5] == ':':
		return final[4:], nil
	}
	return "", errors.New("the path has no drive")
}

// installResolve is installRealPath, or the path itself when it cannot be resolved (it is not there, or not ours to read): such a path is then compared as it is
// written, and a name that is not there matches nothing that is.
func installResolve(path string) string {
	if real, err := installRealPath(path); err == nil {
		return real
	}
	return path
}

// installLocal is the local application data folder as it is spelled: the known folder, never an environment variable (a test binary names a profile with
// AGENT_HEAVY_TEST_HOME; testing.Testing is false in every release binary).
func installLocal(home string) (string, error) {
	if home == "" {
		return "", installProfileError{errors.New("Your profile folder cannot be found, so the installation cannot be verified")}
	}
	if testing.Testing() && os.Getenv("AGENT_HEAVY_TEST_HOME") != "" {
		return filepath.Join(home, "AppData", "Local"), nil
	}
	local, err := winsec.LocalAppData()
	if err != nil {
		return "", installProfileError{fmt.Errorf("Your local application data folder cannot be read, so the installation cannot be verified: %w", err)}
	}
	return local, nil
}

// installLocation is the one directory the installer's default places the app in. The local application data folder is
// the known folder, never an environment variable. It is resolved once to the folder it really is, so a profile or a Local AppData folder that
// was moved (to another drive, behind a junction) is the same installation Inno installs into, and the walk checks that real chain: it need not lie
// inside the profile, which anchors the walk where the install is under it and otherwise the first folder the user owns. A test binary names a profile
// with AGENT_HEAVY_TEST_HOME; testing.Testing is false in every release binary.
func installLocation(home string) (string, error) {
	local, err := installLocal(home)
	if err != nil {
		return "", err
	}
	real, err := installRealPath(local)
	if err != nil {
		return "", installProfileError{fmt.Errorf("Your local application data folder cannot be read, so the installation cannot be verified: %w", err)}
	}
	// The installer's folder as it really is, when it is there: a junction at Programs or at Agent Queue itself leads to where the programs are, and the running image's
	// folder is that one. A folder that is not there yet is the folder it would have.
	return installResolve(filepath.Join(real, installApp)), nil
}

// installReachedThrough checks the folders that hold a junction on the way to the installer's folder, as they are spelled (the known folder's spelling and the app's own):
// the walk checks the real chain, so what holds the link to it gets the rule for a folder above the install, that nobody else may be able to replace what is in it. A path
// with no junction on it has nothing to check here.
func installReachedThrough(paths ...string) (writeOnly bool, err error) {
	for _, path := range paths {
		volume, parts, partsErr := integrationPathParts(path)
		if partsErr != nil {
			continue
		}
		current := volume + `\`
		for _, part := range parts {
			parent := current
			current = filepath.Join(current, part)
			name, nameErr := windows.UTF16PtrFromString(current)
			if nameErr != nil {
				return false, nameErr
			}
			attributes, attributesErr := windows.GetFileAttributes(name)
			if attributesErr != nil {
				break // not there (yet): nothing below it can be a junction
			}
			if attributes&windows.FILE_ATTRIBUTE_REPARSE_POINT == 0 {
				continue
			}
			// The folder that holds it may itself be reached through another junction (Programs, and Agent Queue inside its target): it is opened as what it really is.
			holding := parent
			if real, err := installRealPath(parent); err == nil {
				holding = real
			}
			holder, identity, err := integrationOpenDirectory(holding, 0, integrationShareAll)
			if err != nil {
				return false, fmt.Errorf("Cannot inspect the folder that holds %s: %w", part, err)
			}
			_ = holder.Close()
			if err := installDirectorySafe(identity, false, false); err != nil {
				// Write access on it is all the start passes over; an owner who may not own it is not.
				return identity.directory && identity.trustedOwner, fmt.Errorf("Agent Queue is reached through %s, in a folder others can change: %w", part, err)
			}
		}
	}
	return false, nil
}

// installUnder says child is a name inside parent, compared the way the file system does.
func installUnder(parent, child string) bool {
	return len(child) > len(parent) && child[len(parent)] == filepath.Separator && samePath(child[:len(parent)], parent)
}

func installValidateAppPath(home, app string) error {
	location, err := installLocation(home)
	if err != nil {
		return err
	}
	// The folder is compared as what it really is, so the installer's folder reached through a junction is the installer's folder; a name that cannot be
	// resolved is compared as written.
	// A plain drive path only: an extended or network spelling of the folder is the folder, but not a path the installer or the app ever uses.
	if !integrationValidPath(app) || filepath.Clean(app) != app || strings.HasPrefix(app, `\\`) || !samePath(installResolve(app), location) {
		return errors.New("Uninstall Agent Queue, then run its installer again")
	}
	return nil
}

var (
	errInstallReparse = errors.New("Installer payload path crosses a symbolic link, junction or other reparse point")
	errInstallParent  = errors.New("Installer payload has unsafe parent ownership or permissions")
	errInstallFile    = errors.New("Installer payload has unsafe ownership, permissions, or file type")
)

// installOwnerSID says who may own what the installer put in the install folder: the user, whose token a normal install
// runs with, and Administrators or SYSTEM, which own what an elevated install creates (the elevated token's default owner
// is the Administrators group). It is the Windows form of the Unix rule that accepts root. Well-known SIDs, never names;
// TrustedInstaller and CREATOR OWNER are not owners of anything the installer makes.
func installOwnerSID(owner, me *windows.SID) bool {
	return owner != nil && (owner.Equals(me) || owner.IsWellKnown(windows.WinBuiltinAdministratorsSid) || owner.IsWellKnown(windows.WinLocalSystemSid))
}

// installDirectorySafe is the Unix rule for one directory of the path. A directory above the install location may belong
// to the user, SYSTEM, Administrators or TrustedInstaller and must give no one else a right to replace what exists (strict,
// below the profile, no right to write at all). Inside it, every directory belongs to the user, Administrators or SYSTEM
// (installOwnerSID) and, below the profile, nobody else may write it: that is the rule for the last directory of the
// agent integration with the owner widened as above.
func installDirectorySafe(directory integrationIdentity, strict, inside bool) error {
	if !inside {
		if integrationDirectorySafe(directory, strict, false) != nil {
			return errInstallParent
		}
		return nil
	}
	if !directory.directory || !strict || !directory.installOwner || directory.writable || directory.foreignWrite {
		return errInstallParent
	}
	return nil
}

// installFileSafe is the Unix rule for one file: regular, owned by the user, Administrators or SYSTEM (installOwnerSID),
// unlinked elsewhere, and not changeable by anyone else (winsec reads SYSTEM and Administrators as readers only).
func installFileSafe(file integrationIdentity) error {
	if !file.regular || !file.installOwner || file.links != 1 || file.writable {
		return errInstallFile
	}
	return nil
}

// installOpenFailure words what the kernel's refusals to open a child mean here.
func installOpenFailure(err error) error {
	switch {
	case errors.Is(err, winsec.ErrReparse), errors.Is(err, errIntegrationReparse), errors.Is(err, windows.ERROR_CANT_RESOLVE_FILENAME):
		// The last is what the kernel answers to an open under a held directory that has become a junction.
		return errInstallReparse
	case errors.Is(err, winsec.ErrDeletePending):
		return errors.New("Installer payload is being deleted")
	}
	return err
}

// Test seams: installSettled runs once a directory of the walk has been checked, before the next one is opened, and
// installOpening runs once the walk is done, before the file is opened inside its last directory, and installOpened once the
// preflight holds it open.
var (
	installSettled func(path string)
	installOpening func()
	installOpened  func()
)

// installWalk pins every directory from the drive root down to the one that holds filename, which must be inside root.
// Each handle lists but does not share delete, so no directory of the path can be renamed or replaced while the value is
// open, and every child is opened relative to its parent's handle by the kernel, never by a path: no name is looked up
// twice, and none is followed when it is a reparse point. The trust anchor is the profile, as in the agent integration.
func installWalk(root, filename string) (*integrationDirectory, error) {
	return installWalkNoting(root, filename, nil)
}

// installWalkNoting is installWalk that, when noted is not nil, does not stop at a folder above the install folder that others may write or replace: it says so in noted and
// goes on to check the install folder and the file, which are refused for it as ever. Only that fault is passed over: a folder above that is not a directory, or is owned by
// someone who may not own one, still stops the walk, and so does a reparse point anywhere in it.
func installWalkNoting(root, filename string, noted *[]string) (*integrationDirectory, error) {
	if !integrationValidPath(root) || filepath.Clean(root) != root || !integrationValidPath(filename) || filepath.Clean(filename) != filename || !installUnder(root, filename) {
		return nil, errors.New("Installer read escapes its canonical payload boundary")
	}
	volume, parts, err := integrationPathParts(filename)
	if err != nil {
		return nil, errors.New("Installer payload path must be an absolute path of plain names on a drive")
	}
	_, rootParts, err := integrationPathParts(root)
	if err != nil {
		return nil, errors.New("Installer payload path must be an absolute path of plain names on a drive")
	}
	parts = parts[:len(parts)-1]
	home, err := homeDirectory()
	if err != nil {
		return nil, err
	}
	// A profile folder that is a junction is the profile all the same: it is resolved to where it is, and the install folder is compared with that. A home that cannot be
	// opened anchors nothing, and the first folder the user owns does (as for an install outside the profile).
	if real, err := installRealPath(home); err == nil {
		home = real
	}
	var homeIdentity integrationIdentity
	haveHome := false
	if probe, identity, err := integrationOpenDirectory(home, 0, integrationShareAll); err == nil {
		_ = probe.Close()
		homeIdentity, haveHome = identity, true
	}
	directory := &integrationDirectory{path: filepath.Dir(filename)}
	fail := func(err error) (*integrationDirectory, error) {
		_ = directory.Close()
		return nil, installOpenFailure(err)
	}
	underHome, anchored := haveHome && installUnder(home, directory.path), false
	check := func(identity integrationIdentity, inside bool, name string) error {
		anchored = anchored || (haveHome && identity.volume == homeIdentity.volume && identity.id == homeIdentity.id) || (!underHome && identity.owned)
		err := installDirectorySafe(identity, anchored, inside)
		if err != nil && noted != nil && !inside && errors.Is(err, errInstallParent) && identity.directory && identity.trustedOwner {
			if note := fmt.Sprintf("others can write or replace %s, which holds Agent Queue's folder", name); !slices.Contains(*noted, note) {
				*noted = append(*noted, note)
			}
			return nil
		}
		return err
	}
	top, identity, err := integrationOpenDirectory(volume+`\`, windows.FILE_LIST_DIRECTORY, integrationShareWrite)
	if err != nil {
		return nil, installOpenFailure(err)
	}
	directory.chain = append(directory.chain, top)
	if err := check(identity, false, volume+`\`); err != nil {
		return fail(err)
	}
	current := volume + `\`
	for index, part := range parts {
		current = filepath.Join(current, part)
		handle, _, err := winsec.OpenAt(windows.Handle(directory.chain[len(directory.chain)-1].Fd()), part, windows.FILE_DIRECTORY_FILE, windows.FILE_OPEN, windows.FILE_LIST_DIRECTORY|integrationStatAccess, integrationShareWrite)
		if err != nil {
			return fail(err)
		}
		file := os.NewFile(uintptr(handle), current)
		directory.chain = append(directory.chain, file)
		if err := directory.stillDirectory(); err != nil {
			return fail(err)
		}
		if identity, err = integrationInspect(file); err != nil {
			return fail(fmt.Errorf("Installer payload could not be inspected: %w", err))
		}
		if err := check(identity, index >= len(rootParts)-1, current); err != nil {
			return fail(err)
		}
		if installSettled != nil {
			installSettled(current)
		}
	}
	// The last directory is an empty one that another handle may have turned into a junction since it was checked.
	if err := directory.stillDirectory(); err != nil {
		return fail(err)
	}
	return directory, nil
}

// installPayloadParent returns the pinned directory that holds filename, with every directory above it checked. Only
// that directory stays open, as on Unix: the others served to establish it.
func installPayloadParent(root, filename string) (*os.File, error) {
	directory, err := installWalk(root, filename)
	if err != nil {
		return nil, err
	}
	last := len(directory.chain) - 1
	for _, file := range directory.chain[:last] {
		_ = file.Close()
	}
	return directory.chain[last], nil
}

// installShare is what the payload read lets others do meanwhile: read it, and rename or delete it (the installer's rename
// before it copies must never wait on this). Nobody can write it while it is open, so the read is of one version.
const installShare = windows.FILE_SHARE_READ | windows.FILE_SHARE_DELETE

// installOpenPayload opens name inside the pinned directory and refuses anything but a sound regular file of at most limit
// bytes. The file is read by the handle, never by its name again.
func installOpenPayload(directory *integrationDirectory, name string, limit int64, access uint32) (*os.File, integrationIdentity, error) {
	if installOpening != nil {
		installOpening()
	}
	handle, _, err := winsec.OpenAt(windows.Handle(directory.chain[len(directory.chain)-1].Fd()), name, 0, windows.FILE_OPEN, access|integrationStatAccess, installShare)
	if err != nil {
		return nil, integrationIdentity{}, installOpenFailure(err)
	}
	file := os.NewFile(uintptr(handle), name)
	identity, err := integrationInspect(file)
	if err == nil {
		err = installFileSafe(identity)
	} else {
		err = fmt.Errorf("Installer payload could not be inspected: %w", err)
	}
	if err == nil && identity.size > limit {
		err = errors.New("Installer payload exceeds its size limit")
	}
	if err != nil {
		_ = file.Close()
		return nil, integrationIdentity{}, err
	}
	return file, identity, nil
}

func installReadPayload(root, filename string, limit int64) ([]byte, error) {
	directory, err := installWalk(root, filename)
	if err != nil {
		return nil, err
	}
	defer directory.Close()
	file, before, err := installOpenPayload(directory, filepath.Base(filename), limit, windows.FILE_READ_DATA)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, errors.New("Installer payload exceeds its size limit")
	}
	after, err := integrationInspect(file)
	if err != nil {
		return nil, err
	}
	if before != after {
		return nil, errors.New("Installer payload changed during inspection")
	}
	if err := directory.stillDirectory(); err != nil {
		return nil, installOpenFailure(err)
	}
	return data, nil
}

// installAction names the recoveries Windows has: none changes anything, because the installer owns the files.
func installAction(id string) installRecoveryAction {
	return map[string]installRecoveryAction{
		"reveal":           {ID: "reveal", Title: "Show affected file"},
		"download-release": {ID: "download-release", Title: "Download current release"},
	}[id]
}

// installPreflight reports what is wrong with the installation in app, and reads nothing else: where it is, and whether
// each of the three programs the app starts is a sound file there.
func installPreflight(app string) installPreflightReport {
	report, _ := installPreflightNoting(app, false)
	return report
}

// installPreflightForStart is the installation check as the start of the helpers reads it: the same check, except that a folder above the install folder that others may write
// or replace (the root of a data drive, whose default access list gives Authenticated Users Modify, or a folder above a moved Local AppData) does not stop anything. It is said
// in the notes, and `install --preflight` reports it as it always did. What is wrong with the install folder or its files, and a junction inside it, is still refused.
func installPreflightForStart(app string) (installPreflightReport, []string) {
	return installPreflightNoting(app, true)
}

func installPreflightNoting(app string, forStart bool) (installPreflightReport, []string) {
	home, err := homeDirectory()
	if err != nil {
		err = installProfileError{fmt.Errorf("Your profile folder cannot be read, so the installation cannot be verified: %w", err)}
	} else {
		err = installValidateAppPath(home, app)
	}
	var notes []string
	var noted *[]string
	if forStart {
		noted = &notes
	}
	report := installReportNoting(app, err, noted)
	if err == nil {
		if local, localErr := installLocal(home); localErr == nil {
			if writeOnly, through := installReachedThrough(app, filepath.Join(local, installApp)); through != nil {
				if forStart && writeOnly {
					notes = append(notes, through.Error())
				} else {
					report.add("app-location", "Agent Queue is reached through a folder others can change", through.Error(), app, "download-release")
				}
			}
		}
	}
	return report, notes
}

// installReport is the report for app, given what the location check said.
func installReport(app string, location error) installPreflightReport {
	return installReportNoting(app, location, nil)
}

func installReportNoting(app string, location error, noted *[]string) installPreflightReport {
	report := installPreflightReport{SchemaVersion: 1, Issues: []installPreflightIssue{}}
	var profile installProfileError
	switch {
	case errors.As(location, &profile):
		// Fail closed, but not "reinstall": a download would not give the account its folders back.
		report.add("profile-folder", "Agent Queue cannot read your profile folders", location.Error(), "")
		return report
	case location != nil:
		report.add("app-location", "Agent Queue is not where its installer puts it", location.Error(), app, "download-release")
		return report
	}
	chain := installWindowsChain(app)
	// The walk checks the folder as it really is (see installRealPath), whichever way the app reached it; what is said of a file keeps the spelling it was given.
	real := installResolve(app)
	for _, filename := range []string{chain.app, chain.heavy, chain.remote} {
		if err := installInspectPayloadNoting(real, filepath.Join(real, filepath.Base(filename)), noted); err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				// A program that is not there is said so, with its name; the system's own error is not something to tell a person. The recoveries are the same as for one that is there and unsound.
				report.add("app-file", "Agent Queue is missing a file", filepath.Base(filename)+" is missing from the install folder. Run the installer again to put it back.", filename, "download-release", "reveal")
				continue
			}
			report.add("app-file", "Agent Queue has a file that cannot be verified", filepath.Base(filename)+": "+err.Error(), filename, "download-release", "reveal")
		}
	}
	return report
}

func installInspectPayload(root, filename string) error {
	return installInspectPayloadNoting(root, filename, nil)
}

func installInspectPayloadNoting(root, filename string, noted *[]string) error {
	directory, err := installWalkNoting(root, filename, noted)
	if err != nil {
		return err
	}
	defer directory.Close()
	file, _, err := installOpenPayload(directory, filepath.Base(filename), maxArchiveBytes, 0)
	if err != nil {
		return err
	}
	if installOpened != nil {
		installOpened()
	}
	if err := file.Close(); err != nil {
		return err
	}
	if err := directory.stillDirectory(); err != nil {
		return installOpenFailure(err)
	}
	return nil
}

// InstallMain is `agent-heavy install --app-dir ABSOLUTE_INSTALL_DIRECTORY --preflight --json`. It prints the report and
// exits 0 whatever it finds, as the Unix preflight does; every other command line is a usage error.
func InstallMain(args []string) int {
	if len(args) != 4 || args[0] != "--app-dir" || args[2] != "--preflight" || args[3] != "--json" || !integrationValidPath(args[1]) || filepath.Clean(args[1]) != args[1] {
		fmt.Fprintln(os.Stderr, usageError("Usage: agent-heavy install --app-dir ABSOLUTE_INSTALL_DIRECTORY --preflight --json"))
		return exitUsage
	}
	if err := installWritePreflight(installPreflight(args[1])); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return 0
}
