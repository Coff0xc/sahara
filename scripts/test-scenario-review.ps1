# Runs only temporary synthetic control/sensor fixtures. No site is required.
[CmdletBinding()]
param(
    [switch]$Browser,
    [string]$Python = $env:SAHARA_UI_PYTHON,
    [string]$Chromium = $env:SAHARA_UI_CHROMIUM
)
$ErrorActionPreference = 'Stop'
$previousPython = $env:SAHARA_UI_PYTHON
$previousChromium = $env:SAHARA_UI_CHROMIUM
Push-Location -LiteralPath (Split-Path -Parent $PSScriptRoot)
try {
    if ($Browser) {
        if (-not $Python) { $Python = (Get-Command python -CommandType Application -ErrorAction Stop | Select-Object -First 1).Source }
        if (-not (Test-Path -LiteralPath $Python -PathType Leaf)) { throw 'Specify a Python executable with Playwright via -Python.' }
        if ($Chromium -and -not (Test-Path -LiteralPath $Chromium -PathType Leaf)) { throw 'Specify a valid local Chromium executable via -Chromium.' }
        $env:SAHARA_UI_PYTHON = $Python
        $env:SAHARA_UI_CHROMIUM = $Chromium
    } else {
        $env:SAHARA_UI_PYTHON = ''
    }
    $selector = '^Test(ScenarioReview|ScenarioCalendar|ScenarioManagementBrowser|ScenarioWorkflowCatalogAndPreview|ReviewProjection|HTTPPassive|HTTPHead|HTTPPublicAssets|RollingCalendar|SyntheticEnterprise)'
    & go test ./internal/control ./internal/scenario ./internal/sensor -run $selector -count=1 -timeout 120s -v
    if ($LASTEXITCODE -ne 0) { throw 'Local scenario review regression failed.' }
} finally {
    $env:SAHARA_UI_PYTHON = $previousPython
    $env:SAHARA_UI_CHROMIUM = $previousChromium
    Pop-Location
}
