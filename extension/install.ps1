param(
    [ValidateSet('auto','local','wsl','all')][string]$Target = 'auto',
    [string]$Distro,
    [string]$Code
)
$ErrorActionPreference = 'Stop'
Set-Location $PSScriptRoot
if (-not (Get-Command node -ErrorAction SilentlyContinue)) { throw 'Node.js 22 or newer is required. Install it with: winget install OpenJS.NodeJS.LTS (then open a new terminal).' }
if (Get-Command pnpm -ErrorAction SilentlyContinue) { & pnpm install --frozen-lockfile }
elseif (Get-Command npx -ErrorAction SilentlyContinue) { & npx --yes pnpm@11.25.0 install --frozen-lockfile }
elseif (Get-Command corepack -ErrorAction SilentlyContinue) { $env:COREPACK_ENABLE_DOWNLOAD_PROMPT = '0'; & corepack pnpm@11.25.0 install --frozen-lockfile }
else { throw 'Install pnpm or npm first.' }
if ($LASTEXITCODE -ne 0) { throw 'Dependency installation failed.' }
$installArgs = @('scripts/install.cjs','--target',$Target)
if ($Distro) { $installArgs += @('--distro',$Distro) }
if ($Code) { $installArgs += @('--code',$Code) }
& node @installArgs
if ($LASTEXITCODE -ne 0) { throw 'Extension installation or verification failed.' }
