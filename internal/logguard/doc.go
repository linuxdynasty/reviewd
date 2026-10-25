// Package logguard wraps a slog.Handler so that a record never reaches the log
// with a credential in it.
//
// reviewd logs text that the review engine controls: the paths it changed, the
// errors it caused, the findings it returned. The engine's shell can read the
// GitHub token file, so any of that text can hold the token. Guarding each call
// site one by one has failed repeatedly, because a site added later, or one that
// logs an error someone else built, is easy to miss. The handler is the one
// place every record passes through.
//
// A string, error or other value that holds a secret, in any form poster.LeaksText
// knows (raw, encoded, or as a fragment of eight characters or more), is replaced
// by a short note. The rest of the record is kept, so an operator still sees that
// something happened and what else was true.
package logguard
