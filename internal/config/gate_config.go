package config

import (
	"fmt"
	"strings"
)

const (
	// ExternalPRTriggerComment requires a maintainer `/reviewd` comment for
	// every PR whose author does not match auto_review_authors.
	ExternalPRTriggerComment = "comment"
	// ExternalPRTriggerCIOrComment allows a gated external PR to proceed once
	// GitHub Actions workflow approval and at least one non-ignored CI check
	// run have completed, falling back to a `/reviewd` comment when no CI check
	// runs exist on the head commit.
	ExternalPRTriggerCIOrComment = "ci_or_comment"
)

// DefaultTriggerAuthors is the default list of comment authors allowed to
// trigger reviewd on a gated PR via `/reviewd`.
var DefaultTriggerAuthors = []string{"@owner", "@member", "@collaborator"}

func validateAuthorList(field string, list *[]string) error {
	if list == nil {
		return nil
	}
	for i, raw := range *list {
		v := strings.TrimSpace(raw)
		if v == "" || strings.ContainsAny(v, " \t\r\n/") {
			return fmt.Errorf("%s[%d] = %q, must be a GitHub login or @owner/@member/@collaborator", field, i, raw)
		}
		if strings.HasPrefix(v, "@") {
			switch strings.ToLower(v) {
			case "@owner", "@member", "@collaborator":
			default:
				return fmt.Errorf("%s[%d] = %q, unknown role token (want @owner, @member, or @collaborator)", field, i, raw)
			}
		}
	}
	return nil
}

func validateExternalPRTrigger(field, val string, allowEmpty bool) error {
	if val == "" && allowEmpty {
		return nil
	}
	switch val {
	case ExternalPRTriggerComment, ExternalPRTriggerCIOrComment:
		return nil
	default:
		return fmt.Errorf("%s = %q, must be %q or %q", field, val, ExternalPRTriggerComment, ExternalPRTriggerCIOrComment)
	}
}

func cloneStrings(in []string) []string {
	if in == nil {
		return nil
	}
	out := make([]string, len(in))
	for i, s := range in {
		out[i] = strings.TrimSpace(s)
	}
	return out
}
