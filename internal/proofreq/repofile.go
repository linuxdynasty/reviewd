package proofreq

import (
	"bytes"
	"errors"
	"fmt"

	"github.com/pelletier/go-toml/v2"
)

// RepoFile is the repository's proof config, read only from the trusted
// default-branch base commit, never from the pull request.
const RepoFile = ".reviewd.toml"

// MaxRepoFileBytes caps RepoFile. A larger file is rejected, visibly, rather
// than read in part.
const MaxRepoFileBytes = 64 << 10

// repoFile is the schema of RepoFile. Unknown keys are an error.
type repoFile struct {
	ProofRules []Rule `toml:"proof_rules"`
}

// ParseRepoFile decodes and validates RepoFile's contents. An empty file holds
// no rules. Any error rejects the whole file.
func ParseRepoFile(data []byte) ([]Custom, error) {
	if len(data) > MaxRepoFileBytes {
		return nil, fmt.Errorf("%s is %d bytes, more than the %d allowed", RepoFile, len(data), MaxRepoFileBytes)
	}
	var f repoFile
	dec := toml.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&f); err != nil {
		var strict *toml.StrictMissingError
		if errors.As(err, &strict) {
			return nil, fmt.Errorf("%s: unknown key:\n%s", RepoFile, strict.String())
		}
		return nil, fmt.Errorf("%s: %w", RepoFile, err)
	}
	rules, err := Compile(f.ProofRules, SourceRepository)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", RepoFile, err)
	}
	return rules, nil
}
