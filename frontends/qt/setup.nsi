# SPDX-License-Identifier: Apache-2.0

Name "BitBoxApp"

# Need admin privileges for writing to $PROGRAMFILES64 and HKLM.
# Unfortunately, the installer mixes per-user and system-wide things.
# TODO: Switch to per-user install and drop admin execution level.
RequestExecutionLevel admin
SetCompressor /SOLID lzma

# General Symbol Definitions
!define REGKEY "SOFTWARE\$(^Name)"
!ifndef VERSION
!error "VERSION define not provided (pass -DVERSION=major.minor.patch.build)"
!endif
!ifndef APP_VERSION
!error "APP_VERSION define not provided (pass -DAPP_VERSION=major.minor.patch)"
!endif
!ifndef BINDIR
!error "BINDIR define not provided (pass -DBINDIR=<directory containing BitBox.exe>)"
!endif
!ifndef BROKERFILE
!error "BROKERFILE define not provided (pass -DBROKERFILE=<path to update broker>)"
!endif
!ifndef ICONFILE
!error "ICONFILE define not provided (pass -DICONFILE=<path to installer icon>)"
!endif
!define COMPANY "Shift Crypto AG"
!define URL https://github.com/BitBoxSwiss/bitbox-wallet-app/releases/
!define UNINSTALL_KEY "SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\$(^Name)"
!define APP_EXE "BitBox.exe"
!define WALLET_LOCK "$INSTDIR\.bitbox-wallet.lock"
!define AOPP_EXE "$\"$INSTDIR\${APP_EXE}$\" $\"%1$\""

# MUI Symbol Definitions
!define MUI_ICON "${ICONFILE}"
!define MUI_WELCOMEFINISHPAGE_UNICON "${ICONFILE}"
!define MUI_HEADERIMAGE "${ICONFILE}"
!define MUI_HEADERIMAGE_RIGHT "${ICONFILE}"
!define MUI_HEADERIMAGE_UNICON "${ICONFILE}"
!define MUI_FINISHPAGE_NOAUTOCLOSE
!define MUI_STARTMENUPAGE_REGISTRY_ROOT HKLM
!define MUI_STARTMENUPAGE_REGISTRY_KEY ${REGKEY}
!define MUI_STARTMENUPAGE_REGISTRY_VALUENAME StartMenuGroup
!define MUI_STARTMENUPAGE_DEFAULTFOLDER "BitBox"
!define MUI_FINISHPAGE_RUN "$WINDIR\explorer.exe"
!define MUI_FINISHPAGE_RUN_PARAMETERS "$INSTDIR\${APP_EXE}"
!define MUI_UNICON "${ICONFILE}"
!define MUI_UNWELCOMEFINISHPAGE_UNICON "${ICONFILE}"
!define MUI_UNFINISHPAGE_NOAUTOCLOSE

# Included files
!include Sections.nsh
!include MUI2.nsh
!include x64.nsh
!include FileFunc.nsh

# Variables
Var StartMenuGroup
Var UpdateMode
Var WalletLock

# Installer pages
!insertmacro MUI_PAGE_WELCOME
!insertmacro MUI_PAGE_DIRECTORY
!insertmacro MUI_PAGE_STARTMENU Application $StartMenuGroup
!insertmacro MUI_PAGE_INSTFILES
!insertmacro MUI_PAGE_FINISH
!insertmacro MUI_UNPAGE_CONFIRM
!insertmacro MUI_UNPAGE_INSTFILES

# Installer languages
!insertmacro MUI_LANGUAGE English
LangString UninstallFailed ${LANG_ENGLISH} "Some BitBoxApp files remain in $INSTDIR. Close programs using this folder and remove it."
LangString UninstallPathMismatch ${LANG_ENGLISH} "Run the uninstaller from the registered BitBoxApp installation folder."
LangString SpecifyLegacyPath ${LANG_ENGLISH} "Select your existing BitBoxApp folder ($1) on the directory page, or supply it with /D=path."
LangString WalletRunning ${LANG_ENGLISH} "BitBoxApp is running. Please close it first and restart the installer."
LangString PrepareFailed ${LANG_ENGLISH} "Could not prepare the BitBoxApp installation folder."
LangString ReplaceFilesFailed ${LANG_ENGLISH} "Could not replace the BitBoxApp files."
LangString InstallBrokerFailed ${LANG_ENGLISH} "Could not install the update broker."

