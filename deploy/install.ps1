<#
.SYNOPSIS
  YT2Aorg installer for Windows.

.DESCRIPTION
  Downloads a yt2aorg release archive from GitHub, verifies its SHA-256
  checksum against the release's checksums.txt, and installs yt2aorg.exe.
  With -Binary it installs a yt2aorg.exe you built from source instead.

.EXAMPLE
  powershell -ExecutionPolicy Bypass -File install.ps1
  powershell -ExecutionPolicy Bypass -File install.ps1 -Version v0.1.0 -BinDir C:\Tools
  powershell -ExecutionPolicy Bypass -File install.ps1 -Service
  powershell -ExecutionPolicy Bypass -File deploy\install.ps1 -Binary bin\yt2aorg.exe -Service
  powershell -ExecutionPolicy Bypass -File install.ps1 -Uninstall

.NOTES
  Environment: YT2AORG_DOWNLOAD_URL overrides the base URL of the release files
  (then -Version is required).
#>
[CmdletBinding()]
param(
  [string]$Version = $(if ($env:YT2AORG_VERSION) { $env:YT2AORG_VERSION } else { 'latest' }),
  [string]$BinDir = $(if ($env:YT2AORG_BIN_DIR) { $env:YT2AORG_BIN_DIR } else { Join-Path $env:LOCALAPPDATA 'Programs\yt2aorg' }),
  [string]$Binary = '',
  [switch]$NoSetup,
  [switch]$Service,
  [switch]$DryRun,
  [switch]$Uninstall
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'
# A service account cannot read the default directory in the user's profile.
if ($Service -and -not $env:YT2AORG_BIN_DIR -and -not $PSBoundParameters.ContainsKey('BinDir')) {
  $BinDir = Join-Path $env:ProgramFiles 'YT2Aorg'
}
# Services and the PATH need absolute paths.
$BinDir = $ExecutionContext.SessionState.Path.GetUnresolvedProviderPathFromPSPath($BinDir)

$Repo = '4r04x4t/YT2Aorg'
$Name = 'yt2aorg'
$ServiceName = 'YT2Aorg'
# Invoke-Setup changes this to 'finished' or 'did not finish'.
$SetupState = 'was skipped'

function Say([string]$Message) { Write-Host "yt2aorg-install: $Message" }
function Fail([string]$Message) { throw "yt2aorg-install: error: $Message" }

# Stop-WithoutRelease says how to go on when there is no release to download.
function Stop-WithoutRelease([string]$Reason) {
  Say 'nothing was installed. Build it from source instead; this needs Go 1.27 or newer (https://go.dev/dl/):'
  Say "  go install github.com/$Repo/cmd/$Name@main"
  Say 'To run it as a Windows service, use an elevated prompt in a source checkout:'
  Say "  go build -o bin\$Name.exe ./cmd/$Name"
  Say "  powershell -ExecutionPolicy Bypass -File deploy\install.ps1 -Binary bin\$Name.exe -Service"
  Fail $Reason
}

function Get-Arch {
  switch ($env:PROCESSOR_ARCHITECTURE) {
    'AMD64' { 'amd64' }
    'ARM64' { 'arm64' }
    default { Fail "unsupported CPU architecture: $($env:PROCESSOR_ARCHITECTURE) (supported: amd64, arm64)" }
  }
}

function Resolve-Version([string]$Requested) {
  if ($Requested -ne 'latest') {
    if ($Requested.StartsWith('v')) { return $Requested }
    return "v$Requested"
  }
  if ($env:YT2AORG_DOWNLOAD_URL) { Fail '-Version is required with YT2AORG_DOWNLOAD_URL' }
  try {
    $release = Invoke-RestMethod -UseBasicParsing "https://api.github.com/repos/$Repo/releases/latest"
  } catch {
    Stop-WithoutRelease 'no published release found (there is none yet, or GitHub cannot be reached)'
  }
  return $release.tag_name
}

function Get-File([string]$Url, [string]$Path) {
  if ($Url.StartsWith('file://')) {
    Copy-Item -LiteralPath ([Uri]$Url).LocalPath -Destination $Path
  } else {
    Invoke-WebRequest -UseBasicParsing -Uri $Url -OutFile $Path
  }
}

function Add-ToUserPath([string]$Dir) {
  $current = [Environment]::GetEnvironmentVariable('Path', 'User')
  $parts = @()
  # @() keeps a single entry an array; "+" would otherwise join two strings
  # and destroy that entry.
  if ($current) { $parts = @($current.Split(';') | Where-Object { $_ }) }
  if ($parts -notcontains $Dir) {
    [Environment]::SetEnvironmentVariable('Path', (($parts + $Dir) -join ';'), 'User')
    Say "added $Dir to your user PATH (open a new terminal to use it)"
  }
}

# Invoke-Setup starts "yt2aorg setup" after a successful install. It asks
# questions only when input and output are a console; otherwise it installs
# the tools without asking for keys. A failing setup never fails the install.
function Invoke-Setup([string]$Target) {
  $PSNativeCommandUseErrorActionPreference = $false
  & $Target setup --help *> $null
  if ($LASTEXITCODE -ne 0) {
    Say "this version has no 'setup' command yet; skipping guided setup"
  } else {
    if ([Console]::IsInputRedirected -or [Console]::IsOutputRedirected) {
      Say 'no console: running setup without questions (yt-dlp, Deno; no keys)'
      & $Target setup --non-interactive --skip-keys
    } else {
      Say 'running guided setup (yt-dlp, Deno, Internet Archive keys)'
      & $Target setup
    }
    if ($LASTEXITCODE -eq 0) {
      $script:SetupState = 'finished'
    } else {
      $script:SetupState = 'did not finish'
      if (-not $Service) { Say "setup did not finish; the binary is installed. Run '$Name setup' again in a terminal to finish it" }
    }
  }
  # Do not leak setup's exit code: callers that check $LASTEXITCODE (CI shells)
  # must see the successful install.
  $global:LASTEXITCODE = 0
}

function Assert-Administrator {
  $identity = [Security.Principal.WindowsIdentity]::GetCurrent()
  $principal = New-Object Security.Principal.WindowsPrincipal($identity)
  if (-not $principal.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) {
    Fail '-Service must be run from an elevated PowerShell prompt'
  }
}

function Set-ServiceHomeAcl([string]$Path) {
  $acl = New-Object System.Security.AccessControl.DirectorySecurity
  $acl.SetAccessRuleProtection($true, $false)
  $localService = New-Object Security.Principal.SecurityIdentifier('S-1-5-19')
  $admins = New-Object Security.Principal.SecurityIdentifier('S-1-5-32-544')
  $inherit = [Security.AccessControl.InheritanceFlags]::ContainerInherit -bor [Security.AccessControl.InheritanceFlags]::ObjectInherit
  $localRule = [System.Security.AccessControl.FileSystemAccessRule]::new(
    $localService,
    [Security.AccessControl.FileSystemRights]::FullControl,
    $inherit,
    [Security.AccessControl.PropagationFlags]::None,
    [Security.AccessControl.AccessControlType]::Allow
  )
  $acl.AddAccessRule($localRule)
  $adminRule = [System.Security.AccessControl.FileSystemAccessRule]::new(
    $admins,
    [Security.AccessControl.FileSystemRights]::FullControl,
    $inherit,
    [Security.AccessControl.PropagationFlags]::None,
    [Security.AccessControl.AccessControlType]::Allow
  )
  $acl.AddAccessRule($adminRule)
  Set-Acl -LiteralPath $Path -AclObject $acl
}

# Protect-ServiceTools removes yt-dlp and Deno from the service home. The service
# would prefer them over the copies in the administrator-owned install
# directory, although its own account can change them. Other files stay.
function Protect-ServiceTools([string]$ServiceHome) {
  foreach ($tool in 'yt-dlp.exe', 'deno.exe') {
    $copy = Join-Path (Join-Path $ServiceHome 'bin') $tool
    if (Test-Path -LiteralPath $copy -PathType Leaf) { Remove-Item -LiteralPath $copy -Force }
  }
}

function Initialize-WindowsServiceHome {
  Assert-Administrator
  $serviceHome = if ($env:YT2AORG_HOME) { $env:YT2AORG_HOME } else { Join-Path $env:ProgramData 'YT2Aorg' }
  $serviceHome = $ExecutionContext.SessionState.Path.GetUnresolvedProviderPathFromPSPath($serviceHome)
  New-Item -ItemType Directory -Force -Path $serviceHome | Out-Null
  Set-ServiceHomeAcl $serviceHome
  return $serviceHome
}

# Test-ServiceKeepsRunning watches the new service for 15 seconds. The server
# checks its configuration, tools and keys first and stops when one is missing;
# Windows starts it again only after 10 seconds.
function Test-ServiceKeepsRunning {
  foreach ($second in 1..15) {
    if ((Get-Service -Name $ServiceName).Status -ne 'Running') { return $false }
    Start-Sleep -Seconds 1
  }
  return $true
}

function Install-WindowsService([string]$Target, [string]$ToolsHome) {
  $serviceHome = Initialize-WindowsServiceHome
  if ($DryRun) {
    Say "dry run: would install the $ServiceName Windows service under $serviceHome"
    return
  }

  $existing = Get-Service -Name $ServiceName -ErrorAction SilentlyContinue
  if ($existing) {
    if ($existing.Status -ne 'Stopped') { Stop-Service -Name $ServiceName -Force }
    & sc.exe delete $ServiceName | Out-Null
    if ($LASTEXITCODE -ne 0) { Fail "cannot replace the $ServiceName service" }
  }
  & sc.exe create $ServiceName binPath= "`"$Target`"" start= auto obj= "NT AUTHORITY\LocalService" | Out-Null
  if ($LASTEXITCODE -ne 0) { Fail "cannot create the $ServiceName service" }
  & sc.exe description $ServiceName "YT2Aorg durable video archive server" | Out-Null
  & sc.exe failure $ServiceName reset= 86400 actions= restart/10000/restart/30000/restart/60000 | Out-Null
  & sc.exe failureflag $ServiceName 1 | Out-Null

  $key = "HKLM:\SYSTEM\CurrentControlSet\Services\$ServiceName"
  # Quoted, whatever this PowerShell version passed to sc.exe: Windows would
  # otherwise try C:\Program.exe first.
  New-ItemProperty -Path $key -Name ImagePath -PropertyType ExpandString -Value "`"$Target`"" -Force | Out-Null
  New-ItemProperty -Path $key -Name Environment -PropertyType MultiString -Value @(
    "YT2AORG_HOME=$serviceHome",
    "IA_CONFIG_FILE=$serviceHome\ia.ini",
    "Path=$(Join-Path $toolsHome 'bin');$env:Path"
  ) -Force | Out-Null
  # A server that stops at once can make this fail; the lines below report it.
  try { Start-Service -Name $ServiceName } catch { Say "$_" }
  if ($SetupState -ne 'finished') {
    Say "installed Windows service $ServiceName, but its setup $SetupState; without yt-dlp and Internet Archive keys the server stops"
    Say 'to finish the setup, run this installer again in an elevated console, without -NoSetup'
    return
  }
  if (-not (Test-ServiceKeepsRunning)) {
    Fail "installed Windows service $ServiceName, but the server stops; find out why: https://github.com/$Repo/blob/main/docs/deploy/install-script.md#commands-for-the-service"
  }
  Say "installed and started Windows service $ServiceName; its config.yaml, telegram-token and data belong in $serviceHome"
}

function Uninstall-WindowsService {
  if ($DryRun) {
    Say "dry run: would remove the $ServiceName Windows service"
    return
  }
  Assert-Administrator
  $existing = Get-Service -Name $ServiceName -ErrorAction SilentlyContinue
  if (-not $existing) {
    Say "Windows service $ServiceName is not installed"
    return
  }
  if ($existing.Status -ne 'Stopped') { Stop-Service -Name $ServiceName -Force }
  & sc.exe delete $ServiceName | Out-Null
  if ($LASTEXITCODE -ne 0) { Fail "cannot remove the $ServiceName service" }
  Say "removed Windows service $ServiceName; data was left in place"
}

# Get-ReleaseBinary downloads and verifies a release and returns the path of
# its yt2aorg.exe below $Dir.
function Get-ReleaseBinary([string]$Base, [string]$Archive, [string]$Dir) {
  try {
    Get-File "$Base/checksums.txt" (Join-Path $Dir 'checksums.txt')
  } catch {
    if ($env:YT2AORG_DOWNLOAD_URL) { throw }
    Stop-WithoutRelease "cannot download $Base/checksums.txt (is this release published?)"
  }
  Get-File "$Base/$Archive" (Join-Path $Dir $Archive)

  $line = Get-Content (Join-Path $Dir 'checksums.txt') | Where-Object { ($_ -split '\s+')[1] -eq $Archive } | Select-Object -First 1
  if (-not $line) { Fail "$Archive is not listed in checksums.txt" }
  $expected = ($line -split '\s+')[0].ToLowerInvariant()
  $actual = (Get-FileHash -Algorithm SHA256 -LiteralPath (Join-Path $Dir $Archive)).Hash.ToLowerInvariant()
  if ($expected -ne $actual) { Fail "checksum mismatch for $Archive (expected $expected, got $actual)" }
  Say 'checksum verified'

  $extract = Join-Path $Dir 'x'
  Expand-Archive -LiteralPath (Join-Path $Dir $Archive) -DestinationPath $extract
  $exe = Join-Path $extract "$Name.exe"
  if (-not (Test-Path -LiteralPath $exe -PathType Leaf)) { Fail "$Archive does not contain $Name.exe" }
  return $exe
}

# Install-ServiceTools runs setup for the service. The tools go to $ToolsHome,
# which only administrators can change, and the keys to the service home. Setup
# must not use the service home for its tools: it runs what it finds there, and
# this prompt is elevated.
function Install-ServiceTools([string]$Target, [string]$ToolsHome) {
  $serviceHome = Initialize-WindowsServiceHome
  $oldHome = $env:YT2AORG_HOME
  $oldIaConfig = $env:IA_CONFIG_FILE
  try {
    $env:YT2AORG_HOME = $toolsHome
    $env:IA_CONFIG_FILE = Join-Path $serviceHome 'ia.ini'
    Invoke-Setup $Target
    Say "setup checked the tools and the keys only; the service has its own config.yaml and work directory in $serviceHome"
  } finally {
    $env:YT2AORG_HOME = $oldHome
    $env:IA_CONFIG_FILE = $oldIaConfig
  }
  Protect-ServiceTools $serviceHome
}

function Install-Yt2aorg {
  if ($Binary) {
    if ($Version -ne 'latest') { Fail 'use either -Version or -Binary, not both' }
    if (-not (Test-Path -LiteralPath $Binary -PathType Leaf)) { Fail "$Binary does not exist; build it with 'go build' first" }
    Say "installing the local build $Binary into $BinDir (no release checksum to verify)"
  } else {
    $arch = Get-Arch
    $tag = Resolve-Version $Version
    $archive = "${Name}_$($tag.TrimStart('v'))_windows_${arch}.zip"
    $base = if ($env:YT2AORG_DOWNLOAD_URL) { $env:YT2AORG_DOWNLOAD_URL } else { "https://github.com/$Repo/releases/download/$tag" }
    Say "installing $Name $tag for windows/$arch into $BinDir"
  }
  if ($DryRun) {
    if (-not $Binary) { Say "dry run: would download $base/$archive" }
    if ($Service) { Say "dry run: would install the $ServiceName Windows service" }
    return
  }
  if ($Service) { Assert-Administrator }

  $tmp = Join-Path ([IO.Path]::GetTempPath()) ("yt2aorg-" + [Guid]::NewGuid())
  New-Item -ItemType Directory -Path $tmp | Out-Null
  try {
    $exe = if ($Binary) { $Binary } else { Get-ReleaseBinary $base $archive $tmp }

    # Only a verified binary may stop the running service.
    if ($Service) {
      $existingService = Get-Service -Name $ServiceName -ErrorAction SilentlyContinue
      if ($existingService -and $existingService.Status -ne 'Stopped') {
        Stop-Service -Name $ServiceName -Force
      }
    }
    New-Item -ItemType Directory -Force -Path $BinDir | Out-Null
    $target = Join-Path $BinDir "$Name.exe"
    Copy-Item -LiteralPath $exe -Destination "$target.new" -Force
    Move-Item -LiteralPath "$target.new" -Destination $target -Force
    Say ("installed " + (& $target version))
    Add-ToUserPath $BinDir

    if ($Service) {
      $toolsHome = Join-Path $BinDir 'tools'
      if (-not $NoSetup) { Install-ServiceTools $target $toolsHome }
      Install-WindowsService $target $toolsHome
    } elseif (-not $NoSetup) {
      Invoke-Setup $target
    }
  } finally {
    Remove-Item -LiteralPath $tmp -Recurse -Force -ErrorAction SilentlyContinue
  }
}

function Uninstall-Yt2aorg {
  $target = Join-Path $BinDir "$Name.exe"
  if (-not (Test-Path -LiteralPath $target)) {
    Say "nothing to remove at $target"
    return
  }
  if ($DryRun) {
    Say "dry run: would remove $target"
    return
  }
  Remove-Item -LiteralPath $target -Force
  Say "removed $target (configuration and data directories were left in place)"
}

if ($Uninstall) {
  if ($Service) { Uninstall-WindowsService }
  Uninstall-Yt2aorg
} else {
  Install-Yt2aorg
}
