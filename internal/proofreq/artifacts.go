package proofreq

import (
	"slices"
	"sort"
)

// artifactKind is one kind of verification artifact a requirement can expect:
// what it is, and the lowercase words that suggest one is present in a CI
// check name or a pull request description.
type artifactKind struct {
	description string
	keywords    []string
}

// artifactKinds is the closed vocabulary for require_artifact. A kind outside
// it is a config error, so a typo cannot quietly expect nothing.
var artifactKinds = map[string]artifactKind{
	"screenshot": {
		description: "screenshots or a screen recording of the changed UI, before and after",
		keywords: []string{"screenshot", "screen shot", "screen recording", "screencast",
			"user-images.githubusercontent.com", "github.com/user-attachments/",
			".png", ".jpg", ".jpeg", ".gif", ".webm", ".mp4"},
	},
	"snapshot": {
		description: "committed snapshot or golden output that pins the changed shape",
		keywords:    []string{"snapshot", ".snap", "golden"},
	},
	"statechart": {
		description: "a statechart or state-machine model of the changed flow",
		keywords:    []string{"statechart", "state chart", "state machine", "statediagram", "state diagram", "xstate"},
	},
	"measurement": {
		description: "before and after measurements on the same input shape, with exact figures",
		keywords:    []string{"before/after", "before and after", "benchmark", "benchstat", "ns/op", "p95", "p99", "latency"},
	},
}

// ArtifactKinds returns the artifact kinds a rule may require, sorted.
func ArtifactKinds() []string {
	out := make([]string, 0, len(artifactKinds))
	for k := range artifactKinds {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// ArtifactKeywords returns the lowercase words that suggest an artifact of
// kind is present. It returns nil for an unknown kind.
func ArtifactKeywords(kind string) []string {
	return slices.Clone(artifactKinds[kind].keywords)
}

// ArtifactDescription says what an artifact of kind is, or "" for an unknown
// kind.
func ArtifactDescription(kind string) string {
	return artifactKinds[kind].description
}
