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

type
  TSystemTimeRecord = record
    Year, Month, DayOfWeek, Day, Hour, Minute, Second, Milliseconds: Word;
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

procedure CurStepChanged(CurStep: TSetupStep);
begin
  if CurStep = ssInstall then
    RenameImages
  else if CurStep = ssPostInstall then
    Committed := True;
end;

// Inno's rollback covers only what it logged, so an install that stops after the renames puts the images back here.
procedure DeinitializeSetup;
begin
  if (RenamedFrom <> nil) and (RenamedFrom.Count > 0) and not Committed then
    RestoreImages;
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

procedure CurUninstallStepChanged(CurUninstallStep: TUninstallStep);
begin
  // Before the files go, not after: the uninstaller deletes its own file (the sign of a finished uninstall to a script that
  // waits for it) before usPostUninstall runs, so a PATH entry removed there would outlive that sign.
  if CurUninstallStep = usUninstall then begin
    RemoveFromPath(ExpandConstant('{app}'));
    RemoveSignInEntry;
  end;
end;
