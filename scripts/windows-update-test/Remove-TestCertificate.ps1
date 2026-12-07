# SPDX-License-Identifier: Apache-2.0
#Requires -Version 5.1
#Requires -RunAsAdministrator

$ErrorActionPreference = 'Stop'
$certificate = [Security.Cryptography.X509Certificates.X509Certificate2]::new(
    (Join-Path $PSScriptRoot 'update-test.cer'))
try {
    foreach ($location in @('LocalMachine', 'CurrentUser')) {
        foreach ($store in @('Root', 'TrustedPublisher')) {
            $path = "Cert:\$location\$store\$($certificate.Thumbprint)"
            if (Test-Path $path) { Remove-Item $path }
        }
    }
    Write-Host "Removed trust for this kit's certificate ($($certificate.Thumbprint))."
    Write-Host 'Uninstall the test BitBoxApp through Windows Installed apps if it is still installed.'
} finally {
    $certificate.Dispose()
}
