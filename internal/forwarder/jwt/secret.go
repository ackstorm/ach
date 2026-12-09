// SPDX-License-Identifier: Apache-2.0

package jwt

// SecretName is the default name of the K8s Secret that holds the signing
// material. The operator mints it; every service reads it as files
// (LoadFromDir).
const SecretName = "ach-jwt-signing-keys" //nolint:gosec // G101 false positive: name of a k8s Secret, not a credential value

// Data-key layout per CONTEXT D-10: each key is one file in the mounted
// directory, holding the raw seed (32 bytes) or the raw kid (UTF-8).
const (
	// DataKeyCurrentKid is the kid for the slot Sign currently uses.
	DataKeyCurrentKid = "current.kid"
	// DataKeyCurrentSeed is the 32-byte Ed25519 seed for the current slot.
	DataKeyCurrentSeed = "current.seed"
	// DataKeyNextKid is the optional kid for the next-slot, published in
	// JWKS during a rotation overlap window but never used to sign.
	DataKeyNextKid = "next.kid"
	// DataKeyNextSeed is the optional 32-byte seed for the next slot.
	DataKeyNextSeed = "next.seed"
)
