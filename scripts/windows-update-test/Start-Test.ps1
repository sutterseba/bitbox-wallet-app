# SPDX-License-Identifier: Apache-2.0
#Requires -Version 5.1

$ErrorActionPreference = 'Stop'
$identity = [Security.Principal.WindowsIdentity]::GetCurrent()
$principal = [Security.Principal.WindowsPrincipal]::new($identity)
if ($principal.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) {
    throw 'Run this script from a normal PowerShell window. The wallet must not be elevated.'
}
$installDirectory = Join-Path $env:ProgramFiles 'BitBox Update Test'
$version = (Get-Content (Join-Path $installDirectory 'update-version.txt') -Raw).Trim()
if ($version -notin @('4.52.99', '4.53.99')) { throw "Unexpected installed test version: $version" }
$certificate = [Security.Cryptography.X509Certificates.X509Certificate2]::new(
    (Join-Path $PSScriptRoot 'update-test.cer'))
try {
    $broker = Join-Path $installDirectory "bitbox-update-broker-$version.0.exe"
    $signature = Get-AuthenticodeSignature -FilePath $broker
    if ($signature.Status -ne 'Valid' -or $signature.SignerCertificate.Thumbprint -ne $certificate.Thumbprint) {
        throw 'The installed broker does not belong to this test kit. Run Install-Test.ps1 first.'
    }
} finally {
    $certificate.Dispose()
}
if (Get-Process -Name BitBox -ErrorAction SilentlyContinue) {
    throw 'Close every BitBoxApp process before starting the update test.'
}

# A server from another kit would announce or serve the wrong signed installer.
$portCheck = [Net.Sockets.TcpListener]::new([Net.IPAddress]::Loopback, 18453)
try {
    $portCheck.Start()
} finally {
    $portCheck.Stop()
}
$server = Start-Process -FilePath (Join-Path $PSScriptRoot 'bitbox-update-test-server.exe') -NoNewWindow -PassThru
try {
    $ready = $false
    for ($attempt = 0; $attempt -lt 20; $attempt++) {
        $server.Refresh()
        if ($server.HasExited) { throw 'The mock update server stopped. Check whether port 18453 is already in use.' }
        try {
            $response = Invoke-WebRequest 'http://127.0.0.1:18453/desktop.json' -UseBasicParsing -TimeoutSec 1
            $ready = ($response.StatusCode -eq 200)
        } catch {
            Start-Sleep -Milliseconds 250
        }
        if ($ready) { break }
    }
    if (-not $ready) { throw 'The mock update server did not become ready.' }
    Start-Process -FilePath (Join-Path $installDirectory 'BitBox.exe') -ArgumentList '--testnet'
    Write-Host 'Keep this window open. Use the update banner to download and install version 4.53.99.'
    Write-Host 'After relaunch, check the version in About. No funded wallet or hardware device is needed.'
    Read-Host 'Press Enter when you are finished to stop the mock update server' | Out-Null
} finally {
    if (-not $server.HasExited) { Stop-Process -Id $server.Id }
    $server.Dispose()
}
