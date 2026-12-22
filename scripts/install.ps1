# Installs Axon on Windows, and gets it ready. In PowerShell:
#   irm https://raw.githubusercontent.com/atakang7/axon/main/scripts/install.ps1 | iex
& {
    $ErrorActionPreference = 'Stop'
    $ProgressPreference = 'SilentlyContinue' # drawing it makes the download many times slower
    [Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12

    $from = if ($env:AXON_DOWNLOAD) { $env:AXON_DOWNLOAD } else { 'https://github.com/atakang7/axon/releases/latest/download' }
    $dir = if ($env:AXON_INSTALL_DIR) { $env:AXON_INSTALL_DIR } else { Join-Path $env:LOCALAPPDATA 'Programs\axon' }
    $name = 'axon_windows_amd64.exe' # Windows on ARM runs it too

    New-Item -ItemType Directory -Force $dir | Out-Null
    $exe = Join-Path $dir 'axon.exe'
    $new = "$exe.new.$PID"
    $sums = "$new.sums"
    try {
        Write-Host 'Getting Axon...'
        Invoke-WebRequest -UseBasicParsing "$from/$name" -OutFile $new
        Invoke-WebRequest -UseBasicParsing "$from/checksums.txt" -OutFile $sums
        $want = Get-Content $sums | ForEach-Object { $h, $n = $_ -split '\s+\*?', 2; if ($n -eq $name) { $h } }
        # Get-FileHash is missing in a PowerShell started from a newer one.
        $got = [BitConverter]::ToString([Security.Cryptography.SHA256]::Create().ComputeHash([IO.File]::ReadAllBytes($new))) -replace '-'
        if (-not $want -or $got -ne $want) {
            throw 'axon: the download is damaged; nothing was installed. Try again.'
        }
        # A running Axon can be moved aside, not replaced. It clears this away itself.
        if (Test-Path $exe) { Move-Item $exe "$exe.old.$([DateTime]::UtcNow.Ticks)" }
        Move-Item $new $exe
    } finally {
        Remove-Item $new, $sums -Force -ErrorAction SilentlyContinue
    }
    Write-Host "Installed $(& $exe --version) in $dir"

    # Typing "axon" should work from now on. The registry is read raw, so that
    # entries such as %USERPROFILE%\bin stay as the user wrote them.
    if (-not $env:AXON_NO_PATH) {
        $key = [Microsoft.Win32.Registry]::CurrentUser.OpenSubKey('Environment', $true)
        $path = [string]$key.GetValue('Path', '', 'DoNotExpandEnvironmentNames')
        if (($path -split ';') -notcontains $dir) {
            $key.SetValue('Path', (@($path.TrimEnd(';'), $dir) -ne '' -join ';'), 'ExpandString')
            # Setting any variable this way tells open programs that Path changed.
            [Environment]::SetEnvironmentVariable('AXON_INSTALLED', $null, 'User')
        }
        $key.Close()
        if (($env:Path -split ';') -notcontains $dir) { $env:Path += ";$dir" }
    }

    if ([Environment]::UserInteractive -and -not [Console]::IsInputRedirected -and -not [Console]::IsOutputRedirected) {
        & $exe setup
    } else {
        Write-Host 'To finish: axon setup'
    }
}