# Installer attributes
OutFile BitBox-installer.exe
InstallDir $PROGRAMFILES64\BitBox
CRCCheck on
XPStyle on
BrandingText " "
ShowInstDetails show
VIProductVersion ${VERSION}
VIAddVersionKey ProductName "BitBoxApp"
VIAddVersionKey ProductVersion "${VERSION}"
VIAddVersionKey CompanyName "${COMPANY}"
VIAddVersionKey CompanyWebsite "${URL}"
VIAddVersionKey FileVersion "${VERSION}"
VIAddVersionKey FileDescription ""
VIAddVersionKey LegalCopyright ""
InstallDirRegKey HKLM "${REGKEY}" Path
ShowUninstDetails show

Function .onInit
    ${GetParameters} $0
    ClearErrors
    ${GetOptions} $0 "/UPDATE" $1
    ${IfNot} ${Errors}
        StrCpy $UpdateMode 1
    ${EndIf}
    # A legacy HKCU path is only a hint to the user choosing the destination.
    ReadRegStr $1 HKLM "${REGKEY}" Path
    StrCmp $1 "" 0 done
    System::Call 'kernel32::GetCommandLineW() w.r0'
    ${GetOptions} $0 "/D=" $1
    IfErrors 0 done
    ReadRegStr $1 HKCU "${REGKEY}" Path
    StrCmp $1 "" done
    StrCmp $1 $INSTDIR done
    MessageBox MB_OK "$(SpecifyLegacyPath)" /SD IDOK
    ${If} ${Silent}
        DetailPrint "$(SpecifyLegacyPath)"
        SetErrorLevel 73
        Quit
    ${EndIf}
    done:
FunctionEnd

# The receipt is published only after a complete installation. Flush its
# invalidation before changing any files so interruption leaves a repairable state.
!macro WriteReceipt value
    ClearErrors
    FileOpen $0 "$INSTDIR\update-version.txt" w
    ${If} $0 != ""
        FileWrite $0 "${value}"
        System::Call 'kernel32::FlushFileBuffers(p r0)i.r1'
        FileClose $0
        ${If} $1 == 0
            SetErrors
        ${EndIf}
    ${EndIf}
    ${If} ${Errors}
        SetErrorLevel 1
        Abort "$(ReplaceFilesFailed)"
    ${EndIf}
!macroend

