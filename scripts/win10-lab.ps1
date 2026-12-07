param(
    [Parameter(Mandatory = $true, Position = 0)]
    [ValidateSet(
        "status",
        "docker-up",
        "docker-down",
        "docker-logs",
        "native-start",
        "native-stop",
        "sysproxy",
        "tunnel",
        "deploy",
        "test-pkg",
        "smoke"
    )]
    [string]$Command,

    [Parameter(Position = 1)]
    [string]$Arg1 = "",

    [Parameter(Position = 2)]
    [string]$Arg2 = "",

    [string]$SshHost = "win10"
)

$ErrorActionPreference = "Stop"
$RepoRoot = Split-Path -Parent $PSScriptRoot
$RemoteRoot = "D:\FlowTallyLab"
$RemoteDockerCfg = "D:\FlowTallyLab\docker\.docker-anon"
$RemoteCompose = "D:\FlowTallyLab\docker\docker-compose.yml"

function Invoke-Win10Ps([string]$ScriptText) {
    $wrapped = "`$ProgressPreference = 'SilentlyContinue'`n" + $ScriptText
    $enc = [Convert]::ToBase64String([Text.Encoding]::Unicode.GetBytes($wrapped))
    & ssh -o BatchMode=yes $SshHost "powershell -NoProfile -ExecutionPolicy Bypass -EncodedCommand $enc"
    if ($LASTEXITCODE -ne 0) {
        throw "Remote command failed with exit code $LASTEXITCODE"
    }
}

