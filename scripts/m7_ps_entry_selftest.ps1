# M7-02 §A: self-test for scripts/m6_4_demo.ps1 discovery/quoting/exit code.
# Uses only temporary stand-in directories; never changes PATH, Git config or
# system settings outside this process. Run with Windows PowerShell:
#   powershell -NoProfile -ExecutionPolicy Bypass -File scripts\m7_ps_entry_selftest.ps1
$ErrorActionPreference = "Stop"

$repo = (Resolve-Path (Join-Path $PSScriptRoot "..")).Path
$ps1Source = Join-Path $repo "scripts\m6_4_demo.ps1"
$powershellExe = (Get-Command powershell.exe -ErrorAction Stop).Source
$goExe = (Get-Command go.exe -ErrorAction Stop).Source
$gitRoot = $null
$realBash = $null
foreach ($gitCmd in @(Get-Command git.exe -All -ErrorAction SilentlyContinue)) {
    if ($null -eq $gitCmd -or -not $gitCmd.Source) { continue }
    $root = Split-Path -Parent (Split-Path -Parent $gitCmd.Source)
    if ((Split-Path -Leaf $root) -ieq "mingw64" -or (Split-Path -Leaf $root) -ieq "mingw32") {
        $root = Split-Path -Parent $root
    }
    $candidate = Join-Path $root "bin\bash.exe"
    if (Test-Path -LiteralPath $candidate -PathType Leaf) {
        $sys = (& $candidate -c 'uname -s' 2>$null | Out-String).Trim()
        if ($sys -match '^(MINGW|MSYS|CYGWIN)') {
            $gitRoot = $root
            $realBash = $candidate
            break
        }
    }
}
if ($null -eq $realBash) { throw "self-test requires a Git for Windows install with bin\bash.exe on PATH" }
$systemRoot = $env:SystemRoot
$basePath = "$systemRoot\System32;$systemRoot"

$tmp = Join-Path ([System.IO.Path]::GetTempPath()) ("m7_ps_selftest_" + [Guid]::NewGuid().ToString("N"))
New-Item -ItemType Directory -Path $tmp | Out-Null
$script:failures = 0
$saved = @{
    Path = $env:Path
    ProgramFiles = $env:ProgramFiles
    ProgramFilesX86 = ${env:ProgramFiles(x86)}
    LocalAppData = $env:LOCALAPPDATA
    StubMode = $env:M7_STUB_MODE
    FixtureExit = $env:M7_FIXTURE_EXIT
}

function Restore-Env {
    $env:Path = $saved.Path
    $env:ProgramFiles = $saved.ProgramFiles
    ${env:ProgramFiles(x86)} = $saved.ProgramFilesX86
    $env:LOCALAPPDATA = $saved.LocalAppData
    $env:M7_STUB_MODE = $saved.StubMode
    $env:M7_FIXTURE_EXIT = $saved.FixtureExit
}

function Write-Lf([string]$Path, [string]$Text) {
    $utf8 = New-Object System.Text.UTF8Encoding($false)
    [System.IO.File]::WriteAllText($Path, $Text.Replace("`r`n", "`n"), $utf8)
}

function New-Fixture {
    param([string]$Name, [int]$ExitCode = 0)
    $dir = Join-Path $tmp $Name
    $scripts = Join-Path $dir "scripts"
    New-Item -ItemType Directory -Path $scripts -Force | Out-Null
    Copy-Item -LiteralPath $ps1Source -Destination (Join-Path $scripts "m6_4_demo.ps1")
    $sh = @"
#!/usr/bin/env bash
echo "FIXTURE_MARKER OK script=`$0 args=`$*"
if [ "`${M7_FIXTURE_EXIT:-0}" != "0" ]; then
  exit "`${M7_FIXTURE_EXIT}"
fi
exit 0
"@
    Write-Lf (Join-Path $scripts "m6_4_demo.sh") $sh
    return $scripts
}

