#requires -Version 7.0
param([ValidatePattern('^[a-zA-Z0-9._-]+$')][string]$Version = '1.0.0')
$ErrorActionPreference = 'Stop'
$PSNativeCommandUseErrorActionPreference = $true
$go = (Get-Command go.exe -ErrorAction SilentlyContinue).Source
if (!$go) {
    $go = Get-ChildItem "$env:LOCALAPPDATA\Programs\GoSDK-*\go\bin\go.exe" -ErrorAction SilentlyContinue |
        Sort-Object LastWriteTime -Descending | Select-Object -First 1 -ExpandProperty FullName
}
if (!$go) { throw 'Для сборки требуется Go SDK для Windows x64.' }
$out = Join-Path $PSScriptRoot 'artifacts'
[void][IO.Directory]::CreateDirectory($out)
$exe = Join-Path $out 'Clayzor.Launcher.exe'
$tmp = Join-Path $out "candidate-$([guid]::NewGuid()).exe"
$previous = $env:CGO_ENABLED
Push-Location (Join-Path $PSScriptRoot 'src')
try {
    $env:CGO_ENABLED = '0'
    if ((& $go env GOOS) -ne 'windows' -or (& $go env GOARCH) -ne 'amd64') { throw 'Нужна цель windows/amd64' }
    $dirty = & (Join-Path (Split-Path $go) 'gofmt.exe') -l .
    if ($dirty) { throw "Выполните gofmt -w для файлов $dirty" }
    & $go vet ./...
    & $go test ./...
    & $go build -trimpath -buildvcs=false -ldflags "-s -w -X main.version=$Version" -o $tmp .
    if ((& $tmp version) -ne "Clayzor.Launcher $Version") { throw 'Неверная версия сборки' }
    $hash = (Get-FileHash -LiteralPath $tmp -Algorithm SHA256).Hash
    try { [IO.File]::Move($tmp,$exe,$true) }
    catch { throw "Не удалось заменить EXE. Закройте только Launcher и повторите сборку. $_" }
    [IO.File]::WriteAllText("$exe.sha256", $hash)
    Write-Output "$exe $hash"
} finally {
    $env:CGO_ENABLED = $previous
    Pop-Location
    if (Test-Path -LiteralPath $tmp) { Remove-Item -LiteralPath $tmp }
}
