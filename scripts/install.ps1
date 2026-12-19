param([switch]$ListAssets)

$ErrorActionPreference = "Stop"
$Repo = if ($env:VRN_REPO) {
    $env:VRN_REPO
} elseif ($env:VRN_GITHUB_REPO) {
    $env:VRN_GITHUB_REPO
} else {
    "withvernier/vernier"
}
$Version = if ($env:VRN_VERSION) { $env:VRN_VERSION } else { "latest" }
$InstallDir = if ($env:VRN_INSTALL_DIR) { $env:VRN_INSTALL_DIR } else { Join-Path $HOME ".local\bin" }
$RawArch = if ($env:PROCESSOR_ARCHITECTURE) { $env:PROCESSOR_ARCHITECTURE.ToUpperInvariant() } else { "AMD64" }
$Arch = switch ($RawArch) {
    "AMD64" { "amd64" }
    "ARM64" { "arm64" }
    default { throw "Unsupported Windows architecture: $RawArch" }
}
$Primary = "vrn-windows-$Arch.exe"
$Desk = "vrn-desk-windows-$Arch.exe"
if ($ListAssets) {
    $Primary
    $Desk
    exit 0
}

$ChecksumPin = $env:VRN_CHECKSUMS_SHA256
$LocalMirror = $false
$GitHubAuth = $false
if ($env:VRN_BASE_URL) {
    $BaseUrl = $env:VRN_BASE_URL.TrimEnd("/")
    if ($ChecksumPin -notmatch '^[0-9a-fA-F]{64}$') {
        throw "VRN_BASE_URL requires an independently obtained VRN_CHECKSUMS_SHA256"
    }
    $MirrorUri = [Uri]$BaseUrl
    $LocalMirror = $MirrorUri.Scheme -eq "http" -and $MirrorUri.Host -eq "127.0.0.1"
} else {
    $GitHubAuth = [bool]$env:GITHUB_TOKEN
    if ($Version -eq "latest") {
        $BaseUrl = "https://github.com/$Repo/releases/latest/download"
    } else {
        $BaseUrl = "https://github.com/$Repo/releases/download/$Version"
    }
}
if ($ChecksumPin -and $ChecksumPin -notmatch '^[0-9a-fA-F]{64}$') {
    throw "VRN_CHECKSUMS_SHA256 must contain 64 hexadecimal digits"
}

Add-Type -AssemblyName System.Net.Http
$Handler = [System.Net.Http.HttpClientHandler]::new()
$Handler.AllowAutoRedirect = $false
$Client = [System.Net.Http.HttpClient]::new($Handler)
$TmpDir = Join-Path ([System.IO.Path]::GetTempPath()) ("vrn-install-" + [System.Guid]::NewGuid().ToString("N"))

function Receive-ReleaseFile([Uri]$Url, [string]$OutputPath) {
    $SendToken = $GitHubAuth
    for ($Redirects = 0; $Redirects -le 50; $Redirects++) {
        $Https = $Url.Scheme -eq "https"
        if (-not $Https -and -not ($LocalMirror -and $Url.Scheme -eq "http" -and $Url.Host -eq "127.0.0.1")) {
            throw "Download requires HTTPS outside a pinned loopback mirror"
        }
        if ($Url.UserInfo) { throw "Credentials embedded in download URLs are not supported" }
        $SendToken = $SendToken -and $Https -and $Url.IdnHost -eq "github.com" -and $Url.IsDefaultPort
        $Request = [System.Net.Http.HttpRequestMessage]::new([System.Net.Http.HttpMethod]::Get, $Url)
        try {
            if ($SendToken) {
                $Request.Headers.Authorization = [System.Net.Http.Headers.AuthenticationHeaderValue]::new("Bearer", $env:GITHUB_TOKEN)
            }
            $Response = $Client.SendAsync($Request, [System.Net.Http.HttpCompletionOption]::ResponseHeadersRead).GetAwaiter().GetResult()
            try {
                if ([int]$Response.StatusCode -eq 200) {
                    $Output = [System.IO.File]::Create($OutputPath)
                    try { $null = $Response.Content.CopyToAsync($Output).GetAwaiter().GetResult() } finally { $Output.Dispose() }
                    return
                }
                if ([int]$Response.StatusCode -notin @(301, 302, 303, 307, 308) -or -not $Response.Headers.Location) {
                    throw "Download failed with HTTP $([int]$Response.StatusCode)"
                }
                $Url = [Uri]::new($Url, $Response.Headers.Location)
            } finally { $Response.Dispose() }
        } finally { $Request.Dispose() }
    }
    throw "Too many download redirects"
}

function Confirm-ReleaseBinary([string]$AssetName) {
    $TmpBin = Join-Path $TmpDir $AssetName
    Receive-ReleaseFile "$BaseUrl/$AssetName" $TmpBin
    $Expected = $null
    foreach ($Line in $ChecksumsLines) {
        if ($Line -match "^\s*([0-9a-fA-F]{64})\s+\*?(.+?)\s*$" -and $Matches[2] -eq $AssetName) {
            $Expected = $Matches[1]
            break
        }
    }
    if (-not $Expected) {
        throw "Checksum entry not found for $AssetName"
    }
    $Actual = (Get-FileHash -Path $TmpBin -Algorithm SHA256).Hash
    if ($Actual -ne $Expected) {
        throw "SHA-256 mismatch for $AssetName (expected $Expected, got $Actual)"
    }
}

try {
    New-Item -ItemType Directory -Path $TmpDir | Out-Null
    $ChecksumsPath = Join-Path $TmpDir "checksums.txt"
    Receive-ReleaseFile "$BaseUrl/checksums.txt" $ChecksumsPath
    if ($ChecksumPin -and (Get-FileHash -Path $ChecksumsPath -Algorithm SHA256).Hash -ne $ChecksumPin) {
        throw "SHA-256 mismatch for checksums.txt"
    }
    $ChecksumsLines = Get-Content -Path $ChecksumsPath
    Confirm-ReleaseBinary $Primary
    Confirm-ReleaseBinary $Desk
    New-Item -ItemType Directory -Path $InstallDir -Force | Out-Null
    Move-Item -Path (Join-Path $TmpDir $Primary) -Destination (Join-Path $InstallDir "vrn.exe") -Force
    Move-Item -Path (Join-Path $TmpDir $Desk) -Destination (Join-Path $InstallDir "vrn-desk.exe") -Force
    Write-Host "Installed vrn.exe and vrn-desk.exe into $InstallDir (SHA-256 verified)"

    $UserPath = [Environment]::GetEnvironmentVariable("Path", "User")
    $PathEntries = if ($UserPath) { $UserPath.Split(";") | Where-Object { $_ -ne "" } } else { @() }
    if ($PathEntries -notcontains $InstallDir) {
        $NewUserPath = if ($UserPath) { "$UserPath;$InstallDir" } else { $InstallDir }
        [Environment]::SetEnvironmentVariable("Path", $NewUserPath, "User")
        Write-Host "Added $InstallDir to User PATH. Restart your terminal to use vrn."
    }
    Write-Host ""
    Write-Host "Next steps:"
    Write-Host "  1. vrn setup     # configure skills, rules, and local binaries"
    Write-Host "  2. vrn init      # initialize OpenSpec and harness hooks in your repo"
    Write-Host "  3. vrn doctor    # verify PostgreSQL, Git, hooks, and vrn-desk"
} finally {
    $Client.Dispose()
    if (Test-Path $TmpDir) {
        Remove-Item -Path $TmpDir -Recurse -Force -ErrorAction SilentlyContinue
    }
}
