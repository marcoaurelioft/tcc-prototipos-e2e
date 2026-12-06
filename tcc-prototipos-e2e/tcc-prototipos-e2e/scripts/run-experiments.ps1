[CmdletBinding()]
param(
    [ValidateRange(1, 100)]
    [int]$Repetitions = 5,

    [string]$Duration = "2m",

    [string]$WarmupDuration = "30s",

    [string[]]$Scenarios = @("100", "500", "1000", "saturation"),

    [string]$SaturationRates = "100,500,1000,1500,2000",

    [string]$SaturationRampDuration = "15s",

    [string]$SaturationStageDuration = "45s",

    [string]$K6Image = "grafana/k6:2.1.0",

    [switch]$EnforceThresholds,

    [string]$ResumeResultsRoot = "",

    [switch]$SkipBuild,

    [ValidateRange(1, 16)]
    [int]$BuildParallelLimit = 1
)

Set-StrictMode -Version Latest
$ErrorActionPreference = "Stop"

$projectRoot = Split-Path -Parent $PSScriptRoot
Set-Location -LiteralPath $projectRoot

if (-not (Get-Command "docker" -ErrorAction SilentlyContinue)) {
    throw "Required command not found: docker"
}

$useContainerK6 = -not [bool](Get-Command "k6" -ErrorAction SilentlyContinue)
if ($useContainerK6) {
    Write-Host "Local k6 not found; using Docker image $K6Image" -ForegroundColor Yellow
}

