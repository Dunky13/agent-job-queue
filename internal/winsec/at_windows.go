//go:build windows

package winsec

import (
	"errors"
	"io/fs"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

// ErrReparse is what OpenAt returns for an object that is a reparse point of any kind. ErrDeletePending is what it returns
// for a name whose deletion is waiting for the last handle to close.
var (
	ErrReparse       = errReparse
	ErrDeletePending = errors.New("deletion is pending")
)

const (
	// fileCreated is the IO_STATUS_BLOCK information value of NtCreateFile for an object it made.
	fileCreated = 2
	// fileRenameInformationEx is the FILE_INFORMATION_CLASS of FILE_RENAME_INFORMATION_EX.
	fileRenameInformationEx = 65
)

// ntError turns the NTSTATUS an Nt call returns into the Win32 error the rest of the code tests with errors.Is.
func ntError(err error) error {
	if status, ok := err.(windows.NTStatus); ok {
		if status == windows.STATUS_DELETE_PENDING {
			return ErrDeletePending
		}
		return status.Errno()
	}
	return err
}

// OpenAt opens or creates one child of the directory handle parent, resolved by the kernel inside that directory and
// never by a path: no name above it is looked up again. name is one component, or empty for the directory itself, which
// reopens it with other access. options is FILE_DIRECTORY_FILE for a directory and 0 for anything else; disposition is
// FILE_OPEN, FILE_CREATE or FILE_OPEN_IF. It never follows a reparse point (FILE_OPEN_REPARSE_POINT opens a link itself)
// and refuses any object that is one with ErrReparse. An object it creates gets the owner-only descriptor, inheritable
// for a directory. created says the object did not exist.
func OpenAt(parent windows.Handle, name string, options, disposition, access, share uint32) (handle windows.Handle, created bool, err error) {
	if strings.ContainsAny(name, `\/:`) {
		return 0, false, &fs.PathError{Op: "open", Path: name, Err: errors.New("not a single name")}
	}
	object := &windows.NTUnicodeString{}
	if name != "" {
		if object, err = windows.NewNTUnicodeString(name); err != nil {
			return 0, false, &fs.PathError{Op: "open", Path: name, Err: err}
		}
	}
	sd, err := descriptor(options&windows.FILE_DIRECTORY_FILE != 0, "FA")
	if err != nil {
		return 0, false, err
	}
	attributes := &windows.OBJECT_ATTRIBUTES{RootDirectory: parent, ObjectName: object, Attributes: windows.OBJ_CASE_INSENSITIVE, SecurityDescriptor: sd}
	attributes.Length = uint32(unsafe.Sizeof(*attributes))
	var status windows.IO_STATUS_BLOCK
	if err = windows.NtCreateFile(&handle, access|windows.SYNCHRONIZE|windows.FILE_READ_ATTRIBUTES, attributes, &status, nil, 0, share, disposition, options|windows.FILE_OPEN_REPARSE_POINT|windows.FILE_OPEN_FOR_BACKUP_INTENT|windows.FILE_SYNCHRONOUS_IO_NONALERT, 0, 0); err != nil {
		return 0, false, &fs.PathError{Op: "open", Path: name, Err: ntError(err)}
	}
	var data windows.ByHandleFileInformation
	if err = windows.GetFileInformationByHandle(handle, &data); err == nil && data.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		err = errReparse
	}
	if err != nil {
		windows.CloseHandle(handle)
		return 0, false, &fs.PathError{Op: "open", Path: name, Err: err}
	}
	return handle, status.Information == fileCreated, nil
}

// ReplaceAt renames the file open as handle (which needs DELETE access) to name in the directory root, replacing any file
// there, with POSIX semantics. The destination is resolved inside the directory handle, so no path is looked up. A volume
// that refuses is an error: there is no fallback to a rename by path.
func ReplaceAt(handle, root windows.Handle, name string) error {
	unit, err := windows.UTF16FromString(name)
	if err != nil || strings.ContainsAny(name, `\/:`) {
		return &fs.PathError{Op: "rename", Path: name, Err: errors.New("not a single name")}
	}
	size := int(unsafe.Offsetof(renameInfoEx{}.FileName)) + len(unit)*2
	buffer := make([]byte, size)
	info := (*renameInfoEx)(unsafe.Pointer(&buffer[0]))
	info.Flags = windows.FILE_RENAME_REPLACE_IF_EXISTS | windows.FILE_RENAME_POSIX_SEMANTICS
	info.RootDirectory = root
	info.FileNameLength = uint32((len(unit) - 1) * 2)
	copy(unsafe.Slice((*uint16)(unsafe.Pointer(&buffer[unsafe.Offsetof(renameInfoEx{}.FileName)])), len(unit)), unit)
	for attempt := 0; ; attempt++ {
		var status windows.IO_STATUS_BLOCK
		err = ntError(windows.NtSetInformationFile(handle, &status, &buffer[0], uint32(size), fileRenameInformationEx))
		if err == nil {
			return nil
		}
		// A sharing violation or an access denied while the target's old file is still released clears by itself, as in Replace.
		if attempt == replaceAttempts || !retryable(err) {
			return &fs.PathError{Op: "rename", Path: name, Err: err}
		}
		pause()
	}
}

// DeleteChildAt deletes the directory called name in the directory handle parent, by its handle, if same approves the
// object that was opened (the caller compares its identity). A reparse point is opened as itself, so a directory that
// became a junction goes and its target is untouched. The parent's sharing must allow the opener's.
func DeleteChildAt(parent windows.Handle, name string, same func(windows.Handle) error) error {
	object, err := windows.NewNTUnicodeString(name)
	if err != nil || strings.ContainsAny(name, `\/:`) {
		return &fs.PathError{Op: "delete", Path: name, Err: errors.New("not a single name")}
	}
	attributes := &windows.OBJECT_ATTRIBUTES{RootDirectory: parent, ObjectName: object, Attributes: windows.OBJ_CASE_INSENSITIVE}
	attributes.Length = uint32(unsafe.Sizeof(*attributes))
	var handle windows.Handle
	var status windows.IO_STATUS_BLOCK
	if err = windows.NtCreateFile(&handle, windows.DELETE|windows.FILE_READ_ATTRIBUTES|windows.READ_CONTROL|windows.SYNCHRONIZE, attributes, &status, nil, 0, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, windows.FILE_OPEN, windows.FILE_DIRECTORY_FILE|windows.FILE_OPEN_REPARSE_POINT|windows.FILE_OPEN_FOR_BACKUP_INTENT|windows.FILE_SYNCHRONOUS_IO_NONALERT, 0, 0); err != nil {
		return &fs.PathError{Op: "delete", Path: name, Err: ntError(err)}
	}
	defer windows.CloseHandle(handle)
	if err = same(handle); err != nil {
		return &fs.PathError{Op: "delete", Path: name, Err: err}
	}
	return DeleteHandle(handle)
}

// DeleteHandle deletes the file or empty directory open as handle (which needs DELETE access) by its handle, with POSIX
// semantics: no name is looked up, and the name is gone for good once the last handle to it closes (Windows can still show it as delete-pending until then).
func DeleteHandle(handle windows.Handle) error {
	flags := uint32(windows.FILE_DISPOSITION_DELETE | windows.FILE_DISPOSITION_POSIX_SEMANTICS)
	return windows.SetFileInformationByHandle(handle, windows.FileDispositionInfoEx, (*byte)(unsafe.Pointer(&flags)), uint32(unsafe.Sizeof(flags)))
}
