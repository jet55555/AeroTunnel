package license

import "crypto/ed25519"

// defaultVendorPublicKey is the Ed25519 public key used to verify production
// AT2 license codes. The matching private key is kept offline by the vendor
// and is never committed to this repository.
const defaultVendorPublicKey = "uNXCneNuq35qDTgXZnm0mWsftYb0Ixk06qiWVLxkl3k"

// DefaultPublicKey returns the embedded vendor verification key.
// It returns nil if the embedded key is malformed (which must never happen in
// a production build).
func DefaultPublicKey() ed25519.PublicKey {
	pub, err := DecodePublicKey(defaultVendorPublicKey)
	if err != nil {
		return nil
	}
	return pub
}
