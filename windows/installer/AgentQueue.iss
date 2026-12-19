; The per-user installer of Agent Queue for Windows (ADR 0015). Compile it with
; scripts/build-windows-installer.ps1, which passes Version, Publish and OutputDir.
;
; No administrator rights: PrivilegesRequired=lowest, files under %LocalAppData%\Programs, the user's own PATH.
; Windows cannot overwrite or delete a running executable but can rename one, so before it copies anything the
; [Code] section renames agent-heavy.exe and agent-remote.exe to <name>.old-<random>.exe, in use or not. Processes
; that run them (an `agent-heavy run` in an agent's terminal, the workers of running jobs) keep their images and so
; keep their jobs. Inno's rollback undoes only what it logged, and these renames are not logged, so the [Code]
; section renames them back itself when the install does not finish.

#ifndef Version
  #define Version "0.0.0"
#endif
#ifndef Publish
  #error Publish must name the directory that holds the published app and both helpers.
#endif
#ifndef OutputDir
  #define OutputDir "..\..\dist"
#endif

[Setup]
AppId={{F055AFBC-531D-4541-9AB7-5F2808CFAD59}
AppName=Agent Queue
AppVersion={#Version}
AppPublisher=Agent Queue
DefaultDirName={localappdata}\Programs\Agent Queue
DisableProgramGroupPage=yes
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
OutputBaseFilename=Agent-Queue-Setup-{#Version}-x64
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
Root: HKCU; Subkey: "Environment"; ValueType: expandsz; ValueName: "Path"; ValueData: "{olddata};{app}"; Check: NeedsAddPath(ExpandConstant('{app}'))

[Run]
; An update runs silently and still relaunches the app; /NoLaunch is for scripted installs.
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

function CreateMutexW(Attributes: Cardinal; InitialOwner: Boolean; Name: String): Cardinal;
  external 'CreateMutexW@kernel32.dll stdcall';
function OpenProcess(Access: Cardinal; InheritHandle: Boolean; ProcessId: Cardinal): Cardinal;
  external 'OpenProcess@kernel32.dll stdcall';
function WaitForSingleObject(Handle: Cardinal; Milliseconds: Cardinal): Cardinal;
  external 'WaitForSingleObject@kernel32.dll stdcall';
function CloseHandle(Handle: Cardinal): Boolean;
  external 'CloseHandle@kernel32.dll stdcall';
function GetTickCount: Cardinal;
  external 'GetTickCount@kernel32.dll stdcall';

var
  // The installer's mutex, held until the process ends: that is after the install finished or rolled back.
  InstallerMutex: Cardinal;
  // Each image this installer renamed, and the name it had, in the order they were renamed.
  RenamedFrom: TStringList;
  RenamedTo: TStringList;
  Committed: Boolean;

function LaunchAfterInstall: Boolean;
begin
  Result := ExpandConstant('{param:NoLaunch|0}') = '0';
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
  Randomize;
  RenamedFrom := TStringList.Create;
  RenamedTo := TStringList.Create;
  ProcessId := StrToIntDef(ExpandConstant('{param:WaitForPid|0}'), 0);
  Seconds := StrToIntDef(ExpandConstant('{param:WaitSeconds|' + IntToStr(DefaultWaitSeconds) + '}'), DefaultWaitSeconds);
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
      if FileExists(Original) and not DeleteFile(Original) then
        Log('Could not remove the new ' + Original + ' to restore the old file.');
      if RenameFile(Old, Original) then
        Log('Restored ' + Original)
      else
        Log('Could not restore ' + Original + ' from ' + Old + '.');
    end;
  end;
  RenamedFrom.Clear;
  RenamedTo.Clear;
end;

function OldImageName(Original: String): String;
var
  Stem, Candidate: String;
begin
  Stem := ExtractFileName(Original);
  StringChangeEx(Stem, '.exe', '', True);
  repeat
    Candidate := ExtractFilePath(Original) + Stem + '.old-' + IntToStr(GetTickCount) + IntToStr(Random(100000)) + '.exe';
  until not FileExists(Candidate);
  Result := Candidate;
end;

// RenameImages renames each helper's image that exists. One rename that fails (a scanner holds the file without
// FILE_SHARE_DELETE, say) puts the earlier ones back and stops the install before anything is copied.
procedure RenameImages;
var
  Names: array[0..1] of String;
  Index: Integer;
  Original, Old: String;
begin
  Names[0] := 'agent-heavy.exe';
  Names[1] := 'agent-remote.exe';
  for Index := 0 to 1 do begin
    Original := ExpandConstant('{app}\') + Names[Index];
    if FileExists(Original) then begin
      Old := OldImageName(Original);
      if not RenameFile(Original, Old) then begin
        Log('Could not rename ' + Original + ' to ' + Old + '.');
        RestoreImages;
        RaiseException('Agent Queue could not replace ' + Names[Index] + ' because another program holds it open. Nothing was changed.');
      end;
      RenamedFrom.Add(Original);
      RenamedTo.Add(Old);
      Log('Renamed ' + Original + ' to ' + Old);
    end;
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

procedure CurUninstallStepChanged(CurUninstallStep: TUninstallStep);
begin
  if CurUninstallStep = usPostUninstall then
    RemoveFromPath(ExpandConstant('{app}'));
end;
