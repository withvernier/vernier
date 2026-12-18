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

if ($env:VRN_BASE_URL) {
    $BaseUrl = $env:VRN_BASE_URL.TrimEnd("/")
} elseif ($Version -eq "latest") {
    $BaseUrl = "https://github.com/$Repo/releases/latest/download"
} else {
    $BaseUrl = "https://github.com/$Repo/releases/download/$Version"
}

$Headers = @{}
if ($env:GITHUB_TOKEN) {
    $Headers["Authorization"] = "Bearer $($env:GITHUB_TOKEN)"
}

$TmpDir = Join-Path ([System.IO.Path]::GetTempPath()) ("vrn-install-" + [System.Guid]::NewGuid().ToString("N"))
New-Item -ItemType Directory -Path $TmpDir -Force | Out-Null

try {
    $ChecksumsPath = Join-Path $TmpDir "checksums.txt"
    Invoke-WebRequest -Uri "$BaseUrl/checksums.txt" -OutFile $ChecksumsPath -Headers $Headers -UseBasicParsing
    $ChecksumsLines = Get-Content -Path $ChecksumsPath

    function Install-CtxBinary {
        param(
            [Parameter(Mandatory=$true)][string]$AssetName,
            [Parameter(Mandatory=$true)][string]$TargetName
        )

        $TmpBin = Join-Path $TmpDir $AssetName
        Invoke-WebRequest -Uri "$BaseUrl/$AssetName" -OutFile $TmpBin -Headers $Headers -UseBasicParsing

        $Expected = $null
        foreach ($Line in $ChecksumsLines) {
            if ($Line -match "^\s*([0-9a-fA-F]{64})\s+\*?(.+?)\s*$") {
                if ($Matches[2] -eq $AssetName) {
                    $Expected = $Matches[1].ToLowerInvariant()
                    break
                }
            }
        }
        if (-not $Expected) {
            throw "Checksum entry not found for $AssetName"
        }

        $Actual = (Get-FileHash -Path $TmpBin -Algorithm SHA256).Hash.ToLowerInvariant()
        if ($Actual -ne $Expected) {
            throw "SHA-256 mismatch for $AssetName (expected $Expected, got $Actual)"
        }

        New-Item -ItemType Directory -Path $InstallDir -Force | Out-Null
        $TargetPath = Join-Path $InstallDir $TargetName
        Move-Item -Path $TmpBin -Destination $TargetPath -Force
        Write-Host "Installed $AssetName -> $TargetPath (SHA-256 verified)"
    }

    Install-CtxBinary -AssetName "vrn-windows-$Arch.exe" -TargetName "vrn.exe"
    Install-CtxBinary -AssetName "vrn-desk-windows-$Arch.exe" -TargetName "vrn-desk.exe"

    $UserPath = [Environment]::GetEnvironmentVariable("Path", "User")
    $PathEntries = @()
    if ($UserPath) {
        $PathEntries = $UserPath.Split(";") | Where-Object { $_ -ne "" }
    }
    if (-not ($PathEntries -contains $InstallDir)) {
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
    if (Test-Path $TmpDir) {
        Remove-Item -Path $TmpDir -Recurse -Force -ErrorAction SilentlyContinue
    }
}
