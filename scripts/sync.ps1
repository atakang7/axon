# One command keeps everything in step with github.com/atakang7/axon (main):
#   1. commit every change in the repo (any agent's), never secrets
#   2. pull --rebase, push
#   3. build axon from this repo and install it as axon.exe + axon.exe
#   4. install the repo's mentor bridge where the runtime loads it
#   5. reinstall the VS Code extension when its version changed (or -Extension)
# This repo is the only source. Nothing else (old agent-stack copies,
# *.src snapshots) is read.
#
#   powershell -File C:\mono\axon\scripts\sync.ps1 [-Message "what changed"] [-Extension] [-NoBuild]
param(
    [string]$Message = '',
    [switch]$Extension,
    [switch]$NoBuild
)
$ErrorActionPreference = 'Stop'
$repo = Split-Path $PSScriptRoot -Parent
Set-Location $repo
function Step($t) { Write-Host "== $t" }
function Invoke-Git { & git.exe @args; if ($LASTEXITCODE -ne 0) { throw "git $($args -join ' ') failed" } }

# 1. commit everything, refusing secrets
Step 'commit'
Invoke-Git add -A
$staged = @(& git diff --cached --name-only)
$secret = $staged | Where-Object { $_ -match '(^|/)\.env($|\.)|\.pem$|\.key$|credentials|secret|token\.json$' }
if ($secret) {
    & git reset -q -- $secret
    Write-Host "not committed (looks secret): $($secret -join ', ')"
    $staged = @(& git diff --cached --name-only)
}
if ($staged.Count -gt 0) {
    if (-not $Message) { $Message = "sync: $($staged.Count) file(s) $(Get-Date -Format 'yyyy-MM-dd HH:mm')" }
    Invoke-Git commit -q -m $Message -m 'Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>'
    Write-Host "committed $($staged.Count) file(s)"
} else { Write-Host 'nothing to commit' }

# 2. sync with origin
Step 'pull + push'
Invoke-Git pull -q --rebase origin main
Invoke-Git push -q origin main
$head = (& git rev-parse --short HEAD)
$ahead = (& git rev-list --count origin/main..HEAD)
Write-Host "main at $head, ahead of origin: $ahead"

# 3. build and install the CLI/runtime
$bin = Join-Path $HOME '.local\bin'
if (-not $NoBuild) {
    Step 'build axon'
    $built = Join-Path $env:TEMP 'axon-sync-build'
    New-Item -ItemType Directory -Force $built | Out-Null
    $env:GOWORK = 'off'
    foreach ($main in (& git ls-files '*/cmd/axon*/main.go')) {
        $piece, $name = $main -split '/cmd/'
        Push-Location (Join-Path $repo $piece)
        & go build -o "$built\" "./cmd/$(Split-Path $name)"
        Pop-Location
        if ($LASTEXITCODE -ne 0) { break }
    }
    Remove-Item Env:GOWORK
    if ($LASTEXITCODE -ne 0) { throw 'go build failed; nothing installed' }
    New-Item -ItemType Directory -Force $bin | Out-Null
    foreach ($name in (Get-ChildItem $built -Filter 'axon*.exe').Name) {
        $dst = Join-Path $bin $name
        $prev = $dst -replace '\.exe$', '.prev.exe'
        if (Test-Path $dst) {
            # a running exe cannot be overwritten on Windows, but it can be renamed
            if (Test-Path $prev) { Remove-Item -Force $prev -ErrorAction SilentlyContinue }
            # the previous copy may still be running too: park it under a unique name
            if (Test-Path $prev) { $prev = $dst -replace '\.exe$', ".prev-$(Get-Date -Format 'yyyyMMddHHmmss').exe" }
            Move-Item -Force $dst $prev
        }
        Copy-Item -Force (Join-Path $built $name) $dst
        Remove-Item -Force "$dst.tag" -ErrorAction SilentlyContinue
    }
    Remove-Item -Recurse -Force $built
    Write-Host "installed every axon program in $bin ($head); previous kept as *.prev.exe"
}

# 4. mentor bridge: the runtime loads it from the user config dir
Step 'mentor bridge'
$d = Join-Path $HOME '.config\axon'
if (Test-Path $d) {
    New-Item -ItemType Directory -Force (Join-Path $d 'mentor-bridge') | Out-Null
    Copy-Item -Force (Join-Path $repo 'tools\chrome\mentor-bridge\*.cjs') (Join-Path $d 'mentor-bridge')
    Copy-Item -Force (Join-Path $repo 'tools\chrome\mentor-bridge.cjs') $d
    Write-Host "bridge -> $d"
}

# 4b. Chrome extension: Chrome loads it unpacked from the axon config dir; the hub reloads it
Step 'chrome extension'
$ce = Join-Path $HOME '.config\axon\chrome-extension'
if (Test-Path $ce) {
    Copy-Item -Force -Recurse (Join-Path $repo 'apps\chrome\*') $ce
    try { Invoke-RestMethod -Method Post -TimeoutSec 5 -Uri 'http://127.0.0.1:19335/call' -Headers @{ Authorization = "Bearer $(Get-Content -Raw (Join-Path $HOME '.config\axon\hub.key') -ErrorAction SilentlyContinue)" } -Body '{"command":"reload_self","params":{}}' | Out-Null; Write-Host "chrome extension -> $ce (reloaded)" }
    catch { Write-Host "chrome extension -> $ce (hub not running; reload it in chrome://extensions)" }
}

# 5. VS Code extension, only when its version moved
Step 'vscode extension'
$ver = (Get-Content -Raw (Join-Path $repo 'apps\vscode\package.json') | ConvertFrom-Json).version
$installed = Get-ChildItem (Join-Path $HOME '.vscode\extensions') -Directory -Filter 'local.axon-ui-*' -ErrorAction SilentlyContinue |
    ForEach-Object { $_.Name -replace '^local\.axon-ui-', '' }
if ($Extension -or -not ($installed -contains $ver)) {
    & powershell -NoProfile -ExecutionPolicy Bypass -File (Join-Path $repo 'apps\vscode\install.ps1') -Target local
    if ($LASTEXITCODE -ne 0) { throw 'extension install failed' }
    Write-Host "extension $ver installed"
} else { Write-Host "extension $ver already installed" }

Write-Host "done: repo, GitHub, binaries, bridge and extension all at $head. Restart running axon sessions to pick it up."