# Installer sections
Section -Main SEC0000
    # Older installations predate the wallet lock.
    StrCmp $UpdateMode 1 notRunning
    FindWindow $0 "" "BitBoxApp"
    StrCmp $0 0 notRunning
    running:
        MessageBox MB_OK|MB_ICONEXCLAMATION "$(WalletRunning)" /SD IDOK
        # Reserved by the update broker for an untouched installation.
        SetErrorLevel 74
        Quit
    notRunning:

    # Give newly created payload files and directories an administrative owner,
    # including when the elevated account's default owner is an individual SID.
    System::Call 'advapi32::OpenProcessToken(p -1, i 0x80, *p .r1)i.r0'
    StrCmp $0 0 prepareFailed
    System::Call 'advapi32::ConvertStringSidToSidW(w "S-1-5-32-544", *p .r2)i.r0'
    StrCmp $0 0 prepareFailed
    System::Call 'advapi32::SetTokenInformation(p r1, i 4, *p r2, i ${NSIS_PTR_SIZE})i.r0'
    System::Call 'kernel32::LocalFree(p r2)'
    System::Call 'kernel32::CloseHandle(p r1)'
    StrCmp $0 0 prepareFailed
    CreateDirectory "$INSTDIR"
    ${If} $UpdateMode == 1
        # The broker passes its exclusive handle as stdin. Verify the path and
        # sharing mode before accepting it in place of opening our own lock.
        System::Call 'kernel32::GetStdHandle(i -10)p.r0'
        StrCpy $WalletLock $0
        System::Call 'kernel32::GetFinalPathNameByHandleW(p r0, w .r1, i ${NSIS_MAX_STRLEN}, i 8)i.r2'
        StrCmp $1 "\\?\${WALLET_LOCK}" 0 prepareFailed
        System::Call 'kernel32::CreateFileW(w "${WALLET_LOCK}", i 0x80000000, i 7, p 0, i 3, i 0, p 0)p.r0 ?e'
        Pop $1
        StrCmp $0 -1 0 prepareFailed
        StrCmp $1 32 install prepareFailed
    ${EndIf}
    # Shared by every running wallet, exclusive here through the final write.
    System::Call 'kernel32::CreateFileW(w "${WALLET_LOCK}", i 0x80000000, i 0, p 0, i 4, i 0x00200000, p 0)p.r0 ?e'
    Pop $1
    StrCpy $WalletLock $0
    StrCmp $WalletLock -1 0 install
    StrCmp $1 32 running
    prepareFailed:
        MessageBox MB_OK|MB_ICONEXCLAMATION "$(PrepareFailed)" /SD IDOK
        SetErrorLevel 73
        Quit
    install:
    SetOutPath $INSTDIR
    SetOverwrite on
    !insertmacro WriteReceipt incomplete
    File /r /x "update-version.txt" /x ".bitbox-update" /x ".bitbox-wallet.lock" "${BINDIR}\*"
    ${If} ${Errors}
        SetErrorLevel 1
        Abort "$(ReplaceFilesFailed)"
    ${EndIf}
    # A running broker stays mapped until setup exits. Its versioned name lets
    # setup install the next broker and reap inactive ones on later updates.
    Delete "$INSTDIR\bitbox-update-broker-*.exe"
    ClearErrors
    File /oname=bitbox-update-broker-${VERSION}.exe "${BROKERFILE}"
    ${If} ${Errors}
        SetErrorLevel 1
        Abort "$(InstallBrokerFailed)"
    ${EndIf}
    SetOutPath $INSTDIR\daemon
    SetOutPath $INSTDIR\doc
    #File /r /x Makefile* @abs_top_srcdir@/doc\*.*
    SetOutPath $INSTDIR
    ${If} $UpdateMode != 1
        CreateShortCut "$DESKTOP\$(^Name).lnk" "$INSTDIR\${APP_EXE}" "" "" 0
    ${EndIf}
SectionEnd

Section -post SEC0001
    SetOutPath $INSTDIR
    ClearErrors
    WriteUninstaller $INSTDIR\uninstall.exe
    WriteRegStr HKLM "${REGKEY}" Path $INSTDIR
    WriteRegStr HKLM "${UNINSTALL_KEY}" DisplayName "$(^Name)"
    WriteRegStr HKLM "${UNINSTALL_KEY}" DisplayVersion "${VERSION}"
    WriteRegStr HKLM "${UNINSTALL_KEY}" Publisher "${COMPANY}"
    WriteRegStr HKLM "${UNINSTALL_KEY}" URLInfoAbout "${URL}"
    WriteRegStr HKLM "${UNINSTALL_KEY}" DisplayIcon $INSTDIR\uninstall.exe
    WriteRegStr HKLM "${UNINSTALL_KEY}" UninstallString '"$INSTDIR\uninstall.exe"'
    WriteRegDWORD HKLM "${UNINSTALL_KEY}" NoModify 1
    WriteRegDWORD HKLM "${UNINSTALL_KEY}" NoRepair 1
    IfErrors postFailed
    # Older releases registered the uninstaller in the setup account's HKCU.
    ReadRegStr $0 HKCU "${UNINSTALL_KEY}" UninstallString
    StrCmp $0 "$INSTDIR\uninstall.exe" 0 +2
    DeleteRegKey HKCU "${UNINSTALL_KEY}"
    StrCmp $UpdateMode 1 done
    !insertmacro MUI_STARTMENU_WRITE_BEGIN Application
    CreateDirectory $SMPROGRAMS\$StartMenuGroup
    CreateShortcut "$SMPROGRAMS\$StartMenuGroup\$(^Name).lnk" "$INSTDIR\${APP_EXE}"
    CreateShortcut "$SMPROGRAMS\$StartMenuGroup\Uninstall $(^Name).lnk" $INSTDIR\uninstall.exe
    !insertmacro MUI_STARTMENU_WRITE_END

    # Links aopp: URI scheme.
    # It links it silently if no other app is registered, to not overwrite.
    # If another app is registered, we ask the user for permission.
    ReadRegStr $0 HKCU "SOFTWARE\Classes\aopp\shell\open\command" ""
    ${If} $0 != "${AOPP_EXE}"
        ${If} $0 == ""
            Goto true
        ${Endif}
        MessageBox MB_YESNO "Do you want to set the BitBoxApp as the default program to handle AOPP (Address Ownership Proof Protocol) links?" /SD IDNO IDYES true IDNO false
        true:
            WriteRegStr HKCU "SOFTWARE\Classes\aopp" "" "URL:aopp Protocol"
            WriteRegStr HKCU "SOFTWARE\Classes\aopp" "URL Protocol" ""
            WriteRegStr HKCU "SOFTWARE\Classes\aopp" "DefaultIcon" "$\"$INSTDIR\${APP_EXE},1$\""
            WriteRegStr HKCU "SOFTWARE\Classes\aopp\shell\open\command" "" "${AOPP_EXE}"
        false:
    ${EndIf}
    done:
    !insertmacro WriteReceipt "${APP_VERSION}"
    System::Call 'kernel32::CloseHandle(p $WalletLock)'
    Goto complete
    postFailed:
        SetErrorLevel 1
        Abort "$(ReplaceFilesFailed)"
    complete:
