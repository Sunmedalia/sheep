# Offline installer smoke tests. Run with powershell -NoProfile -File scripts/test_install.ps1
$ErrorActionPreference = 'Stop'
Add-Type -AssemblyName System.IO.Compression.FileSystem
$root = Join-Path ([IO.Path]::GetTempPath()) ("dodo-test-" + [guid]::NewGuid())
$installer = Get-Content -Raw -LiteralPath (Join-Path $PSScriptRoot '../install.ps1')
$osBefore, $archBefore, $wowBefore = $env:OS, $env:PROCESSOR_ARCHITECTURE, $env:PROCESSOR_ARCHITEW6432
function Read-Host($Prompt) {
    if ($Prompt -like 'Add *') { return 'n' }
    return $script:skillAnswer
}
function Invoke-RestMethod($Uri) { return @{ tag_name = 'v1.2.3' } }
function Invoke-WebRequest($Uri, $OutFile, [switch]$UseBasicParsing) {
    switch ($Uri) {
        'https://github.com/Sunmedalia/dodo/releases/download/v1.2.3/SHA256SUMS' {
            "$script:hash  dodo_1.2.3_windows_amd64.zip" | Set-Content -LiteralPath $OutFile -Encoding ASCII
        }
        'https://github.com/Sunmedalia/dodo/releases/download/v1.2.3/dodo_1.2.3_windows_amd64.zip' {
            Copy-Item -LiteralPath "$root/bin.zip" -Destination $OutFile
        }
        'https://github.com/Sunmedalia/dodo/archive/refs/tags/v1.2.3.zip' {
            if ($script:skillAnswer -eq 'n') { throw 'Unexpected skill download' }
            Copy-Item -LiteralPath "$root/source.zip" -Destination $OutFile
        }
        default { throw "Unexpected URL: $Uri" }
    }
}
try {
    $env:OS = 'Windows_NT'
    $env:PROCESSOR_ARCHITECTURE = 'AMD64'
    $env:PROCESSOR_ARCHITEW6432 = $null
    Set-Variable -Scope Script -Name HOME -Value $root -Force
    $skill = "$root/source/dodo-1.2.3/.agents/skills/dodo"
    New-Item -ItemType Directory -Path "$root/bin", "$skill/references", "$root/.claude" -Force | Out-Null
    'verified' | Set-Content "$root/bin/dodo.exe"
    'skill' | Set-Content "$skill/SKILL.md"
    'reference' | Set-Content "$skill/references/hooks.md"
    [IO.Compression.ZipFile]::CreateFromDirectory("$root/bin", "$root/bin.zip")
    [IO.Compression.ZipFile]::CreateFromDirectory("$root/source", "$root/source.zip")
    $script:hash = (Get-FileHash "$root/bin.zip").Hash
    $script:skillAnswer = 'n'
    Invoke-Expression $installer
    $exe = "$root/.local/bin/dodo.exe"
    if ((Get-Content $exe) -ne 'verified') { throw 'Incorrect executable' }
    'original' | Set-Content $exe
    $valid = $script:hash
    $script:hash = '0' * 64
    try { Invoke-Expression $installer; throw 'Accepted bad checksum' }
    catch { if ($_.Exception.Message -notlike 'SHA-256 mismatch*') { throw } }
    if ((Get-Content $exe) -ne 'original') { throw 'Damaged old binary' }
    $script:hash = $valid
    $script:skillAnswer = ''
    Invoke-Expression $installer
    if ((Get-Content $exe) -ne 'verified') { throw 'Upgrade failed' }
    foreach ($target in @('.agents', '.claude')) {
        if ((Get-Content "$root/$target/skills/dodo/references/hooks.md") -ne 'reference') { throw 'Missing reference' }
    }
    'local changes' | Set-Content "$root/.agents/skills/dodo/SKILL.md"
    Invoke-Expression $installer
    $backup = Get-ChildItem -Force -Directory "$root/.agents/skills" -Filter '.dodo-backup.*'
    if ((Get-Content (Join-Path $backup.FullName 'SKILL.md')) -ne 'local changes') { throw 'Missing skill backup' }
    Write-Host 'Installer tests passed.'
} finally {
    $env:OS, $env:PROCESSOR_ARCHITECTURE, $env:PROCESSOR_ARCHITEW6432 = $osBefore, $archBefore, $wowBefore
    if (Test-Path -LiteralPath $root) { Remove-Item -LiteralPath $root -Force -Recurse }
}
