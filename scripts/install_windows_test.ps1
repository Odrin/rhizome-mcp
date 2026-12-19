$ErrorActionPreference = "Stop"

$scriptPath = Join-Path $PSScriptRoot "install.ps1"
$testRoot = Join-Path ([System.IO.Path]::GetTempPath()) ("rhizome-install-ps-test-" + [guid]::NewGuid().ToString("N"))
New-Item -ItemType Directory -Path $testRoot | Out-Null

$savedRepo = $env:RHIZOME_REPO
$savedVersion = $env:RHIZOME_VERSION
$savedInstallDir = $env:RHIZOME_INSTALL_DIR
$savedProcessorArch = $env:PROCESSOR_ARCHITECTURE
$savedProcessorArch6432 = $env:PROCESSOR_ARCHITEW6432

$global:MockApiTag = "v1.2.3"
$global:MockApiMalformed = $false
$global:MockChecksum = ("a" * 64)
$global:MockHash = ("a" * 64)
$global:MockRedirectLocation = $null
$global:MockRedirectOnce = $false
$global:MockMissingLocation = $false
$global:MockRedirectCount = 0
$global:MockStatusCode = 200
$global:MockTimeout = $false
$global:MockDownloadedUris = New-Object System.Collections.Generic.List[string]
$global:MockUserAgents = New-Object System.Collections.Generic.List[string]
$global:MockClosedResponses = 0

function New-MockStream {
  param([byte[]]$Bytes)
  return [System.IO.MemoryStream]::new($Bytes)
}

function New-MockHttpResponse {
  param([System.IO.Stream]$Stream)
  $httpResponse = [pscustomobject]@{ }
  $httpResponse | Add-Member -MemberType ScriptMethod -Name Close -Value {
    $global:MockClosedResponses++
  }
  return [pscustomobject]@{
    StatusCode = [int]$global:MockStatusCode
    Location = $global:MockRedirectLocation
    Stream = $Stream
    HttpResponse = $httpResponse
  }
}

$MockHttpTransport = {
  param(
    [Parameter(Mandatory=$true)][string]$Uri,
    [string]$UserAgent = ""
  )

  $global:MockDownloadedUris.Add([string]$Uri)
  $global:MockUserAgents.Add([string]$UserAgent)
  if ([string]::IsNullOrWhiteSpace($UserAgent)) {
    throw "Mock HTTP request omitted User-Agent."
  }
  if ($global:MockTimeout) {
    throw "HTTPS request timed out."
  }
  if ($global:MockMissingLocation) {
    $global:MockStatusCode = 302
    $global:MockRedirectLocation = $null
    $global:MockRedirectCount++
    return New-MockHttpResponse -Stream (New-MockStream -Bytes ([byte[]]@()))
  }
  if ($global:MockRedirectLocation) {
    $global:MockRedirectCount++
    if (-not $global:MockRedirectOnce -or $global:MockRedirectCount -eq 1) {
      $global:MockStatusCode = 302
      return New-MockHttpResponse -Stream (New-MockStream -Bytes ([byte[]]@()))
    }
    $global:MockStatusCode = 200
  }

  $global:MockStatusCode = [int]$global:MockStatusCode
  $body = ""
  if ($Uri -like "https://api.github.com/*") {
    $body = if ($global:MockApiMalformed) { "{bad" } else { '{"tag_name":"' + $global:MockApiTag + '"}' }
  } elseif ($Uri.EndsWith(".sha256")) {
    $body = [string]$global:MockChecksum
  } else {
    $body = "fake archive"
  }
  $bytes = [System.Text.Encoding]::UTF8.GetBytes([string]$body)
  return New-MockHttpResponse -Stream (New-MockStream -Bytes $bytes)
}

function Get-FileHash {
  param([string]$Path, [string]$Algorithm)
  return [pscustomobject]@{ Hash = [string]$global:MockHash }
}

function Expand-Archive {
  param([string]$Path, [string]$DestinationPath, [switch]$Force)
  [System.IO.File]::WriteAllText((Join-Path $DestinationPath "rhizome-mcp.exe"), "fake binary")
}

