; ==============================================================================
; VOQ — Windows Per-User Inno Setup Installer (No UAC required)
; Installs voq.exe to %LOCALAPPDATA%\Programs\VOQ\voq.exe
; Preserves %LOCALAPPDATA%\VOQ user data by default on reinstall and uninstall
; ==============================================================================

#ifndef AppVersion
  #define AppVersion "1.0.0"
#endif
#ifndef SourceBinary
  #define SourceBinary "voq_windows_amd64.exe"
#endif
#ifndef OutputDirPath
  #define OutputDirPath "."
#endif

[Setup]
AppId={{8D6B2A1E-7C5F-4E9B-B44D-9F6A8C1E3B20}
AppName=VOQ
AppVersion={#AppVersion}
AppPublisher=VOQ
DefaultDirName={localappdata}\Programs\VOQ
DefaultGroupName=VOQ
DisableProgramGroupPage=yes
PrivilegesRequired=lowest
PrivilegesRequiredOverridesAllowed=dialog
ArchitecturesAllowed=x64compatible
ArchitecturesInstallIn64BitMode=x64compatible
OutputDir={#OutputDirPath}
OutputBaseFilename=VOQ-Setup-x64
Compression=lzma2/max
SolidCompression=yes
WizardStyle=modern
AppMutex=Local\VOQ_Desktop_App_Mutex
CloseApplications=yes
RestartApplications=no
UninstallDisplayIcon={app}\voq.exe
#ifdef IconFile
SetupIconFile={#IconFile}
#endif

[Languages]
Name: "english"; MessagesFile: "compiler:Default.isl"

[Tasks]
Name: "desktopicon"; Description: "{cm:CreateDesktopIcon}"; GroupDescription: "{cm:AdditionalIcons}"; Flags: unchecked

[Files]
Source: "{#SourceBinary}"; DestDir: "{app}"; DestName: "voq.exe"; Flags: ignoreversion

[Icons]
Name: "{autoprograms}\VOQ"; Filename: "{app}\voq.exe"
Name: "{autodesktop}\VOQ"; Filename: "{app}\voq.exe"; Tasks: desktopicon

[Registry]
Root: HKCU; Subkey: "Software\Classes\voq"; ValueType: string; ValueName: ""; ValueData: "URL:VOQ Protocol"; Flags: uninsdeletekey
Root: HKCU; Subkey: "Software\Classes\voq"; ValueType: string; ValueName: "URL Protocol"; ValueData: ""
Root: HKCU; Subkey: "Software\Classes\voq\DefaultIcon"; ValueType: string; ValueName: ""; ValueData: "{app}\voq.exe,0"
Root: HKCU; Subkey: "Software\Classes\voq\shell\open\command"; ValueType: string; ValueName: ""; ValueData: """{app}\voq.exe"" ""%1"""

[Run]
Filename: "{app}\voq.exe"; Description: "{cm:LaunchProgram,VOQ}"; Flags: nowait postinstall skipifsilent

[UninstallDelete]
Type: files; Name: "{app}\*.old"
Type: files; Name: "{app}\*.tmp"
Type: dirifempty; Name: "{app}"

[Code]
var
  WipeExistingData: Boolean;

function GetVOQDataDir(): String;
begin
  Result := ExpandConstant('{localappdata}\VOQ');
end;

function HasVOQUserData(Dir: String): Boolean;
begin
  Result := DirExists(AddBackslash(Dir) + 'networks') or
            FileExists(AddBackslash(Dir) + 'db.key') or
            FileExists(AddBackslash(Dir) + 'profiles.json');
end;

function IsWebView2Installed(): Boolean;
var
  Ver: String;
begin
  Result := RegQueryStringValue(HKEY_LOCAL_MACHINE, 'SOFTWARE\WOW6432Node\Microsoft\EdgeUpdate\Clients\{F3017226-FE2A-4295-8BDF-00C3A9A7E4C5}', 'pv', Ver) and (Ver <> '');
  if not Result then
    Result := RegQueryStringValue(HKEY_CURRENT_USER, 'Software\Microsoft\EdgeUpdate\Clients\{F3017226-FE2A-4295-8BDF-00C3A9A7E4C5}', 'pv', Ver) and (Ver <> '');
end;

function InitializeSetup(): Boolean;
var
  DataDir: String;
begin
  Result := True;
  WipeExistingData := False;

  if not IsWebView2Installed() then
  begin
    if not WizardSilent() then
      MsgBox('Microsoft Edge WebView2 Runtime was not detected. VOQ Desktop GUI requires WebView2 Runtime (usually pre-installed on Windows 11). You can continue installation and install WebView2 later if needed.', mbInformation, MB_OK);
  end;

  DataDir := GetVOQDataDir();
  if HasVOQUserData(DataDir) and (not WizardSilent()) then
  begin
    if MsgBox(
      'Existing VOQ user data was found in:' + #13#10 + DataDir + #13#10#13#10 +
      'By default, your profiles, encrypted databases, and db.key are PRESERVED.' + #13#10 +
      'Click YES to keep existing data (Recommended), or NO to wipe existing data and start fresh.',
      mbConfirmation, MB_YESNO or MB_DEFBUTTON1) = IDNO then
    begin
      if MsgBox(
        'WARNING: Wiping user data will permanently delete your db.key, Nostr private keys, and local message history!' + #13#10#13#10 +
        'Are you absolutely sure you want to DELETE ' + DataDir + '?',
        mbCriticalError, MB_YESNO or MB_DEFBUTTON2) = IDYES then
      begin
        WipeExistingData := True;
      end;
    end;
  end;
end;

procedure CurStepChanged(CurStep: TSetupStep);
var
  DataDir: String;
begin
  if CurStep = ssPostInstall then
  begin
    DataDir := GetVOQDataDir();
    if WipeExistingData then
    begin
      DelTree(DataDir, True, True, True);
      ForceDirectories(DataDir);
      SaveStringToFile(AddBackslash(DataDir) + '.initialized', 'wiped' + #13#10, False);
    end;
  end;
end;

procedure CurUninstallStepChanged(CurUninstallStep: TUninstallStep);
var
  DataDir: String;
begin
  if CurUninstallStep = usPostUninstall then
  begin
    DataDir := GetVOQDataDir();
    if HasVOQUserData(DataDir) and (not UninstallSilent()) then
    begin
      if MsgBox(
        'Keep your VOQ user data (profiles, db.key, and message history) in:' + #13#10 + DataDir + '?' + #13#10#13#10 +
        'Click YES to keep your data (Recommended), or NO to permanently delete it.',
        mbConfirmation, MB_YESNO or MB_DEFBUTTON1) = IDNO then
      begin
        if MsgBox(
          'WARNING: This will permanently delete ' + DataDir + ' including your encryption keys!' + #13#10 +
          'Confirm permanent deletion?',
          mbCriticalError, MB_YESNO or MB_DEFBUTTON2) = IDYES then
        begin
          DelTree(DataDir, True, True, True);
        end;
      end;
    end;
  end;
end;
