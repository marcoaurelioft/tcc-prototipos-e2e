[CmdletBinding()]
param(
    [Parameter(Mandatory)]
    [string]$ResultsRoot,

    [string]$OutputFile = ""
)

Set-StrictMode -Version Latest
$ErrorActionPreference = "Stop"

$resolvedRoot = (Resolve-Path -LiteralPath $ResultsRoot).Path
if ($OutputFile -eq "") {
    $OutputFile = Join-Path $resolvedRoot "summary.csv"
}

$rows = foreach ($file in Get-ChildItem -LiteralPath $resolvedRoot -Recurse -File -Filter "summary.json") {
    $runName = $file.Directory.Name
    if ($runName -notmatch '^rep-(?<rep>\d+)_(?<scenario>[^_]+)_(?<architecture>.+)$') {
        Write-Warning "Skipping unrecognized run directory: $runName"
        continue
    }
    if (Test-Path -LiteralPath (Join-Path $file.Directory.FullName 'FAILED') -PathType Leaf) {
        Write-Warning "Skipping failed run: $runName"
        continue
    }

    $summary = Get-Content -Raw -LiteralPath $file.FullName | ConvertFrom-Json
    $metrics = $summary.metrics
    $duration = $metrics.business_e2e_duration.values
    $droppedProperty = $metrics.PSObject.Properties['dropped_iterations']

    [pscustomobject]@{
        repetition = [int]$Matches.rep
        scenario = $Matches.scenario
        architecture = $Matches.architecture
        attempts = $metrics.business_attempts.values.count
        terminal = $metrics.business_terminal.values.count
        succeeded = $metrics.business_succeeded.values.count
        success_rate = $metrics.business_success.values.rate
        failed_rate = $metrics.business_failed.values.rate
        timeout_rate = $metrics.business_timeout.values.rate
        e2e_avg_ms = $duration.avg
        e2e_p50_ms = $duration.med
        e2e_p95_ms = $duration.'p(95)'
        e2e_p99_ms = $duration.'p(99)'
        iterations_per_second = $metrics.iterations.values.rate
        dropped_iterations = if ($null -ne $droppedProperty) {
            $droppedProperty.Value.values.count
        } else { 0 }
        source = $file.FullName
    }
}

$rows |
    Sort-Object scenario, architecture, repetition |
    Export-Csv -NoTypeInformation -Encoding UTF8 -LiteralPath $OutputFile

Write-Host "Summary written to $OutputFile"