SectionEnd

# Uninstaller sections
Section -un.Main
    System::Call 'kernel32::CreateFileW(w "${WALLET_LOCK}", i 0x80000000, i 0, p 0, i 3, i 0x00200000, p 0)p.r0'
    StrCpy $WalletLock $0
    ${If} $WalletLock == -1
        MessageBox MB_OK|MB_ICONEXCLAMATION "$(PrepareFailed)" /SD IDOK
        SetErrorLevel 1
        Quit
    ${EndIf}
    ReadRegStr $0 HKLM "${REGKEY}" Path
    StrCmp $0 $INSTDIR 0 uninstallMismatch
    !insertmacro MUI_STARTMENU_GETFOLDER Application $StartMenuGroup
    !insertmacro WriteReceipt incomplete
    # The exclusive lock keeps both its file and the directory in place.
    SetOutPath "$TEMP"
    RMDir /r "$INSTDIR"
    System::Call 'kernel32::CloseHandle(p $WalletLock)'
    ClearErrors
    Delete "${WALLET_LOCK}"
    RMDir "$INSTDIR"
    IfErrors uninstallFailed
    Delete /REBOOTOK "$SMPROGRAMS\$StartMenuGroup\Uninstall $(^Name).lnk"
    Delete /REBOOTOK "$SMPROGRAMS\$StartMenuGroup\$(^Name).lnk"
    Delete /REBOOTOK "$DESKTOP\$(^Name).lnk"
    DeleteRegKey HKCU "${UNINSTALL_KEY}"
    DeleteRegValue HKCU "${REGKEY}" StartMenuGroup
    DeleteRegValue HKCU "${REGKEY}" Path
    DeleteRegValue HKCU "${REGKEY}\Components" Main
    DeleteRegKey /IfEmpty HKCU "${REGKEY}\Components"
    DeleteRegKey /IfEmpty HKCU "${REGKEY}"
    DeleteRegKey HKLM "${UNINSTALL_KEY}"
    DeleteRegKey HKLM "${REGKEY}"

    # Unlinks aopp: URI scheme
    # Delete only if the value points to the BitBoxApp, to not delete another app's registration.
    ReadRegStr $0 HKCU "SOFTWARE\Classes\aopp\shell\open\command" ""
    ${If} $0 == "${AOPP_EXE}"
        DeleteRegKey HKCU "SOFTWARE\Classes\aopp"
    ${EndIf}

    RmDir /REBOOTOK $SMPROGRAMS\$StartMenuGroup
    Goto uninstalled
    uninstallMismatch:
        MessageBox MB_OK|MB_ICONEXCLAMATION "$(UninstallPathMismatch)" /SD IDOK
        SetErrorLevel 1
        Quit
    uninstallFailed:
        SetErrorLevel 1
        Abort "$(UninstallFailed)"
    uninstalled:
SectionEnd

# Report failed silent updates to the supervising updater process.
Function .onInstFailed
    SetErrorLevel 1
FunctionEnd
