// SPDX-License-Identifier: Apache-2.0

package main

/*
#ifndef BACKEND_H
#define BACKEND_H
#include <string.h>
#include <stdint.h>
#include <stdlib.h>

// Workaround to be able to use `const char*` as a param type in the exported Go functions.
typedef const char cchar_t;

typedef void (*pushNotificationsCallback) (const char*);
static void pushNotify(pushNotificationsCallback f, const char* msg) {
    f(msg);
}

typedef void (*responseCallback) (int, const char*);
static void respond(responseCallback f, int queryID, const char* msg) {
    f(queryID, msg);
}

typedef void (*notifyUserCallback) (const char*);
static void notifyUser(notifyUserCallback f, const char* msg) {
    f(msg);
}

typedef char* (*getSaveFilenameCallback) (const char*);
static char* getSaveFilename(getSaveFilenameCallback f, const char* suggestedfilename) {
    return f(suggestedfilename);
}

typedef void (*shutdownCallback) (void);
static void requestShutdown(shutdownCallback f) {
    f();
}

// equivalent to C.free but suitable for releasing a memory malloc'ed
// in a non-posix portable environment, incompatible with cgo.
// this is especially important on windows where the standard C runtime
// memory management used by cgo and mingw is different from win32 API used
// when compiling C++ code with MSVC. hence, the memory allocated with malloc
// in C++ must always be freed by this function in Go instead of C.free.
typedef void (*cppHeapFree) (void* ptr);
static void customHeapFree(cppHeapFree f, void* ptr) {
	f(ptr);
}

#endif
*/
import "C"

import (
	"context"
	"flag"
	"os"
	"runtime"
	"strings"
	"unsafe"

	"github.com/BitBoxSwiss/bitbox-wallet-app/backend"
	"github.com/BitBoxSwiss/bitbox-wallet-app/backend/appupdate"
	"github.com/BitBoxSwiss/bitbox-wallet-app/backend/appupdate/install"
	"github.com/BitBoxSwiss/bitbox-wallet-app/backend/bridgecommon"
	btctypes "github.com/BitBoxSwiss/bitbox-wallet-app/backend/coins/btc/types"
	"github.com/BitBoxSwiss/bitbox-wallet-app/backend/devices/bitbox02/simulator"
	"github.com/BitBoxSwiss/bitbox-wallet-app/backend/devices/usb"
	"github.com/BitBoxSwiss/bitbox-wallet-app/backend/mobileserver"
	"github.com/BitBoxSwiss/bitbox-wallet-app/util/logging"
	"github.com/BitBoxSwiss/bitbox-wallet-app/util/system"
	"github.com/BitBoxSwiss/bitbox-wallet-app/util/useragent"
)

// nativeCommunication implements bridge.NativeCommunication.
type nativeCommunication struct {
	respond    func(queryID int, response string)
	pushNotify func(msg string)
}

// Respond implements bridge.NativeCommunication.
func (communication *nativeCommunication) Respond(queryID int, response string) {
	communication.respond(queryID, response)
}

// PushNotify implements bridge.NativeCommunication.
func (communication *nativeCommunication) PushNotify(msg string) {
	communication.pushNotify(msg)
}

//export lockRunningApp
func lockRunningApp() bool {
	if err := install.LockRunningApp(); err != nil {
		logging.Get().WithError(err).Error("Could not lock the running installation")
		install.ShowStartupError(err)
		return false
	}
	return true
}

//export backendCall
func backendCall(queryID C.int, s *C.cchar_t) {
	bridgecommon.BackendCall(int(queryID), C.GoString(s))
}

//export handleURI
func handleURI(uri *C.cchar_t) {
	bridgecommon.HandleURI(C.GoString(uri))
}

func matchDarkTheme(themeName string) bool {
	return strings.Contains(strings.ToLower(themeName), "dark")
}

//export setOnline
func setOnline(isReachable bool) {
	bridgecommon.SetOnline(isReachable)
}

func deviceInfos() []usb.DeviceInfo {
	testDeviceInfo := simulator.TestDeviceInfo()
	if testDeviceInfo != nil {
		return []usb.DeviceInfo{testDeviceInfo}
	}
	return usb.DeviceInfos()
}