function Invoke-K6Experiment {
    param(
        [Parameter(Mandatory)]
        [string]$Script,

        [Parameter(Mandatory)]
        [string]$BaseURL,

        [Parameter(Mandatory)]
        [string]$Scenario,

        [Parameter(Mandatory)]
        [string]$TestDuration,

        [string]$SummaryFile = ""
    )

    $effectiveBaseURL = $BaseURL
    $effectiveScript = $Script
    $effectiveSummaryFile = $SummaryFile

    if ($useContainerK6) {
        $effectiveBaseURL = $BaseURL -replace "localhost", "host.docker.internal"
        $effectiveScript = "/workspace/" + $Script.Replace("\", "/")
        if ($SummaryFile -ne "") {
            $relativeSummary = $SummaryFile.Substring($projectRoot.Length).TrimStart("\", "/")
            $effectiveSummaryFile = "/workspace/" + $relativeSummary.Replace("\", "/")
        }
    }

    $arguments = @(
        "-e", "SCENARIO=$Scenario",
        "-e", "DURATION=$TestDuration",
        "-e", "BASE_URL=$effectiveBaseURL",
        "-e", "ENFORCE_THRESHOLDS=$($EnforceThresholds.IsPresent.ToString().ToLowerInvariant())",
        "-e", "SATURATION_RATES=$SaturationRates",
        "-e", "SATURATION_RAMP_DURATION=$SaturationRampDuration",
        "-e", "SATURATION_STAGE_DURATION=$SaturationStageDuration"
    )
    if ($effectiveSummaryFile -ne "") {
        $arguments += @("-e", "SUMMARY_FILE=$effectiveSummaryFile")
    }

    # Windows PowerShell 5.1 turns native stderr lines into ErrorRecord objects.
    # k6 and Docker legitimately write warnings/progress to stderr, so inspect
    # the native exit code instead of treating every stderr line as fatal.
    $previousErrorActionPreference = $ErrorActionPreference
    $ErrorActionPreference = "Continue"
    try {
        if ($useContainerK6) {
            $workspaceMount = "${projectRoot}:/workspace"
            & docker run --rm --volume $workspaceMount $K6Image run @arguments $effectiveScript 2>&1
        }
        else {
            & k6 run @arguments $effectiveScript 2>&1
        }
        $k6ExitCode = $LASTEXITCODE
    }
    finally {
        $ErrorActionPreference = $previousErrorActionPreference
    }
    if ($k6ExitCode -ne 0) {
        throw "k6 failed for scenario $Scenario and script $Script"
    }
}

function ConvertFrom-K6Duration {
    param(
        [Parameter(Mandatory)]
        [string]$Value
    )

    $durationPattern = '^(?:(?<hours>\d+(?:\.\d+)?)h)?(?:(?<minutes>\d+(?:\.\d+)?)m)?(?:(?<seconds>\d+(?:\.\d+)?)s)?$'
    $match = [regex]::Match($Value.Trim(), $durationPattern)
    if (-not $match.Success -or
        (-not $match.Groups['hours'].Success -and
         -not $match.Groups['minutes'].Success -and
         -not $match.Groups['seconds'].Success)) {
        throw "Invalid k6 duration: $Value"
    }

    $totalSeconds = 0.0
    if ($match.Groups['hours'].Success) {
        $totalSeconds += [double]::Parse($match.Groups['hours'].Value, [System.Globalization.CultureInfo]::InvariantCulture) * 3600
    }
    if ($match.Groups['minutes'].Success) {
        $totalSeconds += [double]::Parse($match.Groups['minutes'].Value, [System.Globalization.CultureInfo]::InvariantCulture) * 60
    }
    if ($match.Groups['seconds'].Success) {
        $totalSeconds += [double]::Parse($match.Groups['seconds'].Value, [System.Globalization.CultureInfo]::InvariantCulture)
    }
    return $totalSeconds
}

function Get-ExpectedExperimentDurationSeconds {
    param(
        [Parameter(Mandatory)]
        [string]$Scenario
    )

    if ($Scenario -ne 'saturation') {
        return ConvertFrom-K6Duration -Value $Duration
    }

    $positiveRates = @(
        $SaturationRates.Split(',') |
            ForEach-Object { $_.Trim() } |
            Where-Object { $_ -match '^\d+(?:\.\d+)?$' -and [double]$_ -gt 0 }
    )
    if ($positiveRates.Count -eq 0) {
        throw 'SaturationRates must contain at least one positive number'
    }

    $secondsPerRate =
        (ConvertFrom-K6Duration -Value $SaturationRampDuration) +
        (ConvertFrom-K6Duration -Value $SaturationStageDuration)
    return $positiveRates.Count * $secondsPerRate
}

function Assert-ExperimentDuration {
    param(
        [Parameter(Mandatory)]
        [string]$Scenario,

        [Parameter(Mandatory)]
        [string]$ConsoleFile
    )

    if (-not (Test-Path -LiteralPath $ConsoleFile -PathType Leaf)) {
        throw "k6 console output not found: $ConsoleFile"
    }

    $elapsedText = $null
    foreach ($line in Get-Content -LiteralPath $ConsoleFile) {
        $match = [regex]::Match([string]$line, 'running \((?<elapsed>[^)]+)\),')
        if ($match.Success) {
            $elapsedText = $match.Groups['elapsed'].Value
        }
    }
    if ([string]::IsNullOrWhiteSpace($elapsedText)) {
        throw "Could not determine k6 elapsed time from $ConsoleFile"
    }

    $expectedSeconds = Get-ExpectedExperimentDurationSeconds -Scenario $Scenario
    $elapsedSeconds = ConvertFrom-K6Duration -Value $elapsedText
    # k6 may use up to 15 seconds of graceful stop. The additional tolerance
    # accommodates process/container shutdown without accepting host sleep or
    # Docker Desktop stalls as a valid controlled experiment.
    $minimumSeconds = $expectedSeconds * 0.95
    $maximumSeconds = $expectedSeconds + 30
    if ($elapsedSeconds -lt $minimumSeconds -or $elapsedSeconds -gt $maximumSeconds) {
        throw ("Invalid k6 elapsed time for scenario {0}: observed {1}s ({2}), expected between {3}s and {4}s" -f `
            $Scenario,
            [math]::Round($elapsedSeconds, 1),
            $elapsedText,
            [math]::Round($minimumSeconds, 1),
            [math]::Round($maximumSeconds, 1))
    }
}

$architectures = @(
    [pscustomobject]@{
        Name = "orchestration"
        Profile = "orchestration"
        BaseURL = "http://localhost:8081"
        Script = "scripts/k6_orchestration.js"
    },
    [pscustomobject]@{
        Name = "choreography"
        Profile = "choreography"
        BaseURL = "http://localhost:8080"
        Script = "scripts/k6_choreography.js"
    },
    [pscustomobject]@{
        Name = "hybrid"
        Profile = "hybrid"
        BaseURL = "http://localhost:8082"
        Script = "scripts/k6_hybrid.js"
    }
)

$runTimestamp = Get-Date -Format "yyyyMMdd-HHmmss"
$rawResultsRoot = [System.IO.Path]::GetFullPath((Join-Path $projectRoot "results/raw"))
$isResume = -not [string]::IsNullOrWhiteSpace($ResumeResultsRoot)
if ($isResume) {
    if (-not (Test-Path -LiteralPath $ResumeResultsRoot -PathType Container)) {
        throw "Resume results directory not found: $ResumeResultsRoot"
    }
    $resultsRoot = [System.IO.Path]::GetFullPath((Resolve-Path -LiteralPath $ResumeResultsRoot).Path)
    $allowedPrefix = $rawResultsRoot.TrimEnd("\", "/") + [System.IO.Path]::DirectorySeparatorChar
    if (-not $resultsRoot.StartsWith($allowedPrefix, [System.StringComparison]::OrdinalIgnoreCase)) {
        throw "ResumeResultsRoot must be inside $rawResultsRoot"
    }
    Write-Host "Resuming results in $resultsRoot" -ForegroundColor Yellow
}
else {
    $resultsRoot = Join-Path $rawResultsRoot $runTimestamp
    New-Item -ItemType Directory -Force -Path $resultsRoot | Out-Null
}

$gitCommit = "unavailable"
try { $gitCommit = (& git rev-parse HEAD).Trim() } catch {}

$metadata = [ordered]@{
    started_at = (Get-Date).ToString("o")
    git_commit = $gitCommit
    repetitions = $Repetitions
    scenarios = $Scenarios
    duration = $Duration
    warmup_duration = $WarmupDuration
    saturation_rates = $SaturationRates
    saturation_ramp_duration = $SaturationRampDuration
    saturation_stage_duration = $SaturationStageDuration
    internal_communication = "asynchronous-amqp"
    delivery_semantics = "at-least-once-with-idempotent-consumers"
    broker_image = "rabbitmq:4.3.2-alpine"
    publisher_channels_per_service = 64
    consumer_concurrency_per_service = 64
    consumer_prefetch_per_service = 128
    thresholds_enforced = $EnforceThresholds.IsPresent
    resumed = $isResume
    build_skipped = $SkipBuild.IsPresent
    build_parallel_limit = $BuildParallelLimit
    docker_version = (& docker version --format "{{.Client.Version}}" 2>$null)
    compose_version = (& docker compose version --short)
    k6_execution = if ($useContainerK6) { "docker:$K6Image" } else { "local" }
    k6_version = if ($useContainerK6) {
        (& docker run --rm $K6Image version)
    } else {
        (& k6 version)
    }
    operating_system = [System.Environment]::OSVersion.VersionString
    processor_count = [System.Environment]::ProcessorCount
}
$metadataFile = if ($isResume) { "resume-$runTimestamp.json" } else { "environment.json" }
$metadata | ConvertTo-Json -Depth 5 | Set-Content -Encoding UTF8 -LiteralPath (Join-Path $resultsRoot $metadataFile)

function Test-CompletedRun {
    param([Parameter(Mandatory)][string]$Directory)
    if (Test-Path -LiteralPath (Join-Path $Directory "FAILED") -PathType Leaf) {
        return $false
    }
    if (Test-Path -LiteralPath (Join-Path $Directory "COMPLETED") -PathType Leaf) {
        return $true
    }
    # Compatibility with successful runs produced before completion markers
    # were introduced.
    foreach ($fileName in @("summary.json", "console.txt", "services.log", "rabbitmq-queues.txt")) {
        if (-not (Test-Path -LiteralPath (Join-Path $Directory $fileName) -PathType Leaf)) {
            return $false
        }
    }
    return $true
}

function Move-InvalidRunArtifacts {
    param(
        [Parameter(Mandatory)]
        [string]$Directory,

        [Parameter(Mandatory)]
        [string]$Suffix
    )

    if (-not (Test-Path -LiteralPath (Join-Path $Directory 'FAILED') -PathType Leaf)) {
        return
    }

    # Keep the invalid execution available for audit without allowing its
    # summary.json to be mixed with the replacement result.
    foreach ($fileName in @('summary.json', 'console.txt', 'services.log', 'rabbitmq-queues.txt', 'COMPLETED', 'FAILED')) {
        $source = Join-Path $Directory $fileName
        if (-not (Test-Path -LiteralPath $source -PathType Leaf)) {
            continue
        }
        $extension = [System.IO.Path]::GetExtension($fileName)
        $stem = [System.IO.Path]::GetFileNameWithoutExtension($fileName)
        $destination = Join-Path $Directory ("{0}.invalid-{1}{2}" -f $stem, $Suffix, $extension)
        Move-Item -LiteralPath $source -Destination $destination
    }
}

# Building on every architecture/repetition unnecessarily stresses BuildKit
# and can trigger Docker Desktop failures during a long matrix. Build each
# profile once, sequentially by default, then only start the cached images.
if (-not $SkipBuild.IsPresent) {
    foreach ($profile in @($architectures.Profile | Select-Object -Unique)) {
        Write-Host "Building profile $profile" -ForegroundColor Cyan
        & docker compose --parallel $BuildParallelLimit --profile $profile build
        if ($LASTEXITCODE -ne 0) {
            throw "docker compose build failed for profile $profile"
        }
    }
}
else {
    Write-Host "Skipping image build; using existing local images" -ForegroundColor Yellow
}

try {
    for ($repetition = 1; $repetition -le $Repetitions; $repetition++) {
        foreach ($scenario in $Scenarios) {
            # Randomize architecture order to reduce systematic thermal/order bias.
            $randomizedArchitectures = $architectures | Sort-Object { Get-Random }
            foreach ($architecture in $randomizedArchitectures) {
                $runName = "rep-{0:D2}_{1}_{2}" -f $repetition, $scenario, $architecture.Name
                $runDirectory = Join-Path $resultsRoot $runName
                if ($isResume -and (Test-CompletedRun -Directory $runDirectory)) {
                    Write-Host "Skipping completed $runName" -ForegroundColor DarkGray
                    if (-not (Test-Path -LiteralPath (Join-Path $runDirectory "COMPLETED") -PathType Leaf)) {
                        "completed" | Set-Content -Encoding ASCII -LiteralPath (Join-Path $runDirectory "COMPLETED")
                    }
                    "{0}`tSKIP`t{1}" -f (Get-Date).ToString("o"), $runName |
                        Add-Content -Encoding UTF8 -LiteralPath (Join-Path $resultsRoot "execution-order.log")
                    continue
                }
                New-Item -ItemType Directory -Force -Path $runDirectory | Out-Null
                if ($isResume) {
                    Move-InvalidRunArtifacts -Directory $runDirectory -Suffix $runTimestamp
                }
                foreach ($marker in @("COMPLETED", "FAILED")) {
                    $markerPath = Join-Path $runDirectory $marker
                    if (Test-Path -LiteralPath $markerPath -PathType Leaf) {
                        Remove-Item -Force -LiteralPath $markerPath
                    }
                }

                Write-Host "Starting $runName" -ForegroundColor Cyan
                "{0}`tSTART`t{1}" -f (Get-Date).ToString("o"), $runName |
                    Add-Content -Encoding UTF8 -LiteralPath (Join-Path $resultsRoot "execution-order.log")
                $runError = $null
                $containersStarted = $false
                try {
                    & docker compose --profile $architecture.Profile up --no-build --detach --wait
                    if ($LASTEXITCODE -ne 0) { throw "docker compose up failed for $runName" }
                    $containersStarted = $true

                    if ($WarmupDuration -ne "0s") {
                        Invoke-K6Experiment `
                            -Script $architecture.Script `
                            -BaseURL $architecture.BaseURL `
                            -Scenario "100" `
                            -TestDuration $WarmupDuration | Out-Null
                    }

                    $summaryFile = Join-Path $runDirectory "summary.json"
                    $consoleFile = Join-Path $runDirectory "console.txt"
                    Invoke-K6Experiment `
                        -Script $architecture.Script `
                        -BaseURL $architecture.BaseURL `
                        -Scenario $scenario `
                        -TestDuration $Duration `
                        -SummaryFile $summaryFile 2>&1 |
                        Tee-Object -LiteralPath $consoleFile
                    Assert-ExperimentDuration -Scenario $scenario -ConsoleFile $consoleFile
                }
                catch {
                    $runError = $_
                }
                finally {
                    if ($containersStarted) {
                        # Capture diagnostics even when k6 itself fails.
                        & docker compose --profile $architecture.Profile exec -T rabbitmq `
                            rabbitmqctl -q list_queues name messages_ready messages_unacknowledged consumers 2>&1 |
                            Set-Content -Encoding UTF8 -LiteralPath (Join-Path $runDirectory "rabbitmq-queues.txt")
                        & docker compose --profile $architecture.Profile logs --no-color |
                            Set-Content -Encoding UTF8 -LiteralPath (Join-Path $runDirectory "services.log")
                    }
                    & docker compose --profile $architecture.Profile down --remove-orphans
                    if ($LASTEXITCODE -ne 0 -and $null -eq $runError) {
                        $runError = "docker compose down failed for $runName"
                    }
                }
                if ($null -ne $runError) {
                    "failed" | Set-Content -Encoding ASCII -LiteralPath (Join-Path $runDirectory "FAILED")
                    throw $runError
                }
                "completed" | Set-Content -Encoding ASCII -LiteralPath (Join-Path $runDirectory "COMPLETED")
                "{0}`tCOMPLETE`t{1}" -f (Get-Date).ToString("o"), $runName |
                    Add-Content -Encoding UTF8 -LiteralPath (Join-Path $resultsRoot "execution-order.log")
                Start-Sleep -Seconds 5
            }
        }
    }
}
finally {
    & docker compose --profile orchestration --profile choreography --profile hybrid down --remove-orphans
}

Write-Host "Raw results written to $resultsRoot" -ForegroundColor Green
Write-Host "Run scripts/summarize-results.ps1 -ResultsRoot '$resultsRoot' to create the CSV." -ForegroundColor Green
