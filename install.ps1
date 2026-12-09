# fkssh installer for Windows PowerShell 5.1 and PowerShell 7.
& {
    $ErrorActionPreference = 'Stop'
    function Show-Status($Message) {
        if ([Console]::IsOutputRedirected -or $env:NO_COLOR -or $env:TERM -eq 'dumb') {
            Write-Output $Message
        } else {
            Write-Host $Message -ForegroundColor Cyan
        }
    }

    Show-Status 'fkssh · 一键安装'
    if ($env:OS -ne 'Windows_NT') { throw 'Linux 和 macOS 请使用 install.sh。' }
    $machine = $env:PROCESSOR_ARCHITEW6432
    if (-not $machine) { $machine = $env:PROCESSOR_ARCHITECTURE }
    $arch = switch ($machine) {
        'AMD64' { 'amd64' }
        'ARM64' { 'arm64' }
        default { throw "暂不支持 $machine 架构。" }
    }
    $version = $env:FKSSH_VERSION
    $base = 'https://github.com/wsshow/feikong-ssh/releases'
    if (-not $version -or $version -eq 'latest') {
        $version = 'latest'
        $base += '/latest/download'
    } elseif ($version -cmatch '^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z-]+(\.[0-9A-Za-z-]+)*)?$') {
        $base += "/download/$version"
    } else {
        throw 'FKSSH_VERSION 应为版本标签，例如 v1.2.3。'
    }

    $dir = $env:FKSSH_INSTALL_DIR
    if (-not $dir) { $dir = Join-Path $HOME '.fkccs/bin' }
    $dir = [IO.Path]::GetFullPath($dir)
    [void][IO.Directory]::CreateDirectory($dir)
    $dest = Join-Path $dir 'fkssh.exe'
    $tmp = Join-Path $dir ([IO.Path]::GetRandomFileName())
    [void][IO.Directory]::CreateDirectory($tmp)
    try {
        $asset = "fkssh-windows-$arch.zip"
        $exe = Join-Path $tmp 'fkssh.exe'
        $sums = Join-Path $tmp 'SHA256SUMS'
        $payload = Join-Path $tmp $asset
        Show-Status "[1/3] 下载 $asset  ($version)"
        try {
            $ProgressPreference = 'SilentlyContinue'
            Invoke-WebRequest -UseBasicParsing "$base/SHA256SUMS" -OutFile $sums
            Invoke-WebRequest -UseBasicParsing "$base/$asset" -OutFile $payload
        } catch {
            throw "下载失败，请确认 GitHub 上已有对应 Release 并检查网络。 $($_.Exception.Message)"
        }

        Show-Status '[2/3] 校验 SHA-256 和程序版本'
        $pattern = '^([0-9a-fA-F]{64})\s+' + [regex]::Escape($asset) + '$'
        $entries = @(Select-String -LiteralPath $sums -Pattern $pattern)
        if ($entries.Count -ne 1 -or
            (Get-FileHash -LiteralPath $payload -Algorithm SHA256).Hash -ne $entries[0].Matches[0].Groups[1].Value) {
            throw "$asset 的 SHA-256 校验失败。"
        }
        Add-Type -AssemblyName System.IO.Compression.FileSystem
        $zip = [IO.Compression.ZipFile]::OpenRead($payload)
        try {
            $entry = $zip.GetEntry('fkssh.exe')
            if (-not $entry) { throw "$asset 中缺少 fkssh.exe。" }
            [IO.Compression.ZipFileExtensions]::ExtractToFile($entry, $exe)
        } finally {
            $zip.Dispose()
        }
        $actual = & $exe version
        if ($LASTEXITCODE -ne 0 -or -not $actual -or ($version -ne 'latest' -and $actual -cne $version)) {
            throw "无法验证下载的程序版本 ($version)。"
        }

        Show-Status "[3/3] 安装到 $dest"
        if ([IO.File]::Exists($dest)) {
            [IO.File]::Replace($exe, $dest, (Join-Path $tmp 'previous.exe'))
        } else {
            [IO.File]::Move($exe, $dest)
        }
    } finally {
        Remove-Item -LiteralPath $tmp -Recurse -Force
    }
    Show-Status "安装完成  fkssh $actual"
    $resolved = Get-Command fkssh -ErrorAction SilentlyContinue
    if ($resolved.Source -ne $dest) {
        $quotedDir = $dir.Replace("'", "''")
        Write-Output "在当前 PowerShell 窗口运行以下命令即可使用 fkssh："
        Write-Output ("  `$env:Path = '{0};' + `$env:Path" -f $quotedDir)
    }
    Write-Output '查看主机列表：fkssh hosts'
}
