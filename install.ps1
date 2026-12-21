# Dodo installer for Windows x64. Keep variables and preferences local when piped to iex.
& {
    $ErrorActionPreference = 'Stop'
    $ProgressPreference = 'SilentlyContinue'
    $arch = $env:PROCESSOR_ARCHITEW6432
    if (!$arch) { $arch = $env:PROCESSOR_ARCHITECTURE }
    if ($env:OS -ne 'Windows_NT' -or $arch -ne 'AMD64') {
        throw 'Dodo for Windows requires an x64 system.'
    }

    function Confirm-Option($Question) {
        while ($true) {
            $answer = (Read-Host "$Question [Y/n]").Trim()
            if ($answer -match '^(y(es)?)?$') { return $true }
            if ($answer -match '^no?$') { return $false }
        }
    }

    function Install-Skill($Archive, $Root) {
        $stage = Join-Path $Root ('.dodo-stage-' + [guid]::NewGuid())
        $dest = Join-Path $Root 'dodo'
        $backup = Join-Path $Root ('.dodo-backup.' + [guid]::NewGuid())
        [IO.Directory]::CreateDirectory($stage) | Out-Null
        try {
            # Only copy the skill's Markdown files, never extract arbitrary ZIP paths.
            foreach ($entry in $Archive.Entries) {
                if ($entry.FullName.Replace('\', '/') -notmatch '^[^/]+/\.agents/skills/dodo/(SKILL\.md|references/[a-z0-9_-]+\.md)$') { continue }
                $target = Join-Path $stage $Matches[1]
                [IO.Directory]::CreateDirectory([IO.Path]::GetDirectoryName($target)) | Out-Null
                [IO.Compression.ZipFileExtensions]::ExtractToFile($entry, $target)
            }
            if (!(Test-Path -LiteralPath (Join-Path $stage 'SKILL.md'))) { throw 'Missing Dodo skill.' }
            if (Test-Path -LiteralPath $dest) {
                [IO.Directory]::Move($dest, $backup)
                Write-Host "Previous skill saved to $backup"
            }
            try { [IO.Directory]::Move($stage, $dest) }
            catch {
                if (Test-Path -LiteralPath $backup) { [IO.Directory]::Move($backup, $dest) }
                throw
            }
            Write-Host "Installed skill in $dest"
        } finally {
            if (Test-Path -LiteralPath $stage) { Remove-Item -LiteralPath $stage -Recurse -Force }
        }
    }

    $bin = Join-Path $HOME '.local\bin'
    $exe = Join-Path $bin 'dodo.exe'
    $userPath = [Environment]::GetEnvironmentVariable('Path', 'User')
    $addPath = ($userPath -split ';' -notcontains $bin) -and (Confirm-Option "Add $bin to your user PATH?")
    $skills = Confirm-Option 'Install the Dodo Agent Skill?'
    $temp = Join-Path ([IO.Path]::GetTempPath()) ("dodo-" + [guid]::NewGuid())
    $tls = [Net.ServicePointManager]::SecurityProtocol
    try {
        [Net.ServicePointManager]::SecurityProtocol = $tls -bor [Net.SecurityProtocolType]::Tls12
        Add-Type -AssemblyName System.IO.Compression.FileSystem
        [IO.Directory]::CreateDirectory($temp) | Out-Null
        $repo = 'Sunmedalia/dodo'
        $tag = (Invoke-RestMethod "https://api.github.com/repos/$repo/releases/latest").tag_name
        if ($tag -notmatch '^v[0-9]+\.[0-9]+\.[0-9]+$') { throw "Unexpected release tag: $tag" }
        $name = "dodo_$($tag.Substring(1))_windows_amd64.zip"
        $base = "https://github.com/$repo/releases/download/$tag"
        $zip = Join-Path $temp $name
        $sums = Join-Path $temp 'SHA256SUMS'
        Write-Host "Downloading Dodo $tag..."
        Invoke-WebRequest "$base/SHA256SUMS" -UseBasicParsing -OutFile $sums
        $pattern = '^([a-fA-F0-9]{64})\s+\*?' + [regex]::Escape($name) + '$'
        $lines = @(Get-Content -LiteralPath $sums | Where-Object { $_ -match $pattern })
        if ($lines.Count -ne 1) { throw "Missing or ambiguous checksum for $name" }
        Invoke-WebRequest "$base/$name" -UseBasicParsing -OutFile $zip
        if ((Get-FileHash -LiteralPath $zip -Algorithm SHA256).Hash -ne $lines[0].Substring(0, 64)) {
            throw "SHA-256 mismatch for $name"
        }

        [IO.Directory]::CreateDirectory($bin) | Out-Null
        $stage = Join-Path $bin ("dodo-" + [guid]::NewGuid() + '.tmp')
        $archive = [IO.Compression.ZipFile]::OpenRead($zip)
        try {
            $entry = $archive.GetEntry('dodo.exe')
            if (!$entry -or !$entry.Length) { throw 'Missing or empty dodo.exe in release archive.' }
            [IO.Compression.ZipFileExtensions]::ExtractToFile($entry, $stage)
            if (Test-Path -LiteralPath $exe) { [IO.File]::Replace($stage, $exe, [System.Management.Automation.Language.NullString]::Value) }
            else { [IO.File]::Move($stage, $exe) }
        } finally {
            $archive.Dispose()
            if (Test-Path -LiteralPath $stage) { Remove-Item -LiteralPath $stage -Force }
        }
        Write-Host "Installed Dodo $tag at $exe"
        if ($addPath) {
            $updated = (@($userPath, $bin) | Where-Object { $_ }) -join ';'
            [Environment]::SetEnvironmentVariable('Path', $updated, 'User')
        }
        if (($addPath -or ($userPath -split ';' -contains $bin)) -and ($env:Path -split ';' -notcontains $bin)) {
            $env:Path = "$bin;$env:Path"
        }
        if ($skills) {
            $source = Join-Path $temp 'source.zip'
            Invoke-WebRequest "https://github.com/$repo/archive/refs/tags/$tag.zip" -UseBasicParsing -OutFile $source
            $archive = [IO.Compression.ZipFile]::OpenRead($source)
            try {
                Install-Skill $archive (Join-Path $HOME '.agents\skills')
                if ((Test-Path -LiteralPath (Join-Path $HOME '.claude')) -or (Get-Command claude -ErrorAction SilentlyContinue)) {
                    Install-Skill $archive (Join-Path $HOME '.claude\skills')
                }
            } finally { $archive.Dispose() }
        }
        if ($env:Path -split ';' -contains $bin) { Write-Host 'Run: dodo .' }
        else { Write-Host "Run: & '$exe' ." }
    } finally {
        [Net.ServicePointManager]::SecurityProtocol = $tls
        if (Test-Path -LiteralPath $temp) { Remove-Item -LiteralPath $temp -Recurse -Force }
    }
}
