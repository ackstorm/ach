// SPDX-License-Identifier: Apache-2.0

// Package crd embeds the generated ACH CRDs (`make gen-manifests`), for code
// that admits ACH objects without an API server (`ach lite`).
package crd

import "embed"

// Bases holds bases/*.yaml.
//
//go:embed bases/*.yaml
var Bases embed.FS
