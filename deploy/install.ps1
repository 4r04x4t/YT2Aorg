<#
.SYNOPSIS
  YT2Aorg installer for Windows.

.DESCRIPTION
  Downloads a yt2aorg release archive from GitHub, verifies its SHA-256
  checksum against the release's checksums.txt, and installs yt2aorg.exe.

.EXAMPLE
  powershell -ExecutionPolicy Bypass -File install.ps1
  powershell -ExecutionPolicy Bypass -File install.ps1 -Version v0.1.0 -BinDir C:\Tools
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
  [switch]$DryRun,
  [switch]$Uninstall
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'

$Repo = '4r04x4t/YT2Aorg'
$Name = 'yt2aorg'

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

function Install-Yt2aorg {
  $arch = Get-Arch
  $tag = Resolve-Version $Version
  $plain = $tag.TrimStart('v')
  $archive = "${Name}_${plain}_windows_${arch}.zip"
  $base = if ($env:YT2AORG_DOWNLOAD_URL) { $env:YT2AORG_DOWNLOAD_URL } else { "https://github.com/$Repo/releases/download/$tag" }

  Say "installing $Name $tag for windows/$arch into $BinDir"
  if ($DryRun) {
    Say "dry run: would download $base/$archive"
    return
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

    if (-not $NoSetup) { Invoke-Setup $target }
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

if ($Uninstall) { Uninstall-Yt2aorg } else { Install-Yt2aorg }
