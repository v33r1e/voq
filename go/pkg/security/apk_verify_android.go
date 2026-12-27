//go:build android

package security

import "nostr_bbs/pkg/models"

// VerifySelfAPK verifies the running Android base.apk signing certificate from Go native code.
func VerifySelfAPK() error {
	if models.BuildChannel == "test" || ExpectedAPKSigSHA256 == "" {
		return nil
	}
	mapsData, err := readFileDirect("/proc/self/maps")
	if err != nil {
		return err
	}
	apkPath := FindBaseAPKInMaps(string(mapsData))
	if apkPath == "" {
		return ErrAPKSigningBlockNotFound
	}
	return VerifyAPKFile(apkPath, ExpectedAPKSigSHA256)
}
