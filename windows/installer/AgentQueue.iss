; The per-user installer of Agent Queue for Windows (ADR 0015). Compile it with
; scripts/build-windows-installer.ps1, which passes Version, Publish and OutputDir.
;
; No administrator rights: PrivilegesRequired=lowest, files under %LocalAppData%\Programs, the user's own PATH.
; Windows cannot overwrite or delete a running executable but can rename one, so before it copies anything the
; [Code] section renames agent-heavy.exe and agent-remote.exe to <name>.old-<UTC stamp><digits>.exe, in use or not. Processes
; that run them (an `agent-heavy run` in an agent's terminal, the workers of running jobs) keep their images and so
; keep their jobs. Inno's rollback undoes only what it logged, and these renames are not logged, so the [Code]
; section renames them back itself when the install does not finish. An installer killed outright runs no code; the next
; install, or the app before it starts the helpers (OldImages.Restore), renames the newest image back instead of deleting it.

#ifndef Version
  #define Version "0.0.0"
#endif
#ifndef Publish
  #error Publish must name the directory that holds the published app and both helpers.
#endif
#ifndef Suffix
  #define Suffix ""
#endif
#ifndef OutputDir
  #define OutputDir "..\..\dist"
#endif

[Setup]
AppId={{F055AFBC-531D-4541-9AB7-5F2808CFAD59}
AppName=Agent Queue
AppVersion={#Version}
AppPublisher=Marc Went
DefaultDirName={localappdata}\Programs\Agent Queue
DisableProgramGroupPage=yes
; One fixed per-user folder (ADR 0015), enforced three ways because each alone leaves a door open: the folder page is not
; shown (DisableDirPage), a previous install's folder is not reused (UsePreviousAppDir; a pre-release user who chose another
; folder is offered the default), and PrepareToInstall refuses any other folder, which is the only part that also covers
; /DIR= (winget's --location is passed to Inno as /DIR=, and Inno honours it with the page hidden), silent runs included.
; So the recorded InstallLocation equals DefaultDirName, and the app's start at sign-in and Go's installation check
; (`agent-heavy install --preflight`) agree without either reading a user's choice.
DisableDirPage=yes
UsePreviousAppDir=no
PrivilegesRequired=lowest
; Restart Manager would close the open `agent-heavy run` processes and their jobs' callers (ADR 0005). The app quits
; itself through the restart gate and passes its process id instead.
CloseApplications=no
RestartApplications=no
ArchitecturesAllowed=x64compatible
ArchitecturesInstallIn64BitMode=x64compatible
MinVersion=10.0.17763
ChangesEnvironment=yes
OutputDir={#OutputDir}
OutputBaseFilename=Agent-Queue-Setup-{#Version}-x64{#Suffix}
#ifdef Signed
; ISCC runs the named tool on the installer and on the uninstaller it embeds (scripts/sign-windows.ps1 through /S).
SignTool=aqsign
SignedUninstaller=yes
#endif
Compression=lzma2
SolidCompression=yes
WizardStyle=modern
UninstallDisplayName=Agent Queue
UninstallDisplayIcon={app}\AgentQueue.exe

[Files]
Source: "{#Publish}\*"; DestDir: "{app}"; Excludes: "*.pdb"; Flags: ignoreversion recursesubdirs createallsubdirs

[Icons]
Name: "{autoprograms}\Agent Queue"; Filename: "{app}\AgentQueue.exe"

[Registry]
; The helpers' directory is on the user's PATH, so `agent-heavy` works in any terminal the user opens next.
Root: HKCU; Subkey: "Environment"; ValueType: expandsz; ValueName: "Path"; ValueData: "{olddata};{app}"; Check: NeedsAddPath(ExpandConstant('{app}')) and PathHasEntries
Root: HKCU; Subkey: "Environment"; ValueType: expandsz; ValueName: "Path"; ValueData: "{app}"; Check: NeedsAddPath(ExpandConstant('{app}')) and not PathHasEntries

[Run]
; An update runs silently and still relaunches the app; /NoLaunch (bare, or =1) is for scripted installs.
Filename: "{app}\AgentQueue.exe"; Description: "Launch Agent Queue"; Flags: nowait postinstall runasoriginaluser; Check: LaunchAfterInstall

[UninstallDelete]
; Images the installer renamed while their processes ran, and that nothing runs any more.
Type: files; Name: "{app}\agent-heavy.old-*.exe"
Type: files; Name: "{app}\agent-remote.old-*.exe"

[Code]
const
  InstallerMutexName = 'Local\AgentQueue.Installer';
  MutexWaitMilliseconds = 10000;
  SYNCHRONIZE = $00100000;
  WAIT_OBJECT_0 = 0;
  WAIT_ABANDONED = $80;
  DefaultWaitSeconds = 60;
  MaxWaitSeconds = 86400;
  ERROR_ACCESS_DENIED = 5;
  ERROR_SHARING_VIOLATION = 32;
  // About two seconds in all, the budget of winsec.Replace and of Go's cmd/go (internal/robustio) for the same failure.
  MoveRetries = 40;
  MovePauseMilliseconds = 50;
  // CreateFileW and the attributes the in-use check reads. The probe asks for DELETE and shares everything, so closing it is no write
  // for a scanner to look at, and it is refused only for what would refuse the deletion: a running image or a handle that does not
  // share delete.
  ACCESS_PROBE = $00010080; // DELETE and FILE_READ_ATTRIBUTES
  // Opening a program or a library for writing is what Windows refuses while a process runs or has loaded it. Opening it for DELETE is not
  // refused (CI showed the delete fail afterwards, error 5), so a program is probed both ways.
  ACCESS_WRITE_DATA = $00000002; // FILE_WRITE_DATA
  SHARE_ALL = 7;
  OPEN_EXISTING = 3;
  ATTRIBUTE_READONLY = 1;
  ATTRIBUTE_REPARSE_POINT = $400;
  ERROR_FILE_NOT_FOUND = 2;
  ERROR_PATH_NOT_FOUND = 3;
  // How long a file that was just freed (the app has quit, its helpers are stopping) may stay in use before it counts as in use:
  // 50 looks at 200 ms, about ten seconds.
  ReleaseLooks = 50;
  CREATE_NO_WINDOW = $08000000;
  ATTRIBUTE_NORMAL = $80;
  // The quit request ends within the time it is given; the process gets this much more to start and to end.
  QuitGraceSeconds = 10;
  ReleasePauseMilliseconds = 200;

type
  TSystemTimeRecord = record
    Year, Month, DayOfWeek, Day, Hour, Minute, Second, Milliseconds: Word;
  end;

// STARTUPINFOW and PROCESS_INFORMATION of a 32-bit process, which Setup and the uninstaller are; every field is 4 bytes but two Word pairs.
type
  TStartupInfoW = record
    cb, lpReserved, lpDesktop, lpTitle, dwX, dwY, dwXSize, dwYSize, dwXCountChars, dwYCountChars, dwFillAttribute, dwFlags: Cardinal;
    wShowWindow, cbReserved2: Word;
    lpReserved2, hStdInput, hStdOutput, hStdError: Cardinal;
  end;
  TProcessInfo = record
    hProcess, hThread, dwProcessId, dwThreadId: Cardinal;
  end;

function CreateMutexW(Attributes: Cardinal; InitialOwner: Boolean; Name: String): Cardinal;
  external 'CreateMutexW@kernel32.dll stdcall';
function OpenProcess(Access: Cardinal; InheritHandle: Boolean; ProcessId: Cardinal): Cardinal;
  external 'OpenProcess@kernel32.dll stdcall';
function WaitForSingleObject(Handle: Cardinal; Milliseconds: Cardinal): Cardinal;
  external 'WaitForSingleObject@kernel32.dll stdcall';
function CloseHandle(Handle: Cardinal): Boolean;
  external 'CloseHandle@kernel32.dll stdcall';
procedure GetSystemTime(var Time: TSystemTimeRecord);
  external 'GetSystemTime@kernel32.dll stdcall';
function CreateFileW(Name: String; Access, Share, Security, Disposition, Flags, Template: Cardinal): Integer;
  external 'CreateFileW@kernel32.dll stdcall';
function SetFileAttributesW(Name: String; Attributes: Cardinal): Integer;
  external 'SetFileAttributesW@kernel32.dll stdcall';
function CreateProcessW(Application, CommandLine: String; ProcessAttributes, ThreadAttributes: Cardinal; InheritHandles: Boolean; CreationFlags, Environment, CurrentDirectory: Cardinal; var Startup: TStartupInfoW; var Info: TProcessInfo): Integer;
  external 'CreateProcessW@kernel32.dll stdcall';
function ReleaseMutex(Handle: Cardinal): Integer;
  external 'ReleaseMutex@kernel32.dll stdcall';
function GetExitCodeProcess(Process: Cardinal; var Code: Cardinal): Integer;
  external 'GetExitCodeProcess@kernel32.dll stdcall';
function TerminateProcess(Process, Code: Cardinal): Integer;
  external 'TerminateProcess@kernel32.dll stdcall';
// Inno's RenameFile and DeleteFile hide the error code, which the retry below needs.
function MoveFileW(Existing, NewName: String): Integer;
  external 'MoveFileW@kernel32.dll stdcall';
function DeleteFileW(Name: String): Integer;
  external 'DeleteFileW@kernel32.dll stdcall';

var
  // The installer's mutex, held until the process ends: that is after the install finished or rolled back.
  InstallerMutex: Cardinal;
  // Each image this installer renamed, and the name it had, in the order they were renamed.
  RenamedFrom: TStringList;
  RenamedTo: TStringList;
  Committed: Boolean;
  // This run asked the app to quit and it did (so it has to be started again if the run stops), and why asking did not help otherwise.
  AppWasQuit: Boolean;
  QuitNote: String;

// LaunchAfterInstall is false for a bare /NoLaunch. {param:NoLaunch} only matches /NoLaunch=value, so the switch the docs and
// scripts pass would have been ignored. /NoLaunch=0 still launches and any other value does not, as before. /WaitForPid and
// /WaitSeconds always carry a value, so {param:} is right for them.
function LaunchAfterInstall: Boolean;
var
  Index: Integer;
  Argument: String;
begin
  Result := True;
  for Index := 1 to ParamCount do begin
    Argument := ParamStr(Index);
    if CompareText(Argument, '/NoLaunch') = 0 then
      Result := False
    else if CompareText(Copy(Argument, 1, 10), '/NoLaunch=') = 0 then
      Result := Copy(Argument, 11, Length(Argument)) = '0';
  end;
  if Result then
    Log('Launching Agent Queue after the install.')
  else
    Log('/NoLaunch was given: Agent Queue is not launched after the install.');
end;

function PathHasEntries: Boolean;
var
  Current: String;
begin
  Result := RegQueryStringValue(HKEY_CURRENT_USER, 'Environment', 'Path', Current) and (Current <> '');
end;

function NeedsAddPath(Directory: String): Boolean;
var
  Current: String;
begin
  if not RegQueryStringValue(HKEY_CURRENT_USER, 'Environment', 'Path', Current) then
    Result := True
  else
    Result := Pos(';' + Uppercase(Directory) + ';', ';' + Uppercase(Current) + ';') = 0;
end;

procedure RemoveFromPath(Directory: String);
var
  Current, Wanted, Rest, Entry, Kept: String;
  Separator: Integer;
begin
  if not RegQueryStringValue(HKEY_CURRENT_USER, 'Environment', 'Path', Current) then
    exit;
  Wanted := Uppercase(Directory);
  Rest := Current;
  Kept := '';
  while Rest <> '' do begin
    Separator := Pos(';', Rest);
    if Separator = 0 then begin
      Entry := Rest;
      Rest := '';
    end else begin
      Entry := Copy(Rest, 1, Separator - 1);
      Rest := Copy(Rest, Separator + 1, Length(Rest));
    end;
    if (Entry <> '') and (Uppercase(Entry) <> Wanted) then begin
      if Kept <> '' then
        Kept := Kept + ';';
      Kept := Kept + Entry;
    end;
  end;
  if Kept <> Current then
    RegWriteExpandStringValue(HKEY_CURRENT_USER, 'Environment', 'Path', Kept);
end;

// WaitForApp waits for the process whose id the app passed. A process that no longer exists has exited.
function WaitForApp(ProcessId: Cardinal; Seconds: Integer): Boolean;
var
  Process: Cardinal;
begin
  Process := OpenProcess(SYNCHRONIZE, False, ProcessId);
  if Process = 0 then begin
    Result := True;
    exit;
  end;
  Result := WaitForSingleObject(Process, Cardinal(Seconds) * 1000) = WAIT_OBJECT_0;
  CloseHandle(Process);
end;

function TakeInstallerMutex: Boolean;
var
  Outcome: Cardinal;
begin
  InstallerMutex := CreateMutexW(0, False, InstallerMutexName);
  if InstallerMutex = 0 then begin
    Result := False;
    exit;
  end;
  Outcome := WaitForSingleObject(InstallerMutex, MutexWaitMilliseconds);
  // An installer that died holding it left nothing half done that this one needs to know about.
  Result := (Outcome = WAIT_OBJECT_0) or (Outcome = WAIT_ABANDONED);
end;

function InitializeSetup: Boolean;
var
  ProcessId, Seconds: Integer;
begin
  Result := True;
  RenamedFrom := TStringList.Create;
  RenamedTo := TStringList.Create;
  ProcessId := StrToIntDef(ExpandConstant('{param:WaitForPid|0}'), 0);
  Seconds := StrToIntDef(ExpandConstant('{param:WaitSeconds|' + IntToStr(DefaultWaitSeconds) + '}'), -1);
  if (Seconds < 0) or (Seconds > MaxWaitSeconds) then begin
    Log('/WaitSeconds must be a whole number from 0 to ' + IntToStr(MaxWaitSeconds) + '; nothing was changed.');
    SuppressibleMsgBox('/WaitSeconds must be a whole number from 0 to ' + IntToStr(MaxWaitSeconds) + '. Nothing was changed.', mbError, MB_OK, IDOK);
    Result := False;
    exit;
  end;
  // A process id that an unrelated program reused makes the installer wait the whole time and then fail without changes.
  if ProcessId > 0 then begin
    Log('Waiting up to ' + IntToStr(Seconds) + ' seconds for process ' + IntToStr(ProcessId) + ' to exit.');
    if not WaitForApp(ProcessId, Seconds) then begin
      Log('Process ' + IntToStr(ProcessId) + ' did not exit; nothing was changed.');
      SuppressibleMsgBox('Agent Queue is still closing. Nothing was changed. Try the update again in a moment.', mbError, MB_OK, IDOK);
      Result := False;
      exit;
    end;
  end;
  if not TakeInstallerMutex then begin
    Log('Another Agent Queue installer or cleanup holds ' + InstallerMutexName + '; nothing was changed.');
    SuppressibleMsgBox('Another Agent Queue installer is running. Nothing was changed.', mbError, MB_OK, IDOK);
    Result := False;
  end;
end;

// Retryable says a sharing violation or an access denied: a scanner or indexer that has just opened a file without
// FILE_SHARE_DELETE causes both, and both clear once that handle closes. Any other error ends the attempt at once.
function Retryable(Code: Integer): Boolean;
begin
  Result := (Code = ERROR_SHARING_VIOLATION) or (Code = ERROR_ACCESS_DENIED);
end;

// MoveImage renames Source to Target, retrying a retryable refusal for about two seconds. The first refusal is logged,
// so a log shows a holder was met, and so is the final failure with its error code.
function MoveImage(Source, Target: String): Boolean;
var
  Attempt, Code: Integer;
begin
  Result := False;
  for Attempt := 0 to MoveRetries do begin
    if MoveFileW(Source, Target) <> 0 then begin
      Result := True;
      exit;
    end;
    Code := DLLGetLastError;
    if not Retryable(Code) then begin
      Log('Renaming ' + Source + ' failed with error ' + IntToStr(Code) + '; not retried.');
      exit;
    end;
    if Attempt = 0 then
      Log('Renaming ' + Source + ' was refused with error ' + IntToStr(Code) + '; retrying for up to about two seconds.');
    if Attempt = MoveRetries then begin
      Log('Renaming ' + Source + ' was still refused with error ' + IntToStr(Code) + ' after ' + IntToStr(MoveRetries) + ' retries.');
      exit;
    end;
    Sleep(MovePauseMilliseconds);
  end;
end;

// RemoveImage deletes a file the same way MoveImage renames one.
function RemoveImage(Name: String): Boolean;
var
  Attempt, Code: Integer;
begin
  Result := False;
  for Attempt := 0 to MoveRetries do begin
    if DeleteFileW(Name) <> 0 then begin
      Result := True;
      exit;
    end;
    Code := DLLGetLastError;
    if not Retryable(Code) then begin
      Log('Deleting ' + Name + ' failed with error ' + IntToStr(Code) + '; not retried.');
      exit;
    end;
    if Attempt = 0 then
      Log('Deleting ' + Name + ' was refused with error ' + IntToStr(Code) + '; retrying for up to about two seconds.');
    if Attempt = MoveRetries then begin
      Log('Deleting ' + Name + ' was still refused with error ' + IntToStr(Code) + ' after ' + IntToStr(MoveRetries) + ' retries.');
      exit;
    end;
    Sleep(MovePauseMilliseconds);
  end;
end;

// RestoreImages puts every renamed image back under its own name, newest rename first. A new file already written under
// that name (Inno's rollback removes the ones it logged) goes first.
procedure RestoreImages;
var
  Index: Integer;
  Original, Old: String;
begin
  for Index := RenamedFrom.Count - 1 downto 0 do begin
    Original := RenamedFrom[Index];
    Old := RenamedTo[Index];
    if FileExists(Old) then begin
      if FileExists(Original) and not RemoveImage(Original) then begin
        Log('Could not remove the new ' + Original + ' to restore the old file.');
        SuppressibleMsgBox('Agent Queue could not put back ' + Original + ' because the new file is in use. The previous file is ' + Old + '.', mbError, MB_OK, IDOK);
      end else if MoveImage(Old, Original) then
        Log('Restored ' + Original)
      else begin
        Log('Could not restore ' + Original + ' from ' + Old + '.');
        SuppressibleMsgBox('Agent Queue could not put back ' + Original + '. The previous file is ' + Old + '.', mbError, MB_OK, IDOK);
      end;
    end;
  end;
  RenamedFrom.Clear;
  RenamedTo.Clear;
end;

// OldImageName names a renamed image <name>.old-<yyyymmddhhnnss UTC><digits>.exe. The names sort by the time of the rename,
// so the largest is the latest, which is the file the install replaced last.
function OldImageName(Original: String): String;
var
  Stem, Candidate: String;
  Now: TSystemTimeRecord;
begin
  GetSystemTime(Now); // UTC, so the names keep their order across a change of daylight saving time
  Stem := ExtractFileName(Original);
  StringChangeEx(Stem, '.exe', '', True);
  repeat
    Candidate := ExtractFilePath(Original) + Stem + '.old-' + Format('%.4d%.2d%.2d%.2d%.2d%.2d', [Integer(Now.Year), Integer(Now.Month), Integer(Now.Day), Integer(Now.Hour), Integer(Now.Minute), Integer(Now.Second)]) + Format('%.5d', [Random(100000)]) + '.exe';
  until not FileExists(Candidate);
  Result := Candidate;
end;

// RestoreLeftover handles an installer that was killed between its renames and its copy: the helper then has no current
// file, only its newest renamed image. That image goes back under the original name before anything else happens, so
// the helper exists again whatever follows (ADR 0015).
procedure RestoreLeftover(Original: String);
var
  Pattern, Newest: String;
  Found: TFindRec;
begin
  if FileExists(Original) then
    exit;
  Pattern := ExtractFilePath(Original) + ChangeFileExt(ExtractFileName(Original), '') + '.old-*.exe';
  Newest := '';
  if FindFirst(Pattern, Found) then begin
    try
      repeat
        if (Found.Attributes and FILE_ATTRIBUTE_DIRECTORY = 0) and (CompareText(Found.Name, Newest) > 0) then
          Newest := Found.Name;
      until not FindNext(Found);
    finally
      FindClose(Found);
    end;
  end;
  if Newest <> '' then begin
    if MoveImage(ExtractFilePath(Original) + Newest, Original) then
      Log('Restored ' + Original + ' from ' + Newest + ', left by an install that did not finish.')
    else
      Log('Could not restore ' + Original + ' from ' + Newest + '.');
  end;
end;

// RenameImages renames each helper's image that exists. A scanner that briefly holds a file without FILE_SHARE_DELETE is
// waited out by MoveImage; a rename that still fails (a holder that stays, or another error) puts the earlier ones back and
// stops the install before anything is copied.
procedure RenameImages;
var
  Names: array[0..1] of String;
  Index: Integer;
  Original, Old: String;
begin
  Names[0] := 'agent-heavy.exe';
  Names[1] := 'agent-remote.exe';
  for Index := 0 to 1 do
    RestoreLeftover(ExpandConstant('{app}\') + Names[Index]);
  for Index := 0 to 1 do begin
    Original := ExpandConstant('{app}\') + Names[Index];
    if FileExists(Original) then begin
      Old := OldImageName(Original);
      if not MoveImage(Original, Old) then begin
        Log('Could not rename ' + Original + ' to ' + Old + '.');
        RestoreImages;
        SuppressibleMsgBox('Agent Queue could not replace ' + Names[Index] + ' because another program holds it open. Nothing was changed.', mbError, MB_OK, IDOK);
        Abort;
      end;
      RenamedFrom.Add(Original);
      RenamedTo.Add(Old);
      Log('Renamed ' + Original + ' to ' + Old);
    end;
  end;
end;

// SameFolder compares two folders ignoring a trailing separator and ASCII case. CompareText folds nothing else, so folders
// that differ only in the case of a non-ASCII letter count as different: the refusals below fail closed, and Go's own check
// (CompareStringOrdinal, which folds Unicode) is the more lenient of the two.
function SameFolder(A, B: String): Boolean;
begin
  Result := CompareText(RemoveBackslashUnlessRoot(A), RemoveBackslashUnlessRoot(B)) = 0;
end;

// DefaultFolder says the folder Setup is about to install into is the default one.
function DefaultFolder: Boolean;
begin
  Result := SameFolder(ExpandConstant('{app}'), ExpandConstant('{localappdata}\Programs\Agent Queue'));
end;

// OtherPreviousFolder says an earlier install of this app is recorded in another folder (Inno writes its folder under the
// uninstall key of the AppId). Installing beside it would take over that key, so the old folder could no longer be uninstalled
// from Apps & features, and its PATH entry would stay ahead of the new one and keep running the old helpers.
function OtherPreviousFolder: Boolean;
var
  Previous: String;
begin
  Result := RegQueryStringValue(HKEY_CURRENT_USER, 'Software\Microsoft\Windows\CurrentVersion\Uninstall\{F055AFBC-531D-4541-9AB7-5F2808CFAD59}_is1', 'Inno Setup: App Path', Previous)
    and (Previous <> '') and not SameFolder(Previous, ExpandConstant('{localappdata}\Programs\Agent Queue'));
end;

// PrepareToInstall runs before any file is touched, in every mode, so /DIR=, winget's --location and an old install's folder
// all end here with nothing changed. The text is shown unless messages are suppressed; the exit code is not zero either way.
function PrepareToInstall(var NeedsRestart: Boolean): String;
begin
  Result := '';
  if not DefaultFolder then begin
    Log('Refused the folder ' + ExpandConstant('{app}') + '; Agent Queue installs only in ' + ExpandConstant('{localappdata}\Programs\Agent Queue') + '.');
    Result := 'Agent Queue installs only in its own folder under your Programs folder. Install it again without a custom folder (no /DIR=, and no --location with winget). Nothing was changed.';
  end else if OtherPreviousFolder then begin
    Log('An earlier Agent Queue is recorded in another folder; refusing to install beside it.');
    Result := 'An earlier Agent Queue is installed in another folder. Uninstall Agent Queue first (Settings, Apps), then run this installer again. Nothing was changed.';
  end;
end;

// LockFilePath is the file the app holds open, exclusively, for as long as it runs (SingleInstance.cs): one app per user,
// across sessions, and the system lets go of it if the app dies.
function LockFilePath: String;
begin
  Result := ExpandConstant('{localappdata}\AgentQueue\app\instance.lock');
end;

// AppRunning says the app holds its lock. A lock file that is not there, or that opens, is not held;
// any other refusal is read as held, because asking the app to quit is then the safe thing to try.
function AppRunning: Boolean;
var
  Handle, Code: Integer;
begin
  Result := False;
  Handle := CreateFileW(LockFilePath, ACCESS_PROBE, SHARE_ALL, 0, OPEN_EXISTING, 0, 0);
  if Handle = -1 then begin
    Code := DLLGetLastError;
    Result := (Code <> ERROR_FILE_NOT_FOUND) and (Code <> ERROR_PATH_NOT_FOUND);
  end else
    CloseHandle(Cardinal(Handle));
end;

// FileInUse says Windows will not let this file be deleted or replaced because a process runs it or holds it open: opening it for
// deletion is refused (a handle that does not share delete), and so is opening a program or a library for writing (a running image, a
// loaded DLL). Neither probe writes anything. A read-only file is refused for another reason, which the uninstaller removes anyway, so
// it is not counted.
function FileInUse(Name: String; Attributes: Integer): Boolean;
var
  Handle: Integer;
  Extension: String;
begin
  Result := False;
  if Attributes and ATTRIBUTE_READONLY <> 0 then
    exit;
  Handle := CreateFileW(Name, ACCESS_PROBE, SHARE_ALL, 0, OPEN_EXISTING, 0, 0);
  if Handle = -1 then begin
    Result := Retryable(DLLGetLastError);
    exit;
  end;
  CloseHandle(Cardinal(Handle));
  Extension := Lowercase(ExtractFileExt(Name));
  if (Extension = '.exe') or (Extension = '.dll') then begin
    Handle := CreateFileW(Name, ACCESS_WRITE_DATA, SHARE_ALL, 0, OPEN_EXISTING, 0, 0);
    if Handle = -1 then
      Result := Retryable(DLLGetLastError)
    else
      CloseHandle(Cardinal(Handle));
  end;
end;

// IsHelperImage says a file in the install folder is a helper program or one of its renamed images; an update renames those away
// before it copies anything, so a running job that uses one does not stop it.
function IsHelperImage(Name: String): Boolean;
var
  Lower: String;
begin
  Lower := Lowercase(Name);
  Result := ((Pos('agent-heavy', Lower) = 1) or (Pos('agent-remote', Lower) = 1)) and (ExtractFileExt(Lower) = '.exe');
end;

// FirstInUse names a file under Directory that is in use, or returns ''. The uninstaller's own files (unins*) are the running
// uninstaller's and are skipped, and so are the helpers when WithHelpers is false. A folder that is a link is not followed.
function FirstInUse(Directory: String; Top, WithHelpers: Boolean): String;
var
  Found: TFindRec;
  Path: String;
begin
  Result := '';
  if FindFirst(AddBackslash(Directory) + '*', Found) then begin
    try
      repeat
        if (Found.Name <> '.') and (Found.Name <> '..') then begin
          Path := AddBackslash(Directory) + Found.Name;
          if Found.Attributes and FILE_ATTRIBUTE_DIRECTORY <> 0 then begin
            if Found.Attributes and ATTRIBUTE_REPARSE_POINT = 0 then
              Result := FirstInUse(Path, False, WithHelpers);
          end else if not (Top and (Pos('unins', Lowercase(Found.Name)) = 1)) and (WithHelpers or not (Top and IsHelperImage(Found.Name))) then begin
            if FileInUse(Path, Found.Attributes) then
              Result := Path;
          end;
        end;
      until (Result <> '') or not FindNext(Found);
    finally
      FindClose(Found);
    end;
  end;
end;

// InUseFile is FirstInUse in the install folder, looked at again for about ten seconds: a process that has just exited (the app
// and its helpers, once it quit) still has its image mapped for an instant. The wait ends on the first look that finds nothing.
function InUseFile(WithHelpers: Boolean): String;
var
  Look: Integer;
begin
  Result := FirstInUse(ExpandConstant('{app}'), True, WithHelpers);
  Look := 1;
  while (Result <> '') and (Look < ReleaseLooks) do begin
    Sleep(ReleasePauseMilliseconds);
    Result := FirstInUse(ExpandConstant('{app}'), True, WithHelpers);
    Look := Look + 1;
  end;
end;

// WaitSecondsParam is /WaitSeconds as the command line gives it (ParamStr, because {param:} may not be there in the uninstaller),
// the default when it is absent, and -1 when it is not a whole number in range.
function WaitSecondsParam: Integer;
var
  Index: Integer;
  Argument: String;
begin
  Result := DefaultWaitSeconds;
  for Index := 1 to ParamCount do begin
    Argument := ParamStr(Index);
    if CompareText(Copy(Argument, 1, 13), '/WaitSeconds=') = 0 then begin
      Result := StrToIntDef(Copy(Argument, 14, Length(Argument)), -1);
      if (Result < 0) or (Result > MaxWaitSeconds) then
        Result := -1;
    end;
  end;
end;

// RunQuitRequest runs the installed AgentQueue.exe with --quit and waits for it, in Seconds and a few more. It returns the program's
// exit status, -1 when it could not be started, and -2 when it was still running when the time was over: a build that does not know
// --quit shows a message box about a refused option, which a silent run cannot click. That program is this run's own child, started
// here and ended here by its handle; the app itself is never ended.
function RunQuitRequest(Seconds: Integer): Integer;
var
  Startup: TStartupInfoW;
  Info: TProcessInfo;
  Exe: String;
  Status: Cardinal;
begin
  Exe := ExpandConstant('{app}\AgentQueue.exe');
  Startup.cb := 68;
  Startup.lpReserved := 0;
  Startup.lpDesktop := 0;
  Startup.lpTitle := 0;
  Startup.dwX := 0;
  Startup.dwY := 0;
  Startup.dwXSize := 0;
  Startup.dwYSize := 0;
  Startup.dwXCountChars := 0;
  Startup.dwYCountChars := 0;
  Startup.dwFillAttribute := 0;
  Startup.dwFlags := 0;
  Startup.wShowWindow := 0;
  Startup.cbReserved2 := 0;
  Startup.lpReserved2 := 0;
  Startup.hStdInput := 0;
  Startup.hStdOutput := 0;
  Startup.hStdError := 0;
  Result := -1;
  if CreateProcessW(Exe, '"' + Exe + '" --quit --wait-seconds ' + IntToStr(Seconds), 0, 0, False, CREATE_NO_WINDOW, 0, 0, Startup, Info) = 0 then
    exit;
  if WaitForSingleObject(Info.hProcess, Cardinal(Seconds + QuitGraceSeconds) * 1000) = WAIT_OBJECT_0 then begin
    Status := 0;
    GetExitCodeProcess(Info.hProcess, Status);
    Result := Integer(Status);
  end else begin
    Result := -2;
    TerminateProcess(Info.hProcess, 1);
  end;
  CloseHandle(Info.hProcess);
  CloseHandle(Info.hThread);
end;

// AskAppToQuit asks the running app to quit the way its own Quit does it (its helpers stop, running jobs go on), by its own program,
// which only the app installed here answers (AgentQueue.exe --quit); nothing is ended by name or by force. It sets AppWasQuit when
// the app went, and otherwise QuitNote to what really happened, in words for the person.
procedure AskAppToQuit(Seconds: Integer);
var
  Status: Integer;
begin
  Log('Agent Queue is running; asking it to quit, for up to ' + IntToStr(Seconds) + ' seconds.');
  Status := RunQuitRequest(Seconds);
  Log('The request to quit ended with ' + IntToStr(Status) + ' (0 quit or not running, 10 not reached or refused, 11 still running when the time was over, -1 not started, -2 no answer in time).');
  if Status = 0 then
    AppWasQuit := True
  else if Status = 10 then
    QuitNote := 'Agent Queue is running and did not accept the request to quit. It may be another copy of the app, or running as administrator or in another sign-in session.'
  else if Status = 11 then
    QuitNote := 'Agent Queue is running and did not quit within ' + IntToStr(Seconds) + ' seconds.'
  else if Status = -1 then
    QuitNote := 'Agent Queue is running, and its program could not be started to ask it to quit.'
  else
    QuitNote := 'Agent Queue is running and cannot be asked to quit (an older build does not take the request): quit it yourself.';
end;

// ReleaseInstallerMutex lets go of Local\AgentQueue.Installer, which the app's setup check waits on (it starts no helpers while an
// installer holds it): the app started again must not find it taken by the installer that closed it.
procedure ReleaseInstallerMutex;
begin
  if InstallerMutex <> 0 then begin
    ReleaseMutex(InstallerMutex);
    CloseHandle(InstallerMutex);
    InstallerMutex := 0;
  end;
end;

// StartAppAgain starts the app as it was, in the background, once this run closed it and then stopped: the person is back where they were.
procedure StartAppAgain;
var
  Status: Integer;
begin
  AppWasQuit := False;
  ReleaseInstallerMutex;
  if Exec(ExpandConstant('{app}\AgentQueue.exe'), '--background', '', SW_HIDE, ewNoWait, Status) then
    Log('Agent Queue was closed for this run and is started again, in the background.')
  else
    Log('Agent Queue was closed for this run and could not be started again.');
end;

// ReleaseAppFiles looks at the install folder, which decides: when no file in it is in use there is nothing to free, and no other copy of
// the app (a development build, say, holds the lock too) is asked anything. Otherwise a running app is asked to quit and the folder is
// looked at again. It returns '' when the folder is free, else a sentence for the person that says what is in the way and what was done.
function ReleaseAppFiles(WithHelpers: Boolean; Seconds: Integer): String;
var
  Blocked: String;
begin
  Result := '';
  AppWasQuit := False;
  QuitNote := '';
  if FirstInUse(ExpandConstant('{app}'), True, WithHelpers) = '' then
    exit;
  if AppRunning and FileExists(ExpandConstant('{app}\AgentQueue.exe')) then
    AskAppToQuit(Seconds);
  Blocked := InUseFile(WithHelpers);
  if Blocked = '' then
    exit;
  Log(Blocked + ' is in use.');
  Result := 'A program of Agent Queue is still running (' + ExtractRelativePath(AddBackslash(ExpandConstant('{app}')), Blocked) + ').';
  if AppWasQuit then
    Result := Result + ' Agent Queue was closed to make room and has been started again. If a queue job runs this program, let it finish or cancel it in Agent Queue.'
  else if QuitNote <> '' then
    Result := Result + ' ' + QuitNote
  else
    Result := Result + ' If a queue job runs it, let it finish or cancel it in Agent Queue.';
  Result := Result + ' If no job is running, end the program in Task Manager or sign out and in.';
end;

// RequireFreeFolder stops the install or the uninstall, before any file is changed, unless the folder is free. An app this run closed is
// started again first, so the person can see the jobs the message talks about. Interactively they can fix it and retry; a silent run logs
// why and ends, which is a failure to whoever started it.
procedure RequireFreeFolder(WithHelpers, Silent: Boolean; What: String);
var
  Reason: String;
  Seconds: Integer;
  Restarted: Boolean;
begin
  Seconds := WaitSecondsParam;
  if Seconds < 0 then begin
    Seconds := DefaultWaitSeconds;
    Log('/WaitSeconds must be a whole number from 0 to ' + IntToStr(MaxWaitSeconds) + '; using ' + IntToStr(Seconds) + ' seconds instead.');
  end;
  while True do begin
    Reason := ReleaseAppFiles(WithHelpers, Seconds);
    if Reason = '' then
      exit;
    Restarted := AppWasQuit;
    if Restarted then
      StartAppAgain;
    Log(What + ' stopped, nothing was changed: ' + Reason);
    if Silent then
      Abort;
    if MsgBox(Reason + ' Nothing was changed. Try again, or cancel.', mbError, MB_RETRYCANCEL) <> IDRETRY then
      Abort;
    // Retry: an installer takes the lock it let go of for the app again.
    if Restarted and not TakeInstallerMutex then begin
      Log('Another Agent Queue installer or cleanup holds ' + InstallerMutexName + '; nothing was changed.');
      Abort;
    end;
  end;
end;

procedure CurStepChanged(CurStep: TSetupStep);
begin
  if CurStep = ssInstall then begin
    // An update the app started (/WaitForPid) finds it gone and the lock free. A person who runs a newer installer by hand finds
    // it in the tray: it is asked to quit first, because its own files cannot be replaced while it runs.
    if (not WizardSilent) and AppRunning and (FirstInUse(ExpandConstant('{app}'), True, False) <> '') then
      if MsgBox('Agent Queue is running. It has to quit before it can be updated; running jobs keep running. Quit it now?', mbConfirmation, MB_OKCANCEL) <> IDOK then
        Abort;
    RequireFreeFolder(False, WizardSilent, 'The install');
    RenameImages;
  end else if CurStep = ssPostInstall then
    Committed := True;
end;

// Inno's rollback covers only what it logged, so an install that stops after the renames puts the images back here.
procedure DeinitializeSetup;
begin
  if (RenamedFrom <> nil) and (RenamedFrom.Count > 0) and not Committed then
    RestoreImages;
  // An install that closed the app and then failed (a rename, the copy) leaves the person where they were, if the app is still there to start.
  if AppWasQuit and not Committed and FileExists(ExpandConstant('{app}\AgentQueue.exe')) then
    StartAppAgain;
end;

// The app writes its own sign-in value when the user turns the switch on (ADR 0015). Uninstall removes it, so Windows does not look for a program that is
// gone at every sign-in; a value of that name that starts something else is somebody else's and stays.
procedure RemoveSignInEntry;
var
  Command: String;
begin
  if RegQueryStringValue(HKEY_CURRENT_USER, 'Software\Microsoft\Windows\CurrentVersion\Run', 'AgentQueue', Command)
      and (Pos(Lowercase(ExpandConstant('{app}\')), Lowercase(Command)) > 0) then
    RegDeleteValue(HKEY_CURRENT_USER, 'Software\Microsoft\Windows\CurrentVersion\Run', 'AgentQueue');
end;

// LeftBehind names a file still in the install folder, or returns ''. The uninstaller's own files (unins*) are not counted.
function LeftBehind(Directory: String; Top: Boolean): String;
var
  Found: TFindRec;
begin
  Result := '';
  if FindFirst(AddBackslash(Directory) + '*', Found) then begin
    try
      repeat
        if (Found.Name <> '.') and (Found.Name <> '..') and not (Top and (Pos('unins', Lowercase(Found.Name)) = 1)) then begin
          if (Found.Attributes and FILE_ATTRIBUTE_DIRECTORY <> 0) and (Found.Attributes and ATTRIBUTE_REPARSE_POINT = 0) then
            Result := LeftBehind(AddBackslash(Directory) + Found.Name, False)
          else if Found.Attributes and FILE_ATTRIBUTE_DIRECTORY = 0 then
            Result := AddBackslash(Directory) + Found.Name;
        end;
      until (Result <> '') or not FindNext(Found);
    finally
      FindClose(Found);
    end;
  end;
end;

// RemovePayload deletes every file in the install folder but the uninstaller's own, a held one retried for about two seconds, and
// returns what is left (see CurUninstallStepChanged). Inno skips what is already gone. A read-only file loses that attribute first,
// as Inno's own delete does. Folders stay for Inno to remove. Files a person put in this folder go too, which is why only the default
// folder is handled so (an earlier build let a person choose the folder: that one is left to Inno).
procedure RemovePayload(Directory: String; Top: Boolean);
var
  Found: TFindRec;
  Path: String;
begin
  if FindFirst(AddBackslash(Directory) + '*', Found) then begin
    try
      repeat
        if (Found.Name <> '.') and (Found.Name <> '..') and not (Top and (Pos('unins', Lowercase(Found.Name)) = 1)) then begin
          Path := AddBackslash(Directory) + Found.Name;
          if (Found.Attributes and FILE_ATTRIBUTE_DIRECTORY <> 0) then begin
            if Found.Attributes and ATTRIBUTE_REPARSE_POINT = 0 then
              RemovePayload(Path, False);
          end else begin
            SetFileAttributesW(Path, ATTRIBUTE_NORMAL);
            RemoveImage(Path);
          end;
        end;
      until not FindNext(Found);
    finally
      FindClose(Found);
    end;
  end;
end;

procedure CurUninstallStepChanged(CurUninstallStep: TUninstallStep);
var
  Left: String;
begin
  // After the person confirmed and before the progress page: the app is asked to quit and the folder is checked first, so an
  // uninstall that cannot finish removes nothing, and leaves the entry, the shortcut, the PATH entry and the uninstaller where
  // they are. Aborting here ends the uninstaller with a failure.
  if CurUninstallStep = usAppMutexCheck then
    RequireFreeFolder(True, UninstallSilent, 'The uninstall');
  // Inno ends with success however many files it could not delete: by usPostUninstall its uninstall data is gone and the first phase
  // has been told it succeeded. Here, before it runs, the exit code is still 1 and the uninstaller and the entry still exist, so the
  // files go first, by this script, and anything that stays (a program that opened a file after the look above) aborts the uninstall
  // as a failure that running the uninstaller again can finish. The PATH and sign-in entries go only after that.
  if CurUninstallStep = usUninstall then begin
    Left := '';
    if DefaultFolder then begin
      RemovePayload(ExpandConstant('{app}'), True);
      Left := LeftBehind(ExpandConstant('{app}'), True);
    end;
    if Left <> '' then begin
      Log('The uninstall stopped: ' + Left + ' could not be removed. Run the uninstaller again once nothing uses it.');
      if not UninstallSilent then
        MsgBox('Agent Queue could not remove ' + Left + ' because a program uses it. Close that program and run the uninstaller again.', mbError, MB_OK);
      Abort;
    end;
    // Before the rest goes, not after: the uninstaller deletes its own file (the sign of a finished uninstall to a script that
    // waits for it) before usPostUninstall runs, so a PATH entry removed there would outlive that sign.
    RemoveFromPath(ExpandConstant('{app}'));
    RemoveSignInEntry;
  end;
end;
