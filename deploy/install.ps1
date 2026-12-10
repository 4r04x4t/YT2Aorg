<#
.SYNOPSIS
  YT2Aorg installer for Windows.

.DESCRIPTION
  Downloads a yt2aorg release archive from GitHub, verifies its SHA-256
  checksum against the release's checksums.txt, and installs yt2aorg.exe.

.EXAMPLE
  powershell -ExecutionPolicy Bypass -File install.ps1
  powershell -ExecutionPolicy Bypass -File install.ps1 -Version v0.1.0 -BinDir C:\Tools
  powershell -ExecutionPolicy Bypass -File install.ps1 -Service
  powershell -ExecutionPolicy Bypass -File install.ps1 -Uninstall

.NOTES
  Environment: YT2AORG_DOWNLOAD_URL overrides the base URL of the release files
  (then -Version is required).
#>
[CmdletBinding()]
param(
  [string]$Version = $(if ($env:YT2AORG_VERSION) { $env:YT2AORG_VERSION } else { 'latest' }),
  [string]$BinDir = $(if ($env:YT2AORG_BIN_DIR) { $env:YT2AORG_BIN_DIR } else { Join-Path $env:LOCALAPPDATA 'Programs\yt2aorg' }),
  [switch]$NoSetup,
  [switch]$Service,
  [switch]$DryRun,
  [switch]$Uninstall
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'
if ($Service -and -not $env:YT2AORG_BIN_DIR) {
  $BinDir = Join-Path $env:ProgramFiles 'YT2Aorg'
}

$Repo = '4r04x4t/YT2Aorg'
$Name = 'yt2aorg'
$ServiceName = 'YT2Aorg'

function Say([string]$Message) { Write-Host "yt2aorg-install: $Message" }
function Fail([string]$Message) { throw "yt2aorg-install: error: $Message" }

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
    Fail 'cannot query the latest release (no release published yet?)'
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
  if ($current) { $parts = $current.Split(';') | Where-Object { $_ } }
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
    if ($LASTEXITCODE -ne 0) {
      Say "setup did not finish; the binary is installed. Run '$Name setup' again in a terminal to finish it"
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

function Protect-ServiceTools([string]$ServiceHome, [string]$InstallDir) {
  $source = Join-Path $ServiceHome 'bin'
  $destination = Join-Path $InstallDir 'tools'
  if (-not (Test-Path -LiteralPath $source -PathType Container)) { return }
  New-Item -ItemType Directory -Force -Path $destination | Out-Null
  Copy-Item -LiteralPath (Join-Path $source '*') -Destination $destination -Recurse -Force
  Remove-Item -LiteralPath $source -Recurse -Force
  Say "moved service tools into the administrator-owned install directory"
}

function Initialize-WindowsServiceHome {
  Assert-Administrator
  $serviceHome = if ($env:YT2AORG_HOME) { $env:YT2AORG_HOME } else { Join-Path $env:ProgramData 'YT2Aorg' }
  New-Item -ItemType Directory -Force -Path $serviceHome | Out-Null
  Set-ServiceHomeAcl $serviceHome
  return $serviceHome
}

function Install-WindowsService([string]$Target) {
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
  $serviceTools = Join-Path (Split-Path -Parent $Target) 'tools'
  New-ItemProperty -Path $key -Name Environment -PropertyType MultiString -Value @(
    "YT2AORG_HOME=$serviceHome",
    "IA_CONFIG_FILE=$serviceHome\ia.ini",
    "Path=$serviceTools;$env:Path"
  ) -Force | Out-Null
  Start-Service -Name $ServiceName
  Say "installed and started Windows service $ServiceName"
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

function Install-Yt2aorg {
  $arch = Get-Arch
  $tag = Resolve-Version $Version
  $plain = $tag.TrimStart('v')
  $archive = "${Name}_${plain}_windows_${arch}.zip"
  $base = if ($env:YT2AORG_DOWNLOAD_URL) { $env:YT2AORG_DOWNLOAD_URL } else { "https://github.com/$Repo/releases/download/$tag" }

  Say "installing $Name $tag for windows/$arch into $BinDir"
  if ($DryRun) {
    Say "dry run: would download $base/$archive"
    if ($Service) { Say "dry run: would install the $ServiceName Windows service" }
    return
  }
  if ($Service) {
    Assert-Administrator
    $existingService = Get-Service -Name $ServiceName -ErrorAction SilentlyContinue
    if ($existingService -and $existingService.Status -ne 'Stopped') {
      Stop-Service -Name $ServiceName -Force
    }
  }

  $tmp = Join-Path ([IO.Path]::GetTempPath()) ("yt2aorg-" + [Guid]::NewGuid())
  New-Item -ItemType Directory -Path $tmp | Out-Null
  try {
    Get-File "$base/checksums.txt" (Join-Path $tmp 'checksums.txt')
    Get-File "$base/$archive" (Join-Path $tmp $archive)

    $line = Get-Content (Join-Path $tmp 'checksums.txt') | Where-Object { ($_ -split '\s+')[1] -eq $archive } | Select-Object -First 1
    if (-not $line) { Fail "$archive is not listed in checksums.txt" }
    $expected = ($line -split '\s+')[0].ToLowerInvariant()
    $actual = (Get-FileHash -Algorithm SHA256 -LiteralPath (Join-Path $tmp $archive)).Hash.ToLowerInvariant()
    if ($expected -ne $actual) { Fail "checksum mismatch for $archive (expected $expected, got $actual)" }
    Say 'checksum verified'

    $extract = Join-Path $tmp 'x'
    Expand-Archive -LiteralPath (Join-Path $tmp $archive) -DestinationPath $extract
    $exe = Join-Path $extract "$Name.exe"
    if (-not (Test-Path -LiteralPath $exe -PathType Leaf)) { Fail "$archive does not contain $Name.exe" }

    New-Item -ItemType Directory -Force -Path $BinDir | Out-Null
    $target = Join-Path $BinDir "$Name.exe"
    Copy-Item -LiteralPath $exe -Destination "$target.new" -Force
    Move-Item -LiteralPath "$target.new" -Destination $target -Force
    Say ("installed " + (& $target version))
    Add-ToUserPath $BinDir

    if ($Service) {
      $serviceHome = Initialize-WindowsServiceHome
      $oldHome = $env:YT2AORG_HOME
      $oldIaConfig = $env:IA_CONFIG_FILE
      try {
        $env:YT2AORG_HOME = $serviceHome
        $env:IA_CONFIG_FILE = Join-Path $serviceHome 'ia.ini'
        if (-not $NoSetup) {
          Invoke-Setup $target
          Protect-ServiceTools $serviceHome $BinDir
        }
      } finally {
        $env:YT2AORG_HOME = $oldHome
        $env:IA_CONFIG_FILE = $oldIaConfig
      }
      Install-WindowsService $target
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
