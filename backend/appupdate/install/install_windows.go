// SPDX-License-Identifier: Apache-2.0

package install

import (
	"crypto/sha256"
	"crypto/x509"
	"errors"
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"
)

func validateInstaller(path, version string) error {
	if err := verifyInstallerSignature(path); err != nil {
		return err
	}
	size, err := windows.GetFileVersionInfoSize(path, nil)
	if err != nil {
		return err
	}
	if size == 0 || size > 1024*1024 {
		return errors.New("installer version resource is missing or too large")
	}
	data := make([]byte, size)
	if err := windows.GetFileVersionInfo(path, 0, size, unsafe.Pointer(&data[0])); err != nil {
		return err
	}
	var value unsafe.Pointer
	var length uint32
	if err := windows.VerQueryValue(unsafe.Pointer(&data[0]), `\`, unsafe.Pointer(&value), &length); err != nil {
		return err
	}
	if uintptr(length) < unsafe.Sizeof(windows.VS_FIXEDFILEINFO{}) {
		return errors.New("invalid installer version information")
	}
	info := (*windows.VS_FIXEDFILEINFO)(value)
	ms, ls := info.ProductVersionMS, info.ProductVersionLS
	productVersion := fmt.Sprintf("%d.%d.%d.%d", ms>>16, uint16(ms), ls>>16, uint16(ls))
	if info.Signature != 0xfeef04bd || productVersion != version+".0" {
		return errors.New("installer version does not match the selected release")
	}
	if err := windows.VerQueryValue(unsafe.Pointer(&data[0]), `\VarFileInfo\Translation`, unsafe.Pointer(&value), &length); err != nil {
		return err
	}
	if length < 4 {
		return errors.New("installer product information is missing")
	}
	translation := unsafe.Slice((*uint16)(value), 2)
	product := fmt.Sprintf(`\StringFileInfo\%04x%04x\ProductName`, translation[0], translation[1])
	if err := windows.VerQueryValue(unsafe.Pointer(&data[0]), product, unsafe.Pointer(&value), &length); err != nil {
		return err
	}
	if length == 0 || length > 1024 || windows.UTF16ToString(unsafe.Slice((*uint16)(value), length)) != "BitBoxApp" {
		return errors.New("installer is not a BitBoxApp release")
	}
	return nil
}

// verifyInstallerSignature checks Authenticode and the project release key. See docs/BUILD.md for rotation.
func verifyInstallerSignature(path string) error {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	file := windows.WinTrustFileInfo{FilePath: name}
	file.Size = uint32(unsafe.Sizeof(file))
	data := windows.WinTrustData{
		UIChoice: windows.WTD_UI_NONE, UnionChoice: windows.WTD_CHOICE_FILE,
		FileOrCatalogOrBlobOrSgnrOrCert: unsafe.Pointer(&file),
		StateAction:                     windows.WTD_STATEACTION_VERIFY,
		// Authenticode validates the signature and its timestamp. Check the signer's
		// cached revocation status separately so an empty cache still works offline.
		ProvFlags: windows.WTD_CACHE_ONLY_URL_RETRIEVAL | windows.WTD_REVOCATION_CHECK_NONE,
	}
	data.Size = uint32(unsafe.Sizeof(data))
	defer func() {
		data.StateAction = windows.WTD_STATEACTION_CLOSE
		_ = windows.WinVerifyTrustEx(windows.HWND(windows.InvalidHandle), &windows.WINTRUST_ACTION_GENERIC_VERIFY_V2, &data)
	}()
	if err := windows.WinVerifyTrustEx(windows.HWND(windows.InvalidHandle), &windows.WINTRUST_ACTION_GENERIC_VERIFY_V2, &data); err != nil {
		return fmt.Errorf("verify installer signature: %w", err)
	}

	trust := windows.NewLazySystemDLL("wintrust.dll")
	provider, _, _ := trust.NewProc("WTHelperProvDataFromStateData").Call(uintptr(data.StateData))
	if provider == 0 {
		return errors.New("installer signature has no verified provider")
	}
	signer, _, _ := trust.NewProc("WTHelperGetProvSignerFromChain").Call(provider, 0, 0, 0)
	if signer == 0 {
		return errors.New("installer signature has no verified signer")
	}
	certificate, _, _ := trust.NewProc("WTHelperGetProvCertFromChain").Call(signer, 0)
	if certificate == 0 {
		return errors.New("installer signature has no verified certificate")
	}
	// Copy the documented CRYPT_PROVIDER_CERT prefix while Wintrust owns its memory.
	var verified struct {
		Size uint32
		Cert *windows.CertContext
	}
	if err := windows.ReadProcessMemory(windows.CurrentProcess(), certificate,
		(*byte)(unsafe.Pointer(&verified)), unsafe.Sizeof(verified), nil); err != nil {
		return fmt.Errorf("read verified signer certificate: %w", err)
	}
	if verified.Cert == nil {
		return errors.New("installer signer certificate is missing")
	}
	cert, err := x509.ParseCertificate(unsafe.Slice(verified.Cert.EncodedCert, verified.Cert.Length))
	if err != nil {
		return fmt.Errorf("read installer signer: %w", err)
	}
	// SHA-256 of the Authenticode signer's SubjectPublicKeyInfo from the signed v4.52.0 release.
	const releaseKey = "e2663b13f1395d0c9ec1e987f20d4e626f4716a78f652a6466f36a381843826f"
	if fmt.Sprintf("%x", sha256.Sum256(cert.RawSubjectPublicKeyInfo)) != releaseKey {
		return errors.New("installer is not signed with the BitBoxApp release key")
	}
	return checkCachedRevocation(verified.Cert)
}

// Inspect the aggregate status, since a chain can contain both a known revocation
// and a certificate for which the cache has no revocation data.
func checkCachedRevocation(cert *windows.CertContext) error {
	const (
		cacheOnlyURLRetrieval     = 0x00000004
		disableAuthRootAutoUpdate = 0x00000100
		checkChainExcludeRoot     = 0x40000000
		revocationCheckCacheOnly  = 0x80000000
	)
	para := windows.CertChainPara{}
	para.Size = uint32(unsafe.Sizeof(para))
	var chain *windows.CertChainContext
	if err := windows.CertGetCertificateChain(0, cert, nil, cert.Store, &para,
		cacheOnlyURLRetrieval|disableAuthRootAutoUpdate|checkChainExcludeRoot|revocationCheckCacheOnly, 0, &chain); err != nil {
		return err
	}
	defer windows.CertFreeCertificateChain(chain)
	if chain.TrustStatus.ErrorStatus&(windows.CERT_TRUST_IS_REVOKED|windows.CERT_TRUST_IS_EXPLICIT_DISTRUST) != 0 {
		return errors.New("Windows has revoked or distrusted the release signing certificate")
	}
	return nil
}