function Invoke-Case {
  param(
    [string]$Repo = "Odrin/rhizome-mcp",
    [string]$Version = "latest",
    [string]$Checksum = ("a" * 64),
    [string]$Hash = ("a" * 64),
    [string]$ApiTag = "v1.2.3",
    [string]$RedirectLocation = $null,
    [bool]$RedirectOnce = $false,
    [bool]$ApiMalformed = $false,
    [int]$StatusCode = 200,
    [bool]$Timeout = $false,
    [bool]$MissingLocation = $false,
    [string]$InstallDirOverride = ""
  )

  $installDir = if ([string]::IsNullOrEmpty($InstallDirOverride)) {
    Join-Path $testRoot ("install-" + [guid]::NewGuid().ToString("N"))
  } else {
    $InstallDirOverride
  }
  $env:RHIZOME_REPO = $Repo
  $env:RHIZOME_VERSION = $Version
  $env:RHIZOME_INSTALL_DIR = $installDir
  $env:PROCESSOR_ARCHITECTURE = "amd64"
  $env:PROCESSOR_ARCHITEW6432 = "arm64"
  $global:MockChecksum = $Checksum
  $global:MockHash = $Hash
  $global:MockApiTag = $ApiTag
  $global:MockRedirectLocation = $RedirectLocation
  $global:MockRedirectOnce = $RedirectOnce
  $global:MockRedirectCount = 0
  $global:MockMissingLocation = $MissingLocation
  $global:MockApiMalformed = $ApiMalformed
  $global:MockStatusCode = $StatusCode
  $global:MockTimeout = $Timeout
  $global:MockDownloadedUris.Clear()
  $global:MockUserAgents.Clear()

  $output = ""
  $errorText = ""
  try {
    $output = (& $scriptPath -HttpTransport $MockHttpTransport -NetworkDisabled *>&1 | Out-String)
  } catch [System.Exception] {
    $errorText = $_.Exception.Message
  }
  return [pscustomobject]@{
    InstallDir = $installDir
    Output = $output
    Error = $errorText
  }
}

function Assert-True {
  param([bool]$Condition, [string]$Message)
  if (-not $Condition) { throw "FAIL: $Message" }
  Write-Host "PASS: $Message"
}

