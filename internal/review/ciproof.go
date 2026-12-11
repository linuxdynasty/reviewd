package review

import "strings"

// owedProof splits the required proof into what the review must still account
// for and, for the rest, the note that says CI settled it. The note goes in
// the posted review, so an accepted requirement is never silently dropped.
func owedProof(required []string, verified map[string][]string) (owed []string, note string) {
	var accepted []string
	for _, id := range required {
		if len(verified[id]) > 0 {
			accepted = append(accepted, id)
			continue
		}
		owed = append(owed, id)
	}
	if len(accepted) == 0 {
		return owed, ""
	}
	return owed, "These proofs were accepted from passing CI checks, matched by name, without reading their test output: " +
		strings.Join(accepted, ", ") + "."
}