switch ($Command) {
    "status" {
        Invoke-Win10Ps @"
`$ProgressPreference = 'SilentlyContinue'
`$env:DOCKER_CONFIG = '$RemoteDockerCfg'
Write-Output '=== Docker Stack (flowtally-lab) ==='
docker compose -f $RemoteCompose ps
Write-Output ''
Write-Output '=== Native Windows Kernels ==='
& '$RemoteRoot\native\scripts\kernel.ps1' status
Write-Output ''
Write-Output '=== Win10 System Proxy ==='
& '$RemoteRoot\native\scripts\sysproxy.ps1' status
"@
    }

    "docker-up" {
        Invoke-Win10Ps @"
`$ProgressPreference = 'SilentlyContinue'
`$env:DOCKER_CONFIG = '$RemoteDockerCfg'
docker compose -f $RemoteCompose up -d
docker compose -f $RemoteCompose ps
"@
    }

    "docker-down" {
        Invoke-Win10Ps @"
`$ProgressPreference = 'SilentlyContinue'
`$env:DOCKER_CONFIG = '$RemoteDockerCfg'
docker compose -f $RemoteCompose down
"@
    }

    "docker-logs" {
        $svc = if ($Arg1) { $Arg1 } else { "" }
        Invoke-Win10Ps @"
`$ProgressPreference = 'SilentlyContinue'
`$env:DOCKER_CONFIG = '$RemoteDockerCfg'
docker compose -f $RemoteCompose logs --tail 50 $svc
"@
    }

    "native-start" {
        $target = if ($Arg1) { $Arg1 } else { "all" }
        Invoke-Win10Ps "& '$RemoteRoot\native\scripts\kernel.ps1' start $target"
    }

    "native-stop" {
        $target = if ($Arg1) { $Arg1 } else { "all" }
        Invoke-Win10Ps "& '$RemoteRoot\native\scripts\kernel.ps1' stop $target"
    }

    "sysproxy" {
        $sub = if ($Arg1) { $Arg1 } else { "status" }
        Invoke-Win10Ps "& '$RemoteRoot\native\scripts\sysproxy.ps1' $sub $Arg2"
    }

    "tunnel" {
        Write-Host "Opening SSH tunnels to $SshHost (Ctrl+C to stop)..."
        Write-Host "  Docker APIs -> localhost:29090 (mihomo), 29091 (sing-box), 29092 (v2ray), 29093 (xray)"
        Write-Host "  Native APIs -> localhost:28091 (sing-box), 28092 (v2ray), 28093 (xray)"
        & ssh -N `
            -L 29090:127.0.0.1:29090 `
            -L 29091:127.0.0.1:29091 `
            -L 29092:127.0.0.1:29092 `
            -L 29093:127.0.0.1:29093 `
            -L 28091:127.0.0.1:28091 `
            -L 28092:127.0.0.1:28092 `
            -L 28093:127.0.0.1:28093 `
            $SshHost
    }

    "deploy" {
        $outExe = Join-Path $RepoRoot "build\flowtally-win10.exe"
        New-Item -ItemType Directory -Force -Path (Split-Path $outExe) | Out-Null
        Push-Location $RepoRoot
        try {
            Write-Host "Building flowtally.exe (stripped)..."
            go build -ldflags="-s -w" -o $outExe .
            if ($LASTEXITCODE -ne 0) { throw "go build failed" }
        } finally {
            Pop-Location
        }
        Write-Host "Uploading to ${SshHost}:D:/FlowTallyLab/app/flowtally.exe ..."
        & scp $outExe "${SshHost}:D:/FlowTallyLab/app/flowtally.exe"
        if ($LASTEXITCODE -ne 0) { throw "scp failed" }
        Write-Host "Deployed. Start it inside an RDP session on Win10: D:\FlowTallyLab\app\flowtally.exe"
    }

    "test-pkg" {
        if (-not $Arg1) { throw "Usage: .\scripts\win10-lab.ps1 test-pkg ./internal/mihomo [extra -test flags]" }
        $safeName = ($Arg1 -replace '[^a-zA-Z0-9_-]', '_').Trim('_')
        $localBin = Join-Path $RepoRoot "build\$safeName.test.exe"
        New-Item -ItemType Directory -Force -Path (Split-Path $localBin) | Out-Null
        Push-Location $RepoRoot
        try {
            Write-Host "Compiling test binary for $Arg1..."
            go test -c -o $localBin $Arg1
            if ($LASTEXITCODE -ne 0) { throw "go test -c failed" }
        } finally {
            Pop-Location
        }
        $remoteBin = "D:/FlowTallyLab/app/$safeName.test.exe"
        & scp $localBin "${SshHost}:$remoteBin"
        if ($LASTEXITCODE -ne 0) { throw "scp failed" }
        $extra = if ($Arg2) { $Arg2 } else { "-test.v" }
        Write-Host "Running $remoteBin $extra on $SshHost..."
        Invoke-Win10Ps "& 'D:\FlowTallyLab\app\$safeName.test.exe' $extra"
    }

    "smoke" {
        Invoke-Win10Ps @'
$ErrorActionPreference = 'Continue'
Write-Output '=== 1. Direct target check ==='
curl.exe -sS --max-time 5 http://127.0.0.1:29080/ping.txt
Write-Output ''

Write-Output '=== 2. Docker mihomo (API :29090, Proxy :29190) ==='
curl.exe -sS --max-time 5 -H "Authorization: Bearer flowtally-test" http://127.0.0.1:29090/version
Write-Output ''
curl.exe -sS --max-time 10 -x http://127.0.0.1:29190 http://target/1m.bin -o NUL -w "proxy_status=%{http_code} bytes=%{size_download}`n"
curl.exe -sS --max-time 5 -H "Authorization: Bearer flowtally-test" http://127.0.0.1:29090/connections
Write-Output ''

Write-Output '=== 3. Docker sing-box (API :29091, Proxy :29191) ==='
curl.exe -sS --max-time 5 -H "Authorization: Bearer flowtally-test" http://127.0.0.1:29091/version
Write-Output ''
curl.exe -sS --max-time 10 -x http://127.0.0.1:29191 http://target/1m.bin -o NUL -w "proxy_status=%{http_code} bytes=%{size_download}`n"
curl.exe -sS --max-time 5 -H "Authorization: Bearer flowtally-test" http://127.0.0.1:29091/connections
Write-Output ''

Write-Output '=== 4. Docker v2ray (gRPC API :29092, HTTP Proxy :29192) ==='
curl.exe -sS --max-time 10 -x http://127.0.0.1:29192 http://target/1m.bin -o NUL -w "proxy_status=%{http_code} bytes=%{size_download}`n"
docker exec flowtally-v2ray v2ray api stats --server=127.0.0.1:10085 -json
Write-Output ''

Write-Output '=== 5. Docker xray (gRPC API :29093, HTTP Proxy :29193) ==='
curl.exe -sS --max-time 10 -x http://127.0.0.1:29193 http://target/1m.bin -o NUL -w "proxy_status=%{http_code} bytes=%{size_download}`n"
docker exec flowtally-xray xray api statsquery --server=127.0.0.1:10085
'@
    }
}
