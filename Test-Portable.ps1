#requires -Version 7.0
# Тест поставки в отдельной временной копии. Реальные проекты и слушатели не изменяются.
$ErrorActionPreference = 'Stop'
$PSNativeCommandUseErrorActionPreference = $true
$original = Get-Location
$oldPath = $env:PATH
$oldLocal = $env:LOCALAPPDATA
$oldTray = $env:CLAY_LAUNCHER_TEST_NO_TRAY
$test = Join-Path ([IO.Path]::GetTempPath()) "Тест Clayzor $([guid]::NewGuid())"
$tool = Join-Path $test 'tools\Clayzor.Launcher'
$exe = Join-Path $tool 'artifacts\Clayzor.Launcher.exe'
$file = Join-Path $tool 'launcher.json'
$started = $false
function Confirm-LauncherTest([bool]$Condition, [string]$Failure) {
    if (!$Condition) { throw $Failure }
}
try {
    foreach ($directory in 'src\Пример','tools\Clayzor.Launcher\artifacts','local') {
        New-Item -ItemType Directory -Path (Join-Path $test $directory) | Out-Null
    }
    New-Item -ItemType File -Path (Join-Path $test 'Clayzor.sln') | Out-Null
    Copy-Item -LiteralPath (Join-Path $PSScriptRoot 'artifacts\Clayzor.Launcher.exe') -Destination $exe
    $expected = (Get-Content (Join-Path $PSScriptRoot 'artifacts\Clayzor.Launcher.exe.sha256') -Raw).Trim()
    Confirm-LauncherTest ((Get-FileHash $exe).Hash -eq $expected) 'Контрольная сумма'
    $candidate = [Net.Sockets.TcpListener]::new([Net.IPAddress]::Loopback,0)
    $candidate.Start()
    $port = $candidate.LocalEndpoint.Port
    $candidate.Stop()
    $cfg = Get-Content (Join-Path $PSScriptRoot 'launcher.json') -Raw | ConvertFrom-Json
    $cfg.server.port = $port
    $cfg | ConvertTo-Json -Depth 40 | Set-Content -LiteralPath $file
    $env:LOCALAPPDATA = Join-Path $test 'local'
    $env:CLAY_LAUNCHER_TEST_NO_TRAY = '1'
    $env:PATH = "$env:SystemRoot\System32"
    Set-Location $env:TEMP
    Confirm-LauncherTest (!(Get-Command go.exe,git.exe,dotnet.exe -ErrorAction SilentlyContinue)) 'Инструменты доступны в PATH'
    Confirm-LauncherTest ((& $exe root) -eq $test) 'Неверный корень'
    $session = & $exe serve --json | ConvertFrom-Json
    $started = $true
    Confirm-LauncherTest ($session.url -eq "http://localhost:$port/") 'Неверный порт'
    $status = & $exe status --json | ConvertFrom-Json
    Confirm-LauncherTest (@($status | Where-Object state -eq 'missing').Count -eq $cfg.apps.Count) 'Нет диагностики отсутствующих модулей'
    $outside = Join-Path $test 'outside'
    $junction = Join-Path $test 'src\Junction'
    New-Item -ItemType Directory -Path $outside | Out-Null
    '<Project />' | Set-Content -LiteralPath (Join-Path $outside 'Outside.csproj')
    New-Item -ItemType Junction -Path $junction -Target $outside | Out-Null
    try {
        $PSNativeCommandUseErrorActionPreference = $false
        $errorText = & $exe config register --auto-port --id Outside --title 'Внешняя ссылка' --project 'src/Junction/Outside.csproj' --json 2>&1
        Confirm-LauncherTest ($LASTEXITCODE -eq 1 -and "$errorText" -match 'перенаправление') "Регистрация пути через junction ($LASTEXITCODE) $errorText"
    } finally {
        $PSNativeCommandUseErrorActionPreference = $true
        if ((Get-Item -LiteralPath $junction).LinkType -eq 'Junction') { Remove-Item -LiteralPath $junction }
    }
    $project = 'src/Пример/Example.csproj'
    '<Project Sdk="Microsoft.NET.Sdk.Web"/>' | Set-Content -LiteralPath (Join-Path $test $project)
    $registered = & $exe config register --auto-port --id Example --title 'Тест без поиска' --project $project --json | ConvertFrom-Json
    Confirm-LauncherTest ($registered.port -ge $cfg.ports.first -and !$registered.forms.Count) 'Регистрация без формы'
    $page = Join-Path $test 'src/Пример/Search.razor'
    '@page "/demo"' | Set-Content -LiteralPath $page
    $scan = & $exe config scan --json | ConvertFrom-Json
    Confirm-LauncherTest ('/demo' -in $scan.findings.path) 'Новый маршрут пропущен'
    $cfg = Get-Content $file -Raw | ConvertFrom-Json
    $cfg.apps[-1].forms = @(@{id='example.demo';title='Форма';path='/demo';parameters=@(@{key='name';type='string';label='Имя';description='Поиск'})})
    $cfg | ConvertTo-Json -Depth 40 | Set-Content -LiteralPath $file -Encoding utf8BOM
    Start-Sleep -Milliseconds 1100
    $link = & $exe open example.demo --url-only --param 'name=А & Б+' --json | ConvertFrom-Json
    Confirm-LauncherTest ($link.url -eq "http://localhost:$($registered.port)/demo?name=%D0%90+%26+%D0%91%2B") 'Кодирование адреса'
    $scan = & $exe config scan --json | ConvertFrom-Json
    Confirm-LauncherTest ($scan.matched -eq 1) 'Форма не зарегистрирована'
    Move-Item -LiteralPath $file -Destination "$file.old"
    Copy-Item -LiteralPath "$file.old" -Destination $file
    $held = [IO.File]::Open($file,'Open','ReadWrite','None')
    try { Start-Sleep -Milliseconds 650 } finally { $held.Dispose() }
    Start-Sleep -Milliseconds 900
    $again = & $exe serve --json | ConvertFrom-Json
    Confirm-LauncherTest ($again.pid -eq $session.pid) 'Смена процесса при внешнем сохранении'
    $session = & $exe config reload --json | ConvertFrom-Json
    Confirm-LauncherTest (!$session.error) 'Не восстановлен реестр'
    Write-Output "PASS portable, localhost:$port, Example $($registered.port)"
} finally {
    try {
        if ($started) { & $exe shutdown | Out-Null }
        Set-Location $original
    } finally {
        $env:PATH = $oldPath
        $env:LOCALAPPDATA = $oldLocal
        $env:CLAY_LAUNCHER_TEST_NO_TRAY = $oldTray
    }
    $resolved = (Resolve-Path -LiteralPath $test).Path
    $base = (Resolve-Path -LiteralPath ([IO.Path]::GetTempPath())).Path.TrimEnd('\')
    if ((Split-Path $resolved -Parent) -eq $base -and (Split-Path $resolved -Leaf) -match '^Тест Clayzor [a-f0-9-]{36}$' -and
        !(Get-Item -LiteralPath $resolved).LinkType -and !(Get-ChildItem -LiteralPath $resolved -Force -Recurse -Attributes ReparsePoint)) {
        Start-Sleep -Milliseconds 350
        Remove-Item -LiteralPath $resolved -Recurse -Force
    }
}