//export serve
func serve(
	cppHeapFreeFn C.cppHeapFree,
	pushNotificationsFn C.pushNotificationsCallback,
	responseFn C.responseCallback,
	notifyUserFn C.notifyUserCallback,
	preferredDecimalSeparator *C.cchar_t,
	preferredGroupSeparator *C.cchar_t,
	preferredLocale *C.cchar_t,
	getSaveFilenameFn C.getSaveFilenameCallback,
	shutdownFn C.shutdownCallback,
) {
	log := logging.Get().WithGroup("server")
	log.WithField("args", os.Args).Info("Started Qt application")
	testnet := flag.Bool("testnet", false, "activate testnets")
	simulatorPort := flag.Int("simulatorPort", 15423, "port for the BitBox02 simulator")
	useSimulator := flag.Bool("simulator", false, "use the BitBox02 simulator. It implies --testnet.")

	if runtime.GOOS == "darwin" {
		// eat "-psn_xxxx" on Mac, which is passed when starting an app from Finder for the first time.
		// See also: https://stackoverflow.com/questions/10242115/os-x-strange-psn-command-line-parameter-when-launched-from-finder
		for _, arg := range os.Args[1:] {
			trimmed := strings.TrimLeft(arg, "-")
			if strings.HasPrefix(trimmed, "psn_") {
				flag.Bool(trimmed, false, "<ignored>")
			}
		}
	}

	gapLimitsReceive := flag.Uint("gapLimitReceive", 0, "gap limit for receive addresses. Do not use this unless you know what this means.")
	gapLimitsChange := flag.Uint("gapLimitChange", 0, "gap limit for change addresses. Do not use this unless you know what this means.")

	flag.Parse()

	var gapLimits *btctypes.GapLimits
	if *gapLimitsReceive != 0 || *gapLimitsChange != 0 {
		gapLimits = &btctypes.GapLimits{
			Receive: uint16(*gapLimitsReceive),
			Change:  uint16(*gapLimitsChange),
		}
	}

	if *useSimulator {
		simulator.Init(*simulatorPort)
	}

	// Capture C string early to avoid potential use when it's already popped
	// from the stack.
	nativeLocale := C.GoString(preferredLocale)

	decimalSeparator := C.GoString(preferredDecimalSeparator)
	groupSeparator := C.GoString(preferredGroupSeparator)

	var numberFormat *backend.NumberFormat

	if decimalSeparator != "" && groupSeparator != "" {
		numberFormat = &backend.NumberFormat{
			DecimalSeparator: decimalSeparator,
			GroupSeparator:   groupSeparator,
		}
	}

	appUpdate := func() *backend.AppUpdateConfig {
		if !install.Available() {
			return nil
		}
		// Relaunch with the same wallet settings. Positional URIs are one-shot requests.
		var restartArgs []string
		flag.Visit(func(f *flag.Flag) {
			switch f.Name {
			case "simulator", "simulatorPort", "gapLimitReceive", "gapLimitChange":
				restartArgs = append(restartArgs, "--"+f.Name+"="+f.Value.String())
			}
		})
		pkg := appupdate.PackageDMG
		if runtime.GOOS == "windows" {
			pkg = appupdate.PackageWindows
		}
		return &backend.AppUpdateConfig{
			Package: pkg,
			Install: func(ctx context.Context, download *appupdate.Download, messages appupdate.InstallMessages, testing bool) error {
				args := restartArgs
				if testing {
					args = append(args, "--testnet")
				}
				if err := install.Start(ctx, download.Path, download.Version, args, messages); err != nil {
					return err
				}
				C.requestShutdown(shutdownFn)
				return nil
			},
		}
	}

	bridgecommon.Serve(
		*testnet,
		*useSimulator,
		gapLimits,
		&nativeCommunication{
			respond: func(queryID int, response string) {
				cResponse := C.CString(response)
				defer C.free(unsafe.Pointer(cResponse))
				C.respond(responseFn, C.int(queryID), cResponse)
			},
			pushNotify: func(msg string) {
				cMsg := C.CString(msg)
				defer C.free(unsafe.Pointer(cMsg))
				C.pushNotify(pushNotificationsFn, cMsg)
			},
		},
		&bridgecommon.BackendEnvironment{
			AppUpdateFunc: appUpdate,
			NotifyUserFunc: func(text string) {
				cText := C.CString(text)
				defer C.free(unsafe.Pointer(cText))
				C.notifyUser(notifyUserFn, cText)
			},
			DeviceInfosFunc:     deviceInfos,
			SystemOpenFunc:      system.Open,
			UsingMobileDataFunc: func() bool { return false },
			NativeLocaleFunc:    func() string { return nativeLocale },
			NumberFormatFunc:    func() *backend.NumberFormat { return numberFormat },
			GetSaveFilenameFunc: func(suggestedFilename string) string {
				cSuggestedFilename := C.CString(suggestedFilename)
				defer C.free(unsafe.Pointer(cSuggestedFilename))
				cFilename := C.getSaveFilename(getSaveFilenameFn, cSuggestedFilename)
				if cFilename == nil {
					return ""
				}
				defer C.customHeapFree(cppHeapFreeFn, unsafe.Pointer(cFilename))
				filename := C.GoString(cFilename)
				return filename
			},
			SetDarkThemeFunc:      func(bool) {},
			DetectDarkThemeFunc:   detectDarkTheme,
			UserAgentPlatformFunc: useragent.PlatformFromRuntime,
			AuthFunc: func() {
				log.Info("Qt auth")
				authResult(mobileserver.AuthResultOk)
			},
			OnAuthSettingChangedFunc:         func(bool) {},
			CanEncryptLightningMnemonicFunc:  func() bool { return false },
			StoreLightningEncryptionKeyFunc:  func(string, string) error { return nil },
			LoadLightningEncryptionKeyFunc:   func(string) (string, error) { return "", nil },
			DeleteLightningEncryptionKeyFunc: func(string) error { return nil },
			BluetoothConnectFunc:             func(string) {},
		},
	)
}

//export systemOpen
func systemOpen(url *C.cchar_t) {
	goURL := C.GoString(url)
	if err := system.Open(goURL); err != nil {
		logging.Get().WithGroup("server").WithError(err).Errorf("systemOpen: error opening %v", goURL)
	}
}

//export goLog
func goLog(msg *C.cchar_t) {
	goMsg := C.GoString(msg)
	logging.Get().WithGroup("qt-frontend").Info(goMsg)
}

//export backendShutdown
func backendShutdown() {
	bridgecommon.Shutdown()
}

func authResult(result string) {
	mobileserver.AuthResult(result)
}

// Don't remove - needed for the C compilation.
func main() {
}
