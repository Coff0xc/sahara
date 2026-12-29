#Requires -Version 7.2
[CmdletBinding()]
param([string[]]$Packages = @('./...'))

$ErrorActionPreference = 'Stop'
if (-not $IsWindows) { throw 'This runner requires Windows.' }

# Go's t.TempDir inherits the host TEMP ACL. Give all test databases their
# own root, even on workstations where TEMP is shared with another identity.
$parent = [System.IO.Path]::GetFullPath([System.IO.Path]::GetTempPath())
$name = 'sahara-tests-' + [guid]::NewGuid().ToString('N').Substring(0, 12)
$root = [System.IO.DirectoryInfo]::new((Join-Path $parent $name))
$acl = [System.Security.AccessControl.DirectorySecurity]::new()
$acl.SetAccessRuleProtection($true, $false)
$identities = @(
    [System.Security.Principal.WindowsIdentity]::GetCurrent().User
    [System.Security.Principal.SecurityIdentifier]::new('S-1-5-18')
    [System.Security.Principal.SecurityIdentifier]::new('S-1-5-32-544')
)
foreach ($identity in $identities) {
    $acl.AddAccessRule([System.Security.AccessControl.FileSystemAccessRule]::new(
        $identity, 'FullControl', 'ContainerInherit, ObjectInherit', 'None', 'Allow'))
}
if ($root.Exists) { throw 'Temporary directory already exists.' }
[System.IO.FileSystemAclExtensions]::Create($root, $acl)
$oldTemp, $oldTmp, $oldGo = $env:TEMP, $env:TMP, $env:GOTMPDIR
$oldProxy, $oldSumDB, $oldWork = $env:GOPROXY, $env:GOSUMDB, $env:GOWORK
$passed = $false
Push-Location -LiteralPath (Split-Path -Parent $PSScriptRoot)
try {
    $env:TEMP = $env:TMP = $env:GOTMPDIR = $root.FullName
    $env:GOPROXY = $env:GOWORK = 'off'
    # Resolve the cached module toolchain before going fully offline. A
    # bootstrap go.exe cannot verify an auto-selected toolchain with sumdb off.
    $toolRoot = go env GOROOT
    if ($LASTEXITCODE -ne 0 -or -not $toolRoot) { throw 'Local Go toolchain unavailable.' }
    $env:GOSUMDB = 'off'
    # The full app test package can exceed 20 minutes on slower hosted Windows
    # runners. Retain a per-package deadline within the 40-minute CI job budget.
    & (Join-Path $toolRoot 'bin/go.exe') test -count=1 -timeout=30m @Packages
    if ($LASTEXITCODE -ne 0) { throw "Go tests failed with exit code $LASTEXITCODE." }
    $passed = $true
}
finally {
    $env:TEMP, $env:TMP, $env:GOTMPDIR = $oldTemp, $oldTmp, $oldGo
    $env:GOPROXY, $env:GOSUMDB, $env:GOWORK = $oldProxy, $oldSumDB, $oldWork
    Pop-Location
    if ($passed -and (Test-Path -LiteralPath $root.FullName -PathType Container)) {
        $resolved = (Resolve-Path -LiteralPath $root.FullName).ProviderPath
        if ($resolved -eq (Join-Path $parent $name) -and
            -not ((Get-Item -LiteralPath $resolved).Attributes -band [IO.FileAttributes]::ReparsePoint)) {
            Remove-Item -LiteralPath $resolved -Recurse -Force
        }
    } elseif (-not $passed) {
        Write-Warning "Test run failed. Retained the private test directory at $($root.FullName)."
    }
}