function Invoke-Case {
    param([string]$Name, [string]$Ps1, [hashtable]$Env, [int]$ExpectExit, [string[]]$MustContain = @(), [string[]]$MustNotContain = @())
    Restore-Env
    $psi = New-Object System.Diagnostics.ProcessStartInfo
    $psi.FileName = $powershellExe
    $psi.Arguments = '-NoProfile -ExecutionPolicy Bypass -File "' + $Ps1 + '"'
    $psi.UseShellExecute = $false
    $psi.RedirectStandardOutput = $true
    $psi.RedirectStandardError = $true
    $psi.CreateNoWindow = $true
    foreach ($kv in $Env.GetEnumerator()) {
        $envName = $kv.Key
        if ($envName -eq "ProgramFilesX86") { $envName = "ProgramFiles(x86)" }
        $psi.EnvironmentVariables[$envName] = [string]$kv.Value
    }
    $proc = [System.Diagnostics.Process]::Start($psi)
    $outTask = $proc.StandardOutput.ReadToEndAsync()
    $errTask = $proc.StandardError.ReadToEndAsync()
    $proc.WaitForExit()
    $rc = $proc.ExitCode
    $out = $outTask.Result + $errTask.Result
    $ok = ($rc -eq $ExpectExit)
    foreach ($needle in $MustContain) { if ($out -notlike ("*" + $needle + "*")) { $ok = $false } }
    foreach ($needle in $MustNotContain) { if ($out -like ("*" + $needle + "*")) { $ok = $false } }
    if ($ok) {
        Write-Host ("PASS {0} (rc={1})" -f $Name, $rc)
    } else {
        Write-Host ("FAIL {0}: rc={1} want={2}" -f $Name, $rc, $ExpectExit)
        Write-Host $out
        $script:failures++
    }
    return $out
}

