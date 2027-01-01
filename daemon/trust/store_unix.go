//go:build !windows

package trust

// sealKey and unsealKey on Unix rely on 0700/0600 OS permissions for the key
// file (replaced by OS keychain integration where available).
func sealKey(raw []byte) ([]byte, error) {
	cp := make([]byte, len(raw))
	copy(cp, raw)
	return cp, nil
}

func unsealKey(sealed []byte) ([]byte, error) {
	cp := make([]byte, len(sealed))
	copy(cp, sealed)
	return cp, nil
}