try {
  $env:RHIZOME_REPO = "Odrin/rhizome-mcp"
  $env:RHIZOME_VERSION = "latest"
  $env:RHIZOME_INSTALL_DIR = Join-Path $testRoot "pure-helper"
  $env:PROCESSOR_ARCHITECTURE = "amd64"
  $env:PROCESSOR_ARCHITEW6432 = "arm64"

  . $scriptPath -HttpTransport $MockHttpTransport -NetworkDisabled

  $empty = Get-UserPathSuggestion -ExistingUserPath $null -InstallDir "C:\Tools"
  Assert-True ($empty.NewUserPath -eq "C:\Tools") "empty User PATH adds install directory"
  $apostrophe = Get-UserPathSuggestion -ExistingUserPath "C:\Existing;C:\O'Brien" -InstallDir "C:\Tools"
  Assert-True ($apostrophe.QuotedUserPath.Contains("C:\O''Brien")) "apostrophe in existing User PATH is doubled"
  $duplicate = Get-UserPathSuggestion -ExistingUserPath "C:\Tools\;C:\TOOLS" -InstallDir "C:\Tools"
  Assert-True $duplicate.AlreadyIncluded "duplicate User PATH comparison ignores case and trailing slash"
  $driveRoot = Get-UserPathSuggestion -ExistingUserPath "C:" -InstallDir "C:\"
  Assert-True (-not $driveRoot.AlreadyIncluded) "drive-relative C: is not conflated with drive-root C:\"
  $uncRoot = Get-UserPathSuggestion -ExistingUserPath "\\server\share" -InstallDir "\\server\share\"
  Assert-True $uncRoot.AlreadyIncluded "UNC roots remain correctly recognized as roots"
  $preserved = Get-UserPathSuggestion -ExistingUserPath "C:\One;;C:\Two" -InstallDir "C:\Tools"
  Assert-True ($preserved.NewUserPath -eq "C:\One;;C:\Two;C:\Tools") "existing blank segments and entries are preserved exactly"
  $trailing = Get-UserPathSuggestion -ExistingUserPath "C:\One;" -InstallDir "C:\Tools"
  Assert-True ($trailing.NewUserPath -eq "C:\One;C:\Tools") "trailing separator is preserved without adding a duplicate separator"

  $newlineError = ""
  try {
    Get-UserPathSuggestion -ExistingUserPath "C:\One`r`nC:\Two" -InstallDir "C:\Tools" | Out-Null
  } catch [System.Exception] {
    $newlineError = $_.Exception.Message
  }
  Assert-True ($newlineError -match "Unsafe existing User PATH") "unsafe CR/LF in existing User PATH is rejected instead of rewritten"

  $quoteInjection = Get-UserPathSuggestion -ExistingUserPath "C:\Safe" -InstallDir "C:\Tools'O'Brien"
  Assert-True ($quoteInjection.QuotedUserPath.Contains("''")) "install directory quote injection is safely escaped"

  $semicolonError = ""
  try {
    Get-UserPathSuggestion -ExistingUserPath "C:\Safe" -InstallDir "C:\Tools;C:\Injected" | Out-Null
  } catch [System.Exception] {
    $semicolonError = $_.Exception.Message
  }
  Assert-True ($semicolonError -match "semicolons are not allowed") "InstallDir semicolon is rejected by the pure helper"

  $plain = Invoke-Case -Checksum ("a" * 64) -Hash ("a" * 64)
  Assert-True ($plain.Error -eq "" -and $plain.Output -match "Installed ") "plain checksum installs"
  Assert-True ($plain.Output -notmatch "StatusCode|\b200\b") "download status objects are discarded from installer output"
  Assert-True (($global:MockUserAgents | Where-Object { $_ -eq "rhizome-mcp-installer/1" }).Count -gt 0) "every GitHub HTTP call sends a nonempty installer User-Agent"

  $formatted = Invoke-Case -Checksum (("b" * 64) + "  rhizome-mcp_1.2.3_windows_arm64.zip") -Hash ("b" * 64)
  Assert-True ($formatted.Error -eq "") "sha256sum-style formatted digest is accepted"

  $emptyInstall = Join-Path $testRoot ("existing-empty-" + [guid]::NewGuid().ToString("N"))
  New-Item -ItemType Directory -Path $emptyInstall | Out-Null
  $existingPath = Join-Path $emptyInstall "rhizome-mcp.exe"
  [System.IO.File]::WriteAllText($existingPath, "existing binary")
  $emptyCase = Invoke-Case -Checksum "" -Hash ("a" * 64) -InstallDirOverride $emptyInstall
  Assert-True ($emptyCase.Error -match "empty checksum") "empty checksum returns an explicit error"
  Assert-True ([System.IO.File]::ReadAllText($existingPath) -eq "existing binary") "empty checksum preserves existing binary without rewriting the sentinel"

  $malformedInstall = Join-Path $testRoot ("malformed-" + [guid]::NewGuid().ToString("N"))
  New-Item -ItemType Directory -Path $malformedInstall | Out-Null
  $malformedPath = Join-Path $malformedInstall "rhizome-mcp.exe"
  [System.IO.File]::WriteAllText($malformedPath, "existing binary")
  $malformedCase = Invoke-Case -Checksum "63hexchars-not-a-digest" -Hash ("a" * 64) -InstallDirOverride $malformedInstall
  Assert-True ($malformedCase.Error -match "malformed checksum") "malformed checksum returns an explicit error"
  Assert-True ([System.IO.File]::ReadAllText($malformedPath) -eq "existing binary") "malformed checksum preserves existing binary"

  $mismatchInstall = Join-Path $testRoot ("mismatch-" + [guid]::NewGuid().ToString("N"))
  New-Item -ItemType Directory -Path $mismatchInstall | Out-Null
  $mismatchPath = Join-Path $mismatchInstall "rhizome-mcp.exe"
  [System.IO.File]::WriteAllText($mismatchPath, "existing binary")
  $mismatchCase = Invoke-Case -Checksum ("a" * 64) -Hash ("b" * 64) -InstallDirOverride $mismatchInstall
  Assert-True ($mismatchCase.Error -match "Checksum verification failed") "digest mismatch returns an explicit error"
  Assert-True ([System.IO.File]::ReadAllText($mismatchPath) -eq "existing binary") "digest mismatch preserves existing binary"

  $wow = Invoke-Case -ApiTag "v1.2.3"
  Assert-True (($global:MockDownloadedUris | Where-Object { $_ -like "*windows_arm64*" }).Count -gt 0) "WOW64 uses arm64"

  $doubleV = Invoke-Case -ApiTag "vv1.2.3"
  Assert-True (($global:MockDownloadedUris | Where-Object {
    $_ -eq "https://github.com/Odrin/rhizome-mcp/releases/download/vv1.2.3/rhizome-mcp_v1.2.3_windows_arm64.zip"
  }).Count -gt 0) "vv1.2.3 strips exactly one leading v from its asset version"

  $noLeadingV = Invoke-Case -ApiTag "release_2026"
  Assert-True (($global:MockDownloadedUris | Where-Object {
    $_ -eq "https://github.com/Odrin/rhizome-mcp/releases/download/release_2026/rhizome-mcp_release_2026_windows_arm64.zip"
  }).Count -gt 0) "tag without leading v keeps the full asset version"

  $uppercaseV = Invoke-Case -ApiTag "V1.2.3"
  Assert-True (($global:MockDownloadedUris | Where-Object {
    $_ -eq "https://github.com/Odrin/rhizome-mcp/releases/download/V1.2.3/rhizome-mcp_V1.2.3_windows_arm64.zip"
  }).Count -gt 0) "uppercase V is not stripped from the asset version"

  $semicolonCase = Invoke-Case -InstallDirOverride "C:\Tools;C:\Injected"
  Assert-True ($semicolonCase.Error -match "Unsafe RHIZOME_INSTALL_DIR.*semicolons") "InstallDir semicolon is rejected before download"
  Assert-True ($global:MockDownloadedUris.Count -eq 0) "semicolon InstallDir does not initiate HTTP calls"

  $maliciousTag = Invoke-Case -Version "../evil"
  Assert-True ($maliciousTag.Error -match "Invalid RHIZOME_VERSION") "malicious input tag is rejected"
  $maliciousRepo = Invoke-Case -Repo "Odrin/../evil"
  Assert-True ($maliciousRepo.Error -match "Invalid RHIZOME_REPO") "malicious repository is rejected"
  $safeRc = Invoke-Case -Version "v1.2.3-rc.1" -ApiTag "v1.2.3-rc.1"
  Assert-True ($safeRc.Error -eq "") "safe rc release tag is accepted"
  $maliciousResolved = Invoke-Case -ApiTag "../evil"
  Assert-True ($maliciousResolved.Error -match "Invalid release tag resolved") "malicious resolved tag is rejected"
  $resolvedLatest = Invoke-Case -ApiTag "latest"
  Assert-True ($resolvedLatest.Error -match "Invalid release tag resolved") "resolved latest sentinel is rejected"
  $uppercaseLatest = Invoke-Case -Version "LATEST" -ApiTag "LATEST"
  Assert-True ($uppercaseLatest.Error -eq "") "uppercase LATEST is a safe ordinary release tag"
  $malformedJson = Invoke-Case -ApiMalformed $true
  Assert-True ($malformedJson.Error -match "Failed to parse release metadata JSON") "malformed resolved metadata is rejected"

  $httpRedirect = Invoke-Case -RedirectLocation "http://example.invalid/archive.zip"
  Assert-True ($httpRedirect.Error -match "non-HTTPS redirect") "HTTP redirect location is rejected"

  $relativeRedirect = Invoke-Case -RedirectLocation "/relative.zip" -RedirectOnce $true
  Assert-True ($relativeRedirect.Error -eq "") "relative redirect follows one 302 and then 200"
  Assert-True ($global:MockDownloadedUris.Contains("https://api.github.com/relative.zip")) "relative redirect resolves to an absolute HTTPS URL"

  $missingLocation = Invoke-Case -MissingLocation $true
  Assert-True ($missingLocation.Error -match "did not include a Location") "missing redirect Location is rejected"
  $tooMany = Invoke-Case -RedirectLocation "https://example.invalid/next.zip"
  Assert-True ($tooMany.Error -match "Too many HTTPS redirects") "redirect count is bounded"
  $timeout = Invoke-Case -Timeout $true
  Assert-True ($timeout.Error -match "timed out") "HTTP timeout is surfaced"
  $nonSuccess = Invoke-Case -StatusCode 404
  Assert-True ($nonSuccess.Error -match "HTTP 404") "non-2xx response is rejected"
  Assert-True ($global:MockClosedResponses -gt 0) "redirect and failure paths close mocked response handles"

  $tlsBefore = [Net.ServicePointManager]::SecurityProtocol
  $tlsCase = Invoke-Case
  $tlsAfter = [Net.ServicePointManager]::SecurityProtocol
  Assert-True (($tlsAfter -band [Net.SecurityProtocolType]::Tls12) -ne 0) "TLS 1.2 is enabled"
  Assert-True (($tlsBefore -band [Net.SecurityProtocolType]::Tls12) -ne 0 -or $tlsAfter -ne $tlsBefore) "existing TLS protocols are preserved or extended"
} finally {
  if ($null -eq $savedRepo) { Remove-Item Env:RHIZOME_REPO -ErrorAction SilentlyContinue } else { $env:RHIZOME_REPO = $savedRepo }
  if ($null -eq $savedVersion) { Remove-Item Env:RHIZOME_VERSION -ErrorAction SilentlyContinue } else { $env:RHIZOME_VERSION = $savedVersion }
  if ($null -eq $savedInstallDir) { Remove-Item Env:RHIZOME_INSTALL_DIR -ErrorAction SilentlyContinue } else { $env:RHIZOME_INSTALL_DIR = $savedInstallDir }
  if ($null -eq $savedProcessorArch) { Remove-Item Env:PROCESSOR_ARCHITECTURE -ErrorAction SilentlyContinue } else { $env:PROCESSOR_ARCHITECTURE = $savedProcessorArch }
  if ($null -eq $savedProcessorArch6432) { Remove-Item Env:PROCESSOR_ARCHITEW6432 -ErrorAction SilentlyContinue } else { $env:PROCESSOR_ARCHITEW6432 = $savedProcessorArch6432 }
  Remove-Item -Recurse -Force $testRoot -ErrorAction SilentlyContinue
}