try {
    # Tiny Go stand-ins: WSL bash (reports Linux, refuses scripts) and an
    # MSYS-like Git Bash (reports MINGW64 and prints the fixture marker).
    $stubSrcDir = Join-Path $tmp "stubsrc"
    New-Item -ItemType Directory -Path $stubSrcDir | Out-Null
    Write-Lf (Join-Path $stubSrcDir "go.mod") "module m7psstub`n`ngo 1.21`n"
    $stubGo = @'
package main

import (
	"fmt"
	"os"
)

func main() {
	mode := os.Getenv("M7_STUB_MODE")
	if mode == "wsl" {
		if len(os.Args) >= 3 && os.Args[1] == "-c" && os.Args[2] == "uname -s" {
			fmt.Println("Linux")
			return
		}
		fmt.Fprintln(os.Stderr, "wsl stand-in refuses script")
		os.Exit(127)
	}
	if len(os.Args) >= 3 && os.Args[1] == "-c" && os.Args[2] == "uname -s" {
		fmt.Println("MINGW64_NT-10.0")
		return
	}
	fmt.Println("FIXTURE_MARKER OK")
}
'@
    Write-Lf (Join-Path $stubSrcDir "main.go") $stubGo
    $stubExe = Join-Path $tmp "bashstub.exe"
    Push-Location $stubSrcDir
    try {
        & $goExe build -o $stubExe . | Out-Null
        if ($LASTEXITCODE -ne 0) { throw "failed to build stand-in bash.exe" }
    } finally { Pop-Location }

    $wslDir = Join-Path $tmp "wslbin"
    $onlyBashDir = Join-Path $tmp "onlybash"
    $emptyDir = Join-Path $tmp "empty"
    New-Item -ItemType Directory -Path $wslDir, $onlyBashDir, $emptyDir | Out-Null
    Copy-Item -LiteralPath $stubExe -Destination (Join-Path $wslDir "bash.exe")
    Copy-Item -LiteralPath $stubExe -Destination (Join-Path $onlyBashDir "bash.exe")

    $fx = New-Fixture "fixture"
    $fxPs1 = Join-Path $fx "m6_4_demo.ps1"
    $baseEnv = @{ ProgramFiles = $emptyDir; ProgramFilesX86 = $emptyDir; LocalAppData = $emptyDir; M7_PS_TEST_NO_STANDARD_DIRS = "1"; M7_STUB_MODE = "wsl" }

    # 1) WSL bash first on PATH, real git.exe later: must pick Git Bash.
    $e = $baseEnv.Clone()
    $e["Path"] = "$wslDir;$systemRoot\System32;$systemRoot;$gitRoot\cmd"
    $out = Invoke-Case "wsl-first-in-path" $fxPs1 $e 0 @("Using Git Bash:", "FIXTURE_MARKER OK") @($wslDir + "\bash.exe")
    if ($out -notlike ("*Using Git Bash: " + $realBash + "*")) {
        Write-Host ("FAIL wsl-first-in-path selected wrong bash: {0}" -f $out)
        $script:failures++
    }

    # 2) WSL bash on PATH, no git.exe, no standard Git install: clear error, no WSL execution.
    $e = $baseEnv.Clone()
    $e["Path"] = "$wslDir;$systemRoot\System32;$systemRoot"
    $null = Invoke-Case "wsl-only-rejected" $fxPs1 $e 2 @("Git Bash (Git for Windows) not found") @("FIXTURE_MARKER")

    # 3) No bash/git anywhere: clear error and exit code.
    $e = $baseEnv.Clone()
    $e["Path"] = $emptyDir
    $null = Invoke-Case "no-bash" $fxPs1 $e 2 @("Git Bash (Git for Windows) not found") @("FIXTURE_MARKER")

    # 4) Git for Windows installation path contains spaces (directory junction).
    $spaceRoot = Join-Path $tmp "Git Install With Space"
    New-Item -ItemType Directory -Path $spaceRoot | Out-Null
    $spaceGit = Join-Path $spaceRoot "Git"
    New-Item -ItemType Junction -Path $spaceGit -Target $gitRoot | Out-Null
    $e = $baseEnv.Clone()
    $e["Path"] = "$($spaceGit)\cmd;$systemRoot\System32;$systemRoot"
    $out = Invoke-Case "path-with-spaces" $fxPs1 $e 0 @("Using Git Bash:", "FIXTURE_MARKER OK")
    if ($out -notlike ("*Using Git Bash: " + $spaceGit + "\bin\bash.exe*")) {
        Write-Host ("FAIL path-with-spaces did not use spaced install path: {0}" -f $out)
        $script:failures++
    }

    # 5) Only a Git-Bash-like bash.exe on PATH (no git.exe): accepted after shell type probe.
    $e = $baseEnv.Clone()
    $e["M7_STUB_MODE"] = "gitbash"
    $e["Path"] = "$onlyBashDir;$systemRoot\System32;$systemRoot"
    $null = Invoke-Case "only-git-bash-on-path" $fxPs1 $e 0 @("Using Git Bash:", "FIXTURE_MARKER OK")

    # 6) Child process non-zero exit code must be propagated.
    $e = $baseEnv.Clone()
    $e["Path"] = "$gitRoot\cmd;$systemRoot\System32;$systemRoot"
    $e["M7_FIXTURE_EXIT"] = "7"
    $null = Invoke-Case "child-nonzero-exit" $fxPs1 $e 7 @("FIXTURE_MARKER OK")

    # 7) Launch from a non-project current directory via absolute path.
    $e = $baseEnv.Clone()
    $e["Path"] = "$gitRoot\cmd;$systemRoot\System32;$systemRoot"
    Push-Location $tmp
    try {
        $null = Invoke-Case "non-project-cwd" $fxPs1 $e 0 @("FIXTURE_MARKER OK")
    } finally { Pop-Location }
} finally {
    Restore-Env
    if (Test-Path -LiteralPath $tmp) {
        Remove-Item -LiteralPath $tmp -Recurse -Force
    }
}

if ($script:failures -ne 0) {
    [Console]::Error.WriteLine("PS_ENTRY_SELFTEST_FAIL failures=$($script:failures)")
    exit 1
}
Write-Host "PS_ENTRY_SELFTEST_OK cases=7"
