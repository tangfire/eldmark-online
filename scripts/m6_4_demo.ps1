# M6-4 / M7 Windows PowerShell quick start for the no-Docker demo.
# Requires Git for Windows (Git Bash) and Go 1.23+. Run from any directory:
#   powershell -NoProfile -ExecutionPolicy Bypass -File scripts\m6_4_demo.ps1
# WSL is different: inside WSL run `bash scripts/m6_4_demo.sh` directly.
$ErrorActionPreference = "Stop"

$script = Join-Path $PSScriptRoot "m6_4_demo.sh"
if (-not (Test-Path -LiteralPath $script -PathType Leaf)) {
    [Console]::Error.WriteLine("ERROR: missing demo script: $script")
    exit 2
}

function Get-GitRootFromGitExe {
    param([string]$GitExe)
    if ([string]::IsNullOrWhiteSpace($GitExe)) { return $null }
    $gitDir = Split-Path -Parent $GitExe
    $root = Split-Path -Parent $gitDir
    if ((Split-Path -Leaf $root) -ieq "mingw64" -or (Split-Path -Leaf $root) -ieq "mingw32") {
        $root = Split-Path -Parent $root
    }
    return $root
}

function Get-GitBashCandidates {
    $list = New-Object System.Collections.Generic.List[string]
    # 1) Git for Windows installs derived from every git.exe on PATH. This
    #    works even when C:\Windows\System32\bash.exe (the WSL launcher) comes
    #    first and when Git for Windows is not in a default directory.
    $gitCmds = @(Get-Command git.exe -All -ErrorAction SilentlyContinue)
    foreach ($gitCmd in $gitCmds) {
        if ($null -eq $gitCmd -or -not $gitCmd.Source) { continue }
        $gitRoot = Get-GitRootFromGitExe -GitExe $gitCmd.Source
        if ($gitRoot) {
            $list.Add((Join-Path $gitRoot "bin\bash.exe"))
            $list.Add((Join-Path $gitRoot "usr\bin\bash.exe"))
        }
    }
    # 2) bash.exe on PATH (validated below so a WSL launcher is rejected).
    $bashCmds = @(Get-Command bash.exe -All -ErrorAction SilentlyContinue)
    foreach ($bashCmd in $bashCmds) {
        if ($null -ne $bashCmd -and $bashCmd.Source) {
            $list.Add($bashCmd.Source)
        }
    }
    # 3) Standard Git for Windows install locations. The env switch below is
    #    only a selftest seam (simulate a host without any Git for Windows).
    if (-not $env:M7_PS_TEST_NO_STANDARD_DIRS) {
        if ($env:ProgramFiles) {
            $list.Add((Join-Path $env:ProgramFiles "Git\bin\bash.exe"))
        }
        if (${env:ProgramFiles(x86)}) {
            $list.Add((Join-Path ${env:ProgramFiles(x86)} "Git\bin\bash.exe"))
        }
        if ($env:LOCALAPPDATA) {
            $list.Add((Join-Path $env:LOCALAPPDATA "Programs\Git\bin\bash.exe"))
        }
    }
    return $list
}

function Test-GitBash {
    param([string]$Path)
    if ([string]::IsNullOrWhiteSpace($Path)) { return $false }
    if (-not (Test-Path -LiteralPath $Path -PathType Leaf)) { return $false }
    try {
        $full = [System.IO.Path]::GetFullPath($Path)
    } catch {
        return $false
    }
    if ((Split-Path -Leaf $full) -notmatch '^bash\.exe$') { return $false }
    # Reject the Windows WSL launcher outright.
    if ($env:SystemRoot) {
        foreach ($name in @("System32", "SysWOW64")) {
            $prefix = Join-Path $env:SystemRoot $name
            if ($full.StartsWith($prefix, [System.StringComparison]::OrdinalIgnoreCase)) {
                return $false
            }
        }
    }
    # Confirm the executable is actually an MSYS/MinGW Git Bash, not WSL bash
    # (WSL reports "Linux") or another shell.
    try {
        $probe = & $full -c 'uname -s' 2>$null
        $rc = $LASTEXITCODE
    } catch {
        return $false
    }
    if ($rc -ne 0) { return $false }
    $sys = (($probe | Out-String).Trim())
    return ($sys -match '^(MINGW|MSYS|CYGWIN)')
}

$bash = $null
foreach ($candidate in (Get-GitBashCandidates)) {
    if (Test-GitBash -Path $candidate) {
        $bash = [System.IO.Path]::GetFullPath($candidate)
        break
    }
}
if ($null -eq $bash) {
    [Console]::Error.WriteLine("ERROR: Git Bash (Git for Windows) not found.")
    [Console]::Error.WriteLine("Install Git for Windows (git.exe + bin\\bash.exe), or run scripts/m6_4_demo.sh inside Git Bash/WSL.")
    [Console]::Error.WriteLine("Note: C:\\Windows\\System32\\bash.exe is the WSL launcher, not Git Bash.")
    exit 2
}

Write-Host "Using Git Bash: $bash"
Write-Host "Script (LF bash): $script"
& $bash $script @args
if ($null -eq $LASTEXITCODE) { exit 1 }
exit $LASTEXITCODE
