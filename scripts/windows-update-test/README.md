# Windows in-app update test kit

This kit tests **4.52.99 → 4.53.99**, built from the same updater source. These are
dummy versions, not production releases. No hardware wallet or funds are needed.

## Get the kit

Push the `test/windows-in-app-update` branch and wait for the **windows** job in
the **ci** workflow. Download and extract the artifact named
`BitBoxApp-windows-update-test-<commit>` in full. The ordinary unsigned Windows
installer artifact is not produced for this branch.

The kit contains two installers, their signed brokers, a standalone mock update
server, a public test certificate, and the scripts below. It needs no Python,
Go, or web server installed on the tester's computer. Keep all files together.

## Test on Windows

Use a disposable Windows VM or Windows Sandbox. The installers use the real
BitBoxApp registry keys, and the test certificate must be
trusted by the machine so both the wallet and elevated broker can verify it.
The setup script refuses to overwrite an existing BitBoxApp installation.

1. In an **administrator** Windows PowerShell window, change to the extracted
   kit directory and run:

   ```powershell
   powershell -NoProfile -ExecutionPolicy Bypass -File .\Install-Test.ps1
   ```

   This trusts this kit's public certificate and installs version **4.52.99**.
   It does not start the wallet as administrator.

2. Close the administrator window. Open an ordinary, **non-administrator**
   PowerShell window in the kit directory and run:

   ```powershell
   powershell -NoProfile -ExecutionPolicy Bypass -File .\Start-Test.ps1
   ```

   Keep the mock server running throughout the test. The app launches in testnet
   mode. The server binds only to `127.0.0.1:18453` and serves the newer installer
   from this kit. These builds never consult the production update feed.

3. Check the current version in **About**: it should be **4.52.99**. The update
   banner (also reachable through About) should offer **4.53.99**. If needed,
   check for updates again after the server starts. Leave Tor/proxy settings off
   for this local test.

4. Download the update, then select the install/restart action. The wallet should
   close, Windows should request elevation for the test-signed update broker,
   and the wallet should reopen automatically. Approve this UAC prompt.

5. Verify **4.53.99** in About, no further update offer, and `4.53.99` in
   `C:\Program Files\BitBox Update Test\update-version.txt`. This checks that the new backend
   and the installation receipt agree.

Do not launch the app using **Run as administrator**: native updates deliberately
require an unelevated wallet. A standard user can supply administrator credentials
at the broker's UAC prompt.

## Useful failure cases

- Stop the server before downloading: the download should fail without closing
  the app. Restart the server and retry.
- Cancel the broker's UAC prompt: the original wallet should reopen at 4.52.99.
- Try opening another wallet instance during installation: the installation lock
  should prevent conflicting access.
- To repeat a successful update, close the wallet, uninstall BitBoxApp using
  Windows Settings, and install the seed again with `Install-Test.ps1`.

For failures, capture the displayed error, whether UAC appeared, the version
before/after, and `%LOCALAPPDATA%\BitBoxApp-Updates\installer.log`.
Include the CI run/commit so the certificate and both installers can be matched.

## Clean up

Close the wallet and mock server, uninstall BitBoxApp using Windows Settings,
then remove this kit's certificate from an administrator PowerShell window:

```powershell
powershell -NoProfile -ExecutionPolicy Bypass -File .\Remove-TestCertificate.ps1
```

Alternatively, discard the disposable VM/Sandbox. Do not keep using this dummy
build: its update feed is local and its test certificate expires.

## Build and trust model

The CI job uses the normal Windows Qt toolchain and builds the app twice with
the `appupdatetest` Go build tag. `APP_VERSION` is changed only during each build,
so the backend version, installer version resource, and receipt match. CI creates
one temporary code-signing certificate, pins its public key in both builds, and
signs the app, helper, broker, and installers. Only the **public** certificate is
included in the artifact; the private key is not exported.

The normal build keeps the production endpoints and release-key pin. Test builds
retain Authenticode verification, the exact key pin, version checks, protected
installation permissions, receipts, installation locks, and the real UAC handoff.
CI runs the native updater tests against the signed fixture before exporting it.

Simply lowering the version to 4.52.99 would show the production update prompt,
but the normal CI broker is unsigned, so native installation is unavailable.
Older production installers also do not implement this branch's receipt, broker,
and inherited-lock protocol. Using both builds from this kit exercises the whole
new protocol consistently.
