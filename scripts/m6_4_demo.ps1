# M6-4 / M7 Windows PowerShell quick start for the no-Docker demo.
# Requires Git for Windows (Git Bash) and Go 1.23+. Run from any directory:
#   powershell -NoProfile -ExecutionPolicy Bypass -File scripts\m6_4_demo.ps1
# WSL is different: inside WSL run `bash scripts/m6_4_demo.sh` directly.
$ErrorActionPreference = "Stop"

$script = Join-Path $PSScriptRoot "m6_4_demo.sh"
if (-not (Test-Path $script)) {
    Write-Error "missing demo script: $script"
    exit 2
}

$bash = $null
$bashCmd = Get-Command bash.exe -ErrorAction SilentlyContinue
if ($null -ne $bashCmd) {
    $bash = $bashCmd.Source
}
if ($null -eq $bash) {
    $candidates = @(
        (Join-Path $env:ProgramFiles "Git\bin\bash.exe"),
        (Join-Path ${env:ProgramFiles(x86)} "Git\bin\bash.exe"),
        (Join-Path $env:LOCALAPPDATA "Programs\Git\bin\bash.exe")
    )
    foreach ($candidate in $candidates) {
        if ($candidate -and (Test-Path $candidate)) {
            $bash = $candidate
            break
        }
    }
}
if ($null -eq $bash) {
    $gitCmd = Get-Command git.exe -ErrorAction SilentlyContinue
    if ($null -ne $gitCmd) {
        $gitDir = Split-Path -Parent (Split-Path -Parent $gitCmd.Source)
        $candidate = Join-Path $gitDir "bin\bash.exe"
        if (Test-Path $candidate) { $bash = $candidate }
    }
}
if ($null -eq $bash) {
    Write-Error "Git Bash not found. Install Git for Windows, or run scripts/m6_4_demo.sh inside Git Bash/WSL."
    exit 2
}

Write-Host "Using Git Bash: $bash"
Write-Host "Script (LF bash): $script"
& $bash $script @args
exit $LASTEXITCODE
