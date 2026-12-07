# SPDX-License-Identifier: Apache-2.0
#Requires -Version 5.1
#Requires -RunAsAdministrator

$ErrorActionPreference = 'Stop'
$installDirectory = Join-Path $env:ProgramFiles 'BitBox Update Test'

# NSIS uses the normal BitBoxApp registry identity. Require a clean test machine.
foreach ($hive in @('HKLM:', 'HKCU:')) {
    foreach ($prefix in @('SOFTWARE', 'SOFTWARE\WOW6432Node')) {
        foreach ($key in @('BitBoxApp', 'Microsoft\Windows\CurrentVersion\Uninstall\BitBoxApp')) {
            if (Test-Path "$hive\$prefix\$key") {
                throw 'An existing BitBoxApp installation was found. Use a clean Windows VM or Sandbox.'
            }
        }
    }
}
foreach ($directory in @($installDirectory, (Join-Path $env:ProgramFiles 'BitBox'),
        (Join-Path ${env:ProgramFiles(x86)} 'BitBox'))) {
    if (Test-Path $directory) { throw "An existing installation directory was found: $directory" }
}
if (Get-Process -Name BitBox -ErrorAction SilentlyContinue) {
    throw 'Close every BitBoxApp process before installing the test build.'
}

$certificatePath = Join-Path $PSScriptRoot 'update-test.cer'
$certificate = [Security.Cryptography.X509Certificates.X509Certificate2]::new($certificatePath)
try {
    if ($certificate.NotAfter -le (Get-Date)) { throw 'This test certificate has expired. Build a new CI kit.' }
    foreach ($store in @('Root', 'TrustedPublisher')) {
        Import-Certificate -FilePath $certificatePath -CertStoreLocation "Cert:\LocalMachine\$store" | Out-Null
    }
    $installer = Join-Path $PSScriptRoot 'BitBox-4.52.99-win64-installer.exe'
    $signature = Get-AuthenticodeSignature -FilePath $installer
    if ($signature.Status -ne 'Valid' -or $signature.SignerCertificate.Thumbprint -ne $certificate.Thumbprint) {
        throw 'The source installer does not have a valid signature from this test kit.'
    }
    $process = Start-Process -FilePath $installer -ArgumentList "/S /D=$installDirectory" -Wait -PassThru
    if ($process.ExitCode -ne 0) { throw "Test installer failed with exit code $($process.ExitCode)." }
    if ((Get-Content (Join-Path $installDirectory 'update-version.txt') -Raw).Trim() -ne '4.52.99') {
        throw 'The installed version receipt does not match the source test build.'
    }
} finally {
    $certificate.Dispose()
}
Write-Host 'Installed version 4.52.99. Close this administrator window.'
Write-Host 'Run Start-Test.ps1 from a normal, non-administrator PowerShell window.'
