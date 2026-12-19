param(
  [scriptblock]$HttpTransport = $null,
  [switch]$NetworkDisabled
)

$ErrorActionPreference = "Stop"

$Repo = if (Test-Path Env:RHIZOME_REPO) { $env:RHIZOME_REPO } else { "Odrin/rhizome-mcp" }
$Version = if (Test-Path Env:RHIZOME_VERSION) { $env:RHIZOME_VERSION } else { "latest" }
$InstallDir = if ($env:RHIZOME_INSTALL_DIR) { $env:RHIZOME_INSTALL_DIR } else { Join-Path $HOME ".local\bin" }
$BinName = "rhizome-mcp.exe"

function Test-SafeRepository {
  param([string]$Value)
  if ([string]::IsNullOrWhiteSpace($Value)) { return $false }
  if ($Value -match '[\s\?#%\\]') { return $false }
  $parts = $Value -split '/'
  if ($parts.Count -ne 2) { return $false }
  $owner = $parts[0]
  $repository = $parts[1]
  if ($owner.Length -lt 1 -or $owner.Length -gt 39) { return $false }
  if ($owner -notmatch '^[A-Za-z0-9](?:[A-Za-z0-9-]*[A-Za-z0-9])?$') { return $false }
  if ($repository -notmatch '^[A-Za-z0-9][A-Za-z0-9._-]*$') { return $false }
  if ($repository -eq "." -or $repository -eq ".." -or $repository.Contains("..")) { return $false }
  return $true
}

function Test-SafeTag {
  param([string]$Value)
  if ($Value -ceq "latest") { return $true }
  return Test-SafeResolvedTag $Value
}

function Test-SafeResolvedTag {
  param([string]$Value)
  if ($Value -ceq "latest") { return $false }
  if ($Value.Length -eq 0) { return $false }
  if ($Value -match '[^A-Za-z0-9._-]') { return $false }
  if ($Value -notmatch '^[A-Za-z0-9]') { return $false }
  if ($Value.Contains("..")) { return $false }
  return $true
}

