# SPDX-License-Identifier: Apache-2.0
#Requires -Version 7.0
#Requires -RunAsAdministrator

param([Parameter(Mandatory = $true)][string]$OutputDirectory)

$ErrorActionPreference = 'Stop'
$repo = (Resolve-Path (Join-Path $PSScriptRoot '../..')).Path
$gitBash = Join-Path $env:ProgramFiles 'Git/bin/bash.exe'
if (-not (Test-Path -LiteralPath $gitBash -PathType Leaf)) {
    throw "Git Bash was not found at $gitBash"
}
$output = [IO.Path]::GetFullPath($OutputDirectory)
New-Item -ItemType Directory -Force -Path $output | Out-Null
if (Get-ChildItem -Force $output | Select-Object -First 1) {
    throw 'OutputDirectory must be empty.'
}

function Invoke-Native([string]$Command, [string[]]$Arguments) {
    Write-Host "Running: $Command $($Arguments -join ' ')"
    & $Command @Arguments
    if ($LASTEXITCODE -ne 0) { throw "$Command failed with exit code $LASTEXITCODE" }
}

function Sign-TestFile([string]$Path) {
    Write-Host "Signing $Path"
    $signature = Set-AuthenticodeSignature -FilePath $Path -Certificate $certificate -HashAlgorithm SHA256
    if ($signature.Status -ne 'Valid') {
        throw "Signing $Path failed: $($signature.StatusMessage)"
    }
}

$versionFile = Join-Path $repo 'APP_VERSION'
$keyFile = Join-Path $repo 'backend/appupdate/install/release_key_testbuild_windows.go'
$originalVersion = [IO.File]::ReadAllBytes($versionFile)
$originalKey = [IO.File]::ReadAllBytes($keyFile)
$originalGoFlags = $env:GOFLAGS
$originalKit = $env:BITBOX_UPDATE_TEST_KIT
$certificate = $null

Push-Location $repo
try {
    # Only the public certificate leaves this runner. Both builds share this run's key.
    Write-Host 'Creating the test signing certificate'
    $certificate = New-SelfSignedCertificate -Type CodeSigningCert `
        -Subject 'CN=BitBoxApp CI update test' -CertStoreLocation 'Cert:\CurrentUser\My' `
        -KeyAlgorithm RSA -KeyLength 2048 -HashAlgorithm SHA256 -KeyExportPolicy NonExportable `
        -NotAfter (Get-Date).AddDays(14)
    $publicCertificate = Join-Path $output 'update-test.cer'
    [IO.File]::WriteAllBytes($publicCertificate, $certificate.RawData)
    # CurrentUser\Root can show a native consent dialog and hang an unattended runner.
    foreach ($store in @('Root', 'TrustedPublisher')) {
        Write-Host "Trusting the test certificate in LocalMachine\$store"
        Import-Certificate -FilePath $publicCertificate -CertStoreLocation "Cert:\LocalMachine\$store" | Out-Null
    }
    $publicKey = [Security.Cryptography.X509Certificates.RSACertificateExtensions]::GetRSAPublicKey($certificate)
    try {
        $pin = [Convert]::ToHexString([Security.Cryptography.SHA256]::HashData(
            $publicKey.ExportSubjectPublicKeyInfo())).ToLowerInvariant()
    } finally {
        $publicKey.Dispose()
    }
    $generatedKey = @"
// SPDX-License-Identifier: Apache-2.0

//go:build appupdatetest

package install

const releaseKey = "$pin"
"@
    [IO.File]::WriteAllText($keyFile, $generatedKey + "`n", [Text.UTF8Encoding]::new($false))
    $env:GOFLAGS = "$originalGoFlags -tags=appupdatetest".Trim()

    foreach ($version in @('4.52.99', '4.53.99')) {
        Write-Host "::group::Build and sign version $version"
        [IO.File]::WriteAllText($versionFile, "$version`n", [Text.UTF8Encoding]::new($false))
        Invoke-Native $gitBash @('-c', 'make qt-windows WINDOWS_INSTALLER=0')
        Push-Location (Join-Path $repo 'frontends/qt')
        try {
            # Vendor DLL signatures remain untouched.
            foreach ($name in @('BitBox.exe', 'libserver.dll', 'bitbox-app-update.exe')) {
                Sign-TestFile (Join-Path $PWD "build/windows/$name")
            }
            $broker = Join-Path $PWD 'build/bitbox-update-broker.exe'
            Sign-TestFile $broker
            Invoke-Native 'makensis' @(
                "-DVERSION=$version.0", "-DAPP_VERSION=$version", '-DBINDIR=build\windows',
                '-DBROKERFILE=build\bitbox-update-broker.exe', '-DICONFILE=resources\win\icon.ico', 'setup.nsi'
            )
            Sign-TestFile (Join-Path $PWD 'BitBox-installer.exe')
            Copy-Item 'BitBox-installer.exe' (Join-Path $output "BitBox-$version-win64-installer.exe")
            Copy-Item $broker (Join-Path $output "bitbox-update-broker-$version.0.exe")
        } finally {
            Pop-Location
        }
        Write-Host '::endgroup::'
    }

    Invoke-Native 'go' @('build', '-mod=vendor', '-trimpath', '-o',
        (Join-Path $output 'bitbox-update-test-server.exe'), './cmd/bitbox-update-test-server')
    foreach ($name in @('Install-Test.ps1', 'Start-Test.ps1', 'Remove-TestCertificate.ps1', 'README.md')) {
        Copy-Item (Join-Path $PSScriptRoot $name) (Join-Path $output $name)
    }
    $env:BITBOX_UPDATE_TEST_KIT = $output
    Write-Host 'Validating both signed installers and brokers'
    Invoke-Native 'go' @('test', '-mod=vendor', './backend/appupdate/...')
    Write-Host "Created Windows update test kit in $output"
} finally {
    [IO.File]::WriteAllBytes($versionFile, $originalVersion)
    [IO.File]::WriteAllBytes($keyFile, $originalKey)
    $env:GOFLAGS = $originalGoFlags
    $env:BITBOX_UPDATE_TEST_KIT = $originalKit
    if ($null -ne $certificate) {
        foreach ($store in @('Root', 'TrustedPublisher')) {
            Remove-Item "Cert:\LocalMachine\$store\$($certificate.Thumbprint)" -ErrorAction SilentlyContinue
        }
        Remove-Item "Cert:\CurrentUser\My\$($certificate.Thumbprint)" -DeleteKey -ErrorAction SilentlyContinue
        $certificate.Dispose()
    }
    Pop-Location
}
