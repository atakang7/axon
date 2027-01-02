# Installs Axon and Axon Desktop for you alone, or updates them:
#   irm https://raw.githubusercontent.com/atakang7/axon/main/scripts/install.ps1 | iex
& {
  $ErrorActionPreference = 'Stop'
  $ProgressPreference = 'SilentlyContinue'
  [Net.ServicePointManager]::SecurityProtocol = [Net.SecurityProtocolType]::Tls12

  $url = 'https://github.com/atakang7/axon/releases/latest/download'
  $dir = if ($env:AXON_INSTALL_DIR) { $env:AXON_INSTALL_DIR } else { Join-Path $HOME '.local\bin' }
  $tmp = Join-Path ([IO.Path]::GetTempPath()) ('axon-' + [guid]::NewGuid())
  New-Item -ItemType Directory -Force $tmp, $dir | Out-Null
  try {
    Invoke-WebRequest "$url/checksums.txt" -OutFile "$tmp\checksums.txt" -UseBasicParsing
    $programs = [ordered]@{ 'axon_windows_amd64.exe' = 'axon.exe'; 'axon-desktop_windows_amd64.exe' = 'axon-desktop.exe' }
    foreach ($asset in $programs.Keys) {
      Write-Host "axon: downloading $asset..."
      Invoke-WebRequest "$url/$asset" -OutFile "$tmp\$asset" -UseBasicParsing
      $line = Get-Content "$tmp\checksums.txt" | Where-Object { ($_ -split '\s+\*?')[1] -eq $asset }
      if (-not $line -or ($line -split '\s+')[0] -ne (Get-FileHash "$tmp\$asset" -Algorithm SHA256).Hash) {
        throw "axon: checksum mismatch for $asset; nothing of it was installed."
      }
    }
    foreach ($asset in $programs.Keys) {
      $to = Join-Path $dir $programs[$asset]
      # A running program cannot be overwritten, but it can be moved aside.
      if (Test-Path $to) { Move-Item -Force $to "$to.$([guid]::NewGuid().ToString('N').Substring(0, 8)).old" }
      Move-Item "$tmp\$asset" $to
    }
    Remove-Item "$dir\axon*.old" -Force -ErrorAction SilentlyContinue
  } finally {
    Remove-Item $tmp -Recurse -Force -ErrorAction SilentlyContinue
  }

  # PATH, kept as it is written: its %VARIABLES% stay variables.
  $key = [Microsoft.Win32.Registry]::CurrentUser.OpenSubKey('Environment', $true)
  $path = [string]$key.GetValue('Path', '', 'DoNotExpandEnvironmentNames')
  $have = [Environment]::ExpandEnvironmentVariables($path) -split ';' | ForEach-Object { $_.TrimEnd('\') }
  if ($have -notcontains $dir.TrimEnd('\')) {
    $key.SetValue('Path', (@($path.TrimEnd(';'), $dir) -ne '' -join ';'), 'ExpandString')
    [Environment]::SetEnvironmentVariable('AXON_INSTALLING', $null, 'User') # tells open programs PATH changed
  }
  $key.Close()
  if (($env:Path -split ';') -notcontains $dir) { $env:Path += ";$dir" }

  $link = (New-Object -ComObject WScript.Shell).CreateShortcut((Join-Path ([Environment]::GetFolderPath('Programs')) 'Axon Desktop.lnk'))
  $link.TargetPath = Join-Path $dir 'axon-desktop.exe'
  $link.WorkingDirectory = $HOME
  $link.Save()

  & (Join-Path $dir 'axon.exe') get terminal coder daemon
  if ($LASTEXITCODE) { Write-Host 'axon: the rest comes on first use.' }
  & (Join-Path $dir 'axon.exe') -version
  Write-Host 'axon: ready. Type axon here, or open Axon Desktop from the Start menu.'
}
