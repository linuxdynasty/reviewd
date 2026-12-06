package config

import "fmt"

const (
	// WaitForChecksScopeAll waits for every non-ignored pending CI check run
	// on the PR head before reviewing.
	WaitForChecksScopeAll = "all"
	// WaitForChecksScopeProof waits only for non-ignored pending CI check runs
	// whose names match the pull request's computed proof requirements.
	WaitForChecksScopeProof = "proof"
)

func validateWaitForChecksScope(field, val string, allowEmpty bool) error {
	if val == "" && allowEmpty {
		return nil
	}
	switch val {
	case WaitForChecksScopeAll, WaitForChecksScopeProof:
		return nil
	default:
		return fmt.Errorf("%s = %q, must be %q or %q", field, val, WaitForChecksScopeAll, WaitForChecksScopeProof)
	}
}
