// Package spec embeds the JSON Schemas of the Atlana format, so the CLI
// validates manifests against exactly the same file published in spec/.
package spec

import _ "embed"

// APIVersion is the current manifest version (ADR 0008).
const APIVersion = "atlana/v1"

// LegacyAPIVersion is still accepted, with a warning, for packs from before v1.
const LegacyAPIVersion = "atlana/v1alpha1"

// Supported says whether the CLI reads manifests with this apiVersion.
func Supported(v string) bool { return v == APIVersion || v == LegacyAPIVersion }

// PackSchema is the JSON Schema of atlana.yaml.
//
//go:embed schemas/atlana.schema.json
var PackSchema []byte

// MoonAPIVersion is the moon.yaml version atlana validates (atlana-moons).
const MoonAPIVersion = "moons/v1"

// MoonSchema is the JSON Schema of moon.yaml, the same file atlana-moons
// embeds; atlana-moons' CI compares its copy with this one.
//
//go:embed schemas/moon.schema.json
var MoonSchema []byte

// ConstellationsSchema is the JSON Schema of constellations.json, a
// catalogue of shared moons and packs (atlana-moons US-17, US-18).
//
//go:embed schemas/constellations.schema.json
var ConstellationsSchema []byte

// PendingSchema is the JSON Schema of .atlana.lock.pending, the local record
// of an interrupted change (ADR 0025).
//
//go:embed schemas/pending-v1.json
var PendingSchema []byte