function Normalize-UserPathEntry {
  param([AllowNull()][string]$Value)
  if ([string]::IsNullOrEmpty($Value)) { return "" }
  $normalized = ([string]$Value).Replace('/', '\')

  if ($normalized -match '^[A-Za-z]:\\$') {
    return $normalized
  }
  if ($normalized -match '^\\\\[^\\]+\\[^\\]+\\?$') {
    return $normalized.TrimEnd('\') + '\'
  }
  if ($normalized -match '^[A-Za-z]:$') {
    return $normalized
  }
  return $normalized.TrimEnd('\', '/')
}

function Get-UserPathSuggestion {
  param(
    [AllowNull()][string]$ExistingUserPath,
    [Parameter(Mandatory=$true)][string]$InstallDir
  )

  if ($InstallDir -match '[\r\n\p{C}]') {
    throw "Unsafe install directory: control characters are not allowed."
  }
  if ($InstallDir.Contains(";")) {
    throw "Unsafe install directory: semicolons are not allowed because User PATH uses ';' as a separator."
  }
  if ($null -ne $ExistingUserPath -and $ExistingUserPath -match '[\r\n\p{C}]') {
    throw "Unsafe existing User PATH: control characters are not allowed."
  }

  $normalizedInstallDir = Normalize-UserPathEntry -Value $InstallDir
  $alreadyIncluded = $false
  if (-not [string]::IsNullOrEmpty($ExistingUserPath)) {
    foreach ($entry in ($ExistingUserPath -split ';')) {
      if ([string]::IsNullOrEmpty($entry)) { continue }
      $normalizedEntry = Normalize-UserPathEntry -Value $entry
      if ($normalizedEntry.Equals($normalizedInstallDir, [StringComparison]::OrdinalIgnoreCase)) {
        $alreadyIncluded = $true
        break
      }
    }
  }

  $newUserPath = [string]$ExistingUserPath
  if (-not $alreadyIncluded) {
    if ([string]::IsNullOrEmpty($newUserPath)) {
      $newUserPath = $InstallDir
    } elseif ($newUserPath.EndsWith(";")) {
      $newUserPath = $newUserPath + $InstallDir
    } else {
      $newUserPath = $newUserPath + ";" + $InstallDir
    }
  }

  $quotedUserPath = "'" + $newUserPath.Replace("'", "''") + "'"
  return [pscustomobject]@{
    AlreadyIncluded = $alreadyIncluded
    NewUserPath = $newUserPath
    QuotedUserPath = $quotedUserPath
  }
}

if (-not (Test-SafeRepository $Repo)) {
  throw "Invalid RHIZOME_REPO: expected <safe-owner>/<safe-repository>, got '$Repo'."
}
if (-not (Test-SafeTag $Version)) {
  throw "Invalid RHIZOME_VERSION: expected latest or a safe one-segment ASCII release tag, got '$Version'."
}
if ($NetworkDisabled -and $null -eq $HttpTransport) {
  throw "Network-disabled execution requires an explicit HTTP transport."
}
if ($InstallDir.Contains(";")) {
  throw "Unsafe RHIZOME_INSTALL_DIR: semicolons are not allowed because User PATH uses ';' as a separator."
}

$os = "windows"
$rawArch = if ([string]::IsNullOrWhiteSpace($env:PROCESSOR_ARCHITEW6432)) {
  $env:PROCESSOR_ARCHITECTURE
} else {
  $env:PROCESSOR_ARCHITEW6432
}
$arch = switch ($rawArch.ToLowerInvariant()) {
  "amd64" { "amd64" }
  "arm64" { "arm64" }
  default { throw "Unsupported architecture: $rawArch" }
}

$tls12 = [Net.SecurityProtocolType]::Tls12
$existingTls = [Net.ServicePointManager]::SecurityProtocol
[Net.ServicePointManager]::SecurityProtocol = $existingTls -bor $tls12

function Test-HttpsUri {
  param([string]$Value)
  try {
    $uri = [Uri]$Value
    return $uri.IsAbsoluteUri -and $uri.Scheme.Equals("https", [StringComparison]::OrdinalIgnoreCase)
  } catch {
    return $false
  }
}

function Invoke-RawHttpsResponse {
  param(
    [Parameter(Mandatory=$true)][string]$Uri,
    [string]$UserAgent = "rhizome-mcp-installer/1"
  )
  if (-not (Test-HttpsUri $Uri)) {
    throw "Refusing non-HTTPS URL."
  }

  $request = [System.Net.HttpWebRequest]::Create([Uri]$Uri)
  $request.AllowAutoRedirect = $false
  $request.Method = "GET"
  $request.Timeout = 30000
  $request.ReadWriteTimeout = 30000
  $request.UserAgent = $UserAgent

  $response = $null
  try {
    $response = $request.GetResponse()
  } catch [System.Net.WebException] {
    $webError = $_.Exception
    if ($webError.Status -eq [System.Net.WebExceptionStatus]::Timeout) {
      if ($null -ne $webError.Response) { $webError.Response.Close() }
      throw "HTTPS request timed out."
    }
    if ($null -ne $webError.Response) {
      $response = $webError.Response
    } else {
      throw "HTTPS request failed."
    }
  } catch [System.Exception] {
    throw "Unexpected HTTPS request error: $($_.Exception.GetType().Name)"
  }

  $httpResponse = $response -as [System.Net.HttpWebResponse]
  if ($null -eq $httpResponse) {
    if ($null -ne $response) { $response.Close() }
    throw "HTTPS response was not an HTTP response."
  }

  $stream = $null
  try {
    $stream = $httpResponse.GetResponseStream()
  } catch [System.Exception] {
    $httpResponse.Close()
    throw "HTTPS response body could not be opened."
  }
  if ($null -eq $stream) {
    $httpResponse.Close()
    throw "HTTPS response body was missing."
  }

  return [pscustomobject]@{
    StatusCode = [int]$httpResponse.StatusCode
    Location = $httpResponse.Headers["Location"]
    Stream = $stream
    HttpResponse = $httpResponse
  }
}

function Invoke-HttpsWebRequest {
  param(
    [Parameter(Mandatory=$true)][string]$Uri,
    [string]$OutFile = $null,
    [AllowNull()][scriptblock]$HttpTransport = $null
  )
  if (-not (Test-HttpsUri $Uri)) {
    throw "Refusing non-HTTPS URL."
  }

  $current = $Uri
  for ($redirect = 0; $redirect -le 5; $redirect++) {
    if ($null -ne $HttpTransport) {
      $response = & $HttpTransport -Uri $current -UserAgent "rhizome-mcp-installer/1"
    } else {
      $response = Invoke-RawHttpsResponse -Uri $current -UserAgent "rhizome-mcp-installer/1"
    }
    $statusCode = [int]$response.StatusCode
    if ($statusCode -ge 300 -and $statusCode -le 399) {
      $location = $null
      if ($null -ne $response.Location) { $location = [string]$response.Location }
      if ([string]::IsNullOrWhiteSpace($location)) {
        $response.Stream.Close()
        $response.HttpResponse.Close()
        throw "HTTPS redirect response did not include a Location."
      }
      $resolved = $null
      if (-not [Uri]::TryCreate([Uri]$current, [string]$location, [ref]$resolved)) {
        $response.Stream.Close()
        $response.HttpResponse.Close()
        throw "HTTPS redirect location was malformed."
      }
      if ($null -eq $resolved -or -not (Test-HttpsUri $resolved.AbsoluteUri)) {
        $response.Stream.Close()
        $response.HttpResponse.Close()
        throw "Refusing non-HTTPS redirect location."
      }
      if ($redirect -eq 5) {
        $response.Stream.Close()
        $response.HttpResponse.Close()
        throw "Too many HTTPS redirects."
      }
      $response.Stream.Close()
      $response.HttpResponse.Close()
      $current = $resolved.AbsoluteUri
      continue
    }

    if ($statusCode -lt 200 -or $statusCode -gt 299) {
      $response.Stream.Close()
      $response.HttpResponse.Close()
      throw "HTTPS request returned HTTP $statusCode."
    }

    if (-not [string]::IsNullOrEmpty($OutFile)) {
      try {
        $output = [System.IO.File]::Open($OutFile, [System.IO.FileMode]::Create, [System.IO.FileAccess]::Write, [System.IO.FileShare]::None)
        $response.Stream.CopyTo($output)
        $output.Close()
      } catch [System.IO.IOException] {
        if ($null -ne $output) { $output.Close() }
        $response.Stream.Close()
        $response.HttpResponse.Close()
        throw "Failed to write downloaded HTTPS response."
      } catch [System.Exception] {
        if ($null -ne $output) { $output.Close() }
        $response.Stream.Close()
        $response.HttpResponse.Close()
        throw "Unexpected HTTPS response write error: $($_.Exception.GetType().Name)"
      }
      $response.Stream.Close()
      $response.HttpResponse.Close()
      return
    }

    try {
      $reader = [System.IO.StreamReader]::new($response.Stream)
      $content = $reader.ReadToEnd()
      $reader.Close()
    } catch [System.IO.IOException] {
      $response.Stream.Close()
      $response.HttpResponse.Close()
      throw "HTTPS response body could not be read."
    } catch [System.Exception] {
      $response.Stream.Close()
      $response.HttpResponse.Close()
      throw "Unexpected HTTPS response read error: $($_.Exception.GetType().Name)"
    }
    $response.HttpResponse.Close()
    return [pscustomobject]@{ StatusCode = $statusCode; Content = $content }
  }
  throw "Too many HTTPS redirects."
}

if ($Version -ceq "latest") {
  $releaseResponse = Invoke-HttpsWebRequest -Uri "https://api.github.com/repos/$Repo/releases/latest" -HttpTransport $HttpTransport
} else {
  $releaseResponse = Invoke-HttpsWebRequest -Uri "https://api.github.com/repos/$Repo/releases/tags/$Version" -HttpTransport $HttpTransport
}
try {
  $release = $releaseResponse.Content | ConvertFrom-Json
} catch {
  throw "Failed to parse release metadata JSON."
}

$tag = $release.tag_name
if (-not $tag) {
  throw "Failed to resolve release tag."
}
if (-not (Test-SafeResolvedTag ([string]$tag))) {
  throw "Invalid release tag resolved from GitHub API: '$tag'."
}

$versionNoPrefix = if ([string]$tag -cmatch '^v') { ([string]$tag).Substring(1) } else { [string]$tag }
$asset = "rhizome-mcp_${versionNoPrefix}_${os}_${arch}.zip"
$baseUrl = "https://github.com/$Repo/releases/download/$tag"
$archiveUrl = "$baseUrl/$asset"
$checksumUrl = "$archiveUrl.sha256"

$tmpDir = Join-Path ([System.IO.Path]::GetTempPath()) ("rhizome-install-" + [guid]::NewGuid().ToString("N"))
New-Item -ItemType Directory -Path $tmpDir | Out-Null
try {
  $archivePath = Join-Path $tmpDir $asset
  $checksumPath = "$archivePath.sha256"

  $null = Invoke-HttpsWebRequest -Uri $archiveUrl -OutFile $archivePath -HttpTransport $HttpTransport
  $null = Invoke-HttpsWebRequest -Uri $checksumUrl -OutFile $checksumPath -HttpTransport $HttpTransport

  if (-not (Test-Path -LiteralPath $checksumPath)) {
    throw "Checksum verification failed for ${asset}: missing checksum file"
  }
  $checksumText = Get-Content -Path $checksumPath -Raw
  if ([string]::IsNullOrWhiteSpace($checksumText)) {
    throw "Checksum verification failed for ${asset}: empty checksum"
  }
  $checksumLines = @($checksumText -split "\r?\n" | Where-Object { -not [string]::IsNullOrWhiteSpace($_) })
  if ($checksumLines.Count -ne 1) {
    throw "Checksum verification failed for ${asset}: malformed checksum"
  }
  $checksumLine = $checksumLines[0].Trim()
  if ($checksumLine -notmatch '(?i)^([0-9a-f]{64})(?:[ \t]+\*?\S.*)?$') {
    throw "Checksum verification failed for ${asset}: malformed checksum"
  }
  $expected = $Matches[1].ToLowerInvariant()
  $actual = (Get-FileHash -Path $archivePath -Algorithm SHA256).Hash.ToLowerInvariant()
  if ($expected.ToLowerInvariant() -ne $actual) {
    throw "Checksum verification failed for $asset"
  }

  New-Item -ItemType Directory -Path $InstallDir -Force | Out-Null
  Expand-Archive -Path $archivePath -DestinationPath $tmpDir -Force
  Copy-Item -Path (Join-Path $tmpDir $BinName) -Destination (Join-Path $InstallDir $BinName) -Force

  Write-Host "Installed $BinName $tag to $InstallDir"
  $userPath = [Environment]::GetEnvironmentVariable("Path", "User")
  $pathSuggestion = Get-UserPathSuggestion -ExistingUserPath $userPath -InstallDir $InstallDir
  $quotedUserPath = $pathSuggestion.QuotedUserPath

  if ($pathSuggestion.AlreadyIncluded) {
    Write-Host "PATH already includes $InstallDir"
  } else {
    Write-Host "$InstallDir is not in PATH."
  }
  Write-Host "To update the User-scope PATH without changing it now, run:"
  Write-Host "  [Environment]::SetEnvironmentVariable('Path', $quotedUserPath, 'User')"
} finally {
  Remove-Item -Recurse -Force $tmpDir -ErrorAction SilentlyContinue
}

