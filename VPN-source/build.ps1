# 編譯全部版本，結果放到 VPN-PC、VPN-Android、web/vpn。需要的工具看 README.md
#   powershell -ExecutionPolicy Bypass -File build.ps1            全部
#   powershell -ExecutionPolicy Bypass -File build.ps1 -Only pc   只編譯 pc、server 或 android
param([ValidateSet('all', 'pc', 'server', 'android')][string]$Only = 'all')

$Src = $PSScriptRoot
$Root = Split-Path -Parent $Src

# 執行一個程式，失敗就停下來（go、gradle 的進度會印到 stderr，不能當成錯誤）
function Invoke-Step([string]$dir, [string]$exe, [string[]]$argv) {
    Push-Location $dir
    try { & $exe @argv } finally { Pop-Location }
    if ($LASTEXITCODE -ne 0) { Write-Host "$exe $argv 失敗（代碼 $LASTEXITCODE）" -ForegroundColor Red; exit 1 }
}

if ($Only -in 'all', 'server') {
    Invoke-Step "$Src\server" 'go' @('test', './...')
    $env:CGO_ENABLED = '0'; $env:GOOS = 'linux'
    foreach ($arch in 'arm64', 'amd64') {
        $env:GOARCH = $arch
        Invoke-Step "$Src\server" 'go' @('build', '-trimpath', '-ldflags', '-s -w', '-o', "$Root\web\vpn\vpnctl-linux-$arch", '.')
    }
    $env:CGO_ENABLED = ''; $env:GOOS = ''; $env:GOARCH = ''
}

if ($Only -in 'all', 'pc') {
    Copy-Item "$Src\ui\index.html" "$Src\pc\ui.html" -Force
    Invoke-Step "$Src\pc" 'go' @('test', './...')
    New-Item -ItemType Directory -Force "$Root\VPN-PC" | Out-Null
    Invoke-Step "$Src\pc" 'go' @('build', '-trimpath', '-ldflags', '-s -w -H=windowsgui', '-o', "$Root\VPN-PC\VPN.exe", '.')
}

if ($Only -in 'all', 'android') {
    New-Item -ItemType Directory -Force "$Src\android\app\src\main\assets", "$Root\VPN-Android" | Out-Null
    Copy-Item "$Src\ui\index.html" "$Src\android\app\src\main\assets\index.html" -Force
    Invoke-Step "$Src\android" 'cmd' @('/c', 'gradlew.bat', '--no-daemon', '-q', 'testReleaseUnitTest', 'assembleRelease')
    Copy-Item "$Src\android\app\build\outputs\apk\release\app-release.apk" "$Root\VPN-Android\VPN.apk" -Force
}
Write-Host '完成' -ForegroundColor Green
