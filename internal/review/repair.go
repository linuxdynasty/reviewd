package review

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/linuxdynasty/reviewd/internal/engine"
	"github.com/linuxdynasty/reviewd/internal/findings"
	"github.com/linuxdynasty/reviewd/internal/packet"
	"github.com/linuxdynasty/reviewd/internal/poller"
	"github.com/linuxdynasty/reviewd/internal/poster"
	"github.com/linuxdynasty/reviewd/internal/proofreq"
)

const (
	// repairMaxTimeout caps one single-turn repair pass so a stalled repair
	// cannot consume the entire remaining review timeout.
	repairMaxTimeout = 2 * time.Minute

	// repairMinBudget is the minimum remaining review timeout budget required
	// before starting a single-turn repair pass.
	repairMinBudget = 5 * time.Second

	// maxRepairInputBytes is the largest prior engine output eligible for
	// single-turn repair. Larger outputs fall back to a full retry rather than
	// truncating JSON and risking silently dropped findings.
	maxRepairInputBytes = 64 << 10
)

// parseAndValidate parses raw engine output, prepends reviewd's own notes,
// validates findings and proof requirements against the checkout, and runs at
// most one bounded single-turn repair pass when a Repairer engine hits a JSON
// parse failure or non-blocking proof omission on a non-final attempt.
func (r *Reviewer) parseAndValidate(
	ctx, ectx context.Context,
	eng engine.Engine,
	job poller.Job,
	co Checkout,
	pk packet.Packet,
	notes []string,
	raw []byte,
) (findings.Report, findings.Checked, error) {
	pr := job.PR
	proofIDs := proofreq.IDs(pk.ProofRequirements)
	// Requirements CI already proved are not held against the review.
	owed, note := owedProof(proofIDs, pk.CIVerified)
	if note != "" {
		notes = append(slices.Clone(notes), note)
	}
	diffIdx := findings.ParseDiff(pk.Diff)

	repaired := false
	var repairReason string
	var repairDur time.Duration

	rep, nReports, parseErr := findings.ParseAll(raw)
	if parseErr != nil {
		repairedRaw, dur, ok, repairErr := r.tryRepair(ctx, ectx, eng, job, co, proofIDs, "parse_error", raw, parseErr, nil)
		if repairErr != nil {
			_ = r.logUnusableOutput(ctx, job.Repo, pr.Number, raw, parseErr)
			return findings.Report{}, findings.Checked{}, repairErr
		}
		if !ok {
			return findings.Report{}, findings.Checked{}, r.logUnusableOutput(ctx, job.Repo, pr.Number, raw, parseErr)
		}
		repaired = true
		repairReason = "parse_error"
		repairDur = dur
		rep, nReports, parseErr = findings.ParseAll(repairedRaw)
		if parseErr != nil {
			return findings.Report{}, findings.Checked{}, r.logUnusableOutput(ctx, job.Repo, pr.Number, repairedRaw, parseErr)
		}
	}
	if nReports > 1 {
		// The engine answered, finished a check, and sent a revised report. The
		// last one is its final answer.
		r.log().Info("the engine sent several reports; the last one is used", "repo", job.Repo, "pr", pr.Number, "reports", nReports)
	}
	// Preserve the selected final report before prepending reviewd's own notes
	// so proof repair sees only the final engine JSON and never reviewd notes.
	origRep := rep
	// reviewd's own notes go first: the posted list is capped, so an engine with
	// a long list of its own must not push them out of the review.
	rep.NotChecked = prependNotes(notes, rep.NotChecked)
	checked := findings.CheckWithProof(rep, diffIdx, co, owed)

	// Retry when the engine omitted a required proof row, the report has no
	// blocking findings (no P0/P1 and no rejected blocking findings), and
	// attempts remain. Reports with P0/P1 or rejected blocking findings post
	// immediately so real defects are never delayed; reports with only P2/P3 or
	// zero findings retry instead of posting a false verdict=blocking purely
	// from a formatting omission. Exhausted final attempts fall through to post
	// a blocking review naming the omitted proof rather than stranding the head
	// with zero posted reviews.
	if shouldRetryUnaccountedProof(checked, job.FinalAttempt) {
		if !repaired {
			repairInput, err := json.Marshal(origRep)
			if err != nil {
				r.log().Warn("could not marshal report for single-turn repair; falling back to retry",
					"repo", job.Repo, "pr", pr.Number, "sha", pr.HeadSHA, "error", err)
			} else {
				repairedRaw, dur, ok, repairErr := r.tryRepair(ctx, ectx, eng, job, co, proofIDs, "unaccounted_proof", repairInput, nil, checked.UnaccountedProof)
				if repairErr != nil {
					return findings.Report{}, findings.Checked{}, repairErr
				}
				if ok {
					candRep, candReports, candParseErr := findings.ParseAll(repairedRaw)
					if candParseErr != nil {
						return findings.Report{}, findings.Checked{}, r.logUnusableOutput(ctx, job.Repo, pr.Number, repairedRaw, candParseErr)
					}
					if candReports > 1 {
						r.log().Info("the engine sent several reports; the last one is used", "repo", job.Repo, "pr", pr.Number, "reports", candReports)
					}
					if !proofRepairPreservedOriginal(origRep, candRep) {
						r.log().Warn("single-turn proof repair altered findings or verdict; falling back to retry",
							"repo", job.Repo, "pr", pr.Number, "sha", pr.HeadSHA)
					} else {
						repaired = true
						repairReason = "unaccounted_proof"
						repairDur = dur
						rep = candRep
						rep.NotChecked = prependNotes(notes, rep.NotChecked)
						checked = findings.CheckWithProof(rep, diffIdx, co, owed)
					}
				}
			}
		}
		if shouldRetryUnaccountedProof(checked, job.FinalAttempt) {
			omitted := strings.Join(checked.UnaccountedProof, ", ")
			r.log().Warn("engine omitted required proof rows; not posting so poller retries",
				"repo", job.Repo, "pr", pr.Number, "sha", pr.HeadSHA, "unaccounted_proof", omitted)
			return findings.Report{}, findings.Checked{}, fmt.Errorf("engine omitted required proof row(s): %s", omitted)
		}
	}

	if repaired {
		r.log().Info("single-turn repair succeeded",
			"reason", repairReason, "duration", repairDur,
			"repo", job.Repo, "pr", pr.Number, "sha", pr.HeadSHA)
	}
	return rep, checked, nil
}

func shouldRetryUnaccountedProof(checked findings.Checked, finalAttempt bool) bool {
	if finalAttempt || len(checked.UnaccountedProof) == 0 {
		return false
	}
	counts := checked.Counts()
	return counts.P0+counts.P1 == 0 && checked.RejectedBlocking() == 0
}

// proofRepairPreservedOriginal reports whether a proof-omission repair kept the
// original verdict and exact findings unchanged so a single-turn repair pass
// cannot silently drop, alter, or invent findings.
func proofRepairPreservedOriginal(orig, repaired findings.Report) bool {
	return repaired.Verdict == orig.Verdict && slices.Equal(repaired.Findings, orig.Findings)
}

func prependNotes(notes, engineNotes []string) []string {
	if len(notes) == 0 {
		return engineNotes
	}
	out := make([]string, 0, len(notes)+len(engineNotes))
	out = append(out, notes...)
	out = append(out, engineNotes...)
	return out
}

func repairContext(parent context.Context) (context.Context, context.CancelFunc, bool) {
	if parent.Err() != nil {
		return nil, nil, false
	}
	budget := repairMaxTimeout
	if deadline, ok := parent.Deadline(); ok {
		remaining := time.Until(deadline)
		if remaining < repairMinBudget {
			return nil, nil, false
		}
		if remaining < budget {
			budget = remaining
		}
	}
	rctx, cancel := context.WithTimeout(parent, budget)
	return rctx, cancel, true
}

func (r *Reviewer) tryRepair(
	ctx, ectx context.Context,
	eng engine.Engine,
	job poller.Job,
	co Checkout,
	proofIDs []string,
	reason string,
	repairInput []byte,
	parseErr error,
	missingProof []string,
) ([]byte, time.Duration, bool, error) {
	if job.FinalAttempt {
		return nil, 0, false, nil
	}
	repEng, ok := eng.(engine.Repairer)
	if !ok {
		return nil, 0, false, nil
	}
	if len(bytes.TrimSpace(repairInput)) == 0 {
		return nil, 0, false, nil
	}
	pr := job.PR
	if len(repairInput) > maxRepairInputBytes {
		r.log().Warn("prior engine output exceeds repair input limit; falling back to full retry",
			"reason", reason, "repo", job.Repo, "pr", pr.Number, "sha", pr.HeadSHA, "bytes", len(repairInput))
		return nil, 0, false, nil
	}
	secrets := r.secrets(ctx, job.Repo)
	var leaks bool
	if parseErr != nil {
		leaks = poster.LeaksTexts([]string{string(repairInput), parseErr.Error()}, secrets)
	} else {
		leaks = poster.LeaksText(string(repairInput), secrets)
	}
	if leaks {
		r.log().Warn("skipping single-turn repair because engine output contained a credential",
			"reason", reason, "repo", job.Repo, "pr", pr.Number, "sha", pr.HeadSHA)
		return nil, 0, false, nil
	}
	rctx, cancel, ok := repairContext(ectx)
	if !ok {
		r.log().Warn("skipping single-turn repair; insufficient remaining timeout budget",
			"reason", reason, "repo", job.Repo, "pr", pr.Number, "sha", pr.HeadSHA)
		return nil, 0, false, nil
	}
	defer cancel()

	var promptText string
	if parseErr != nil {
		promptText = buildParseRepairPrompt(repairInput, parseErr, proofIDs)
	} else {
		promptText = buildProofRepairPrompt(repairInput, missingProof)
	}

	start := time.Now()
	out, err := repEng.Repair(rctx, engine.RepairRequest{
		Workspace: co.WorkspaceDir(),
		Model:     job.Model,
		ProofIDs:  proofIDs,
		Prompt:    promptText,
	})
	dur := time.Since(start)
	r.warnIfModified(ctx, co, job.Repo, pr.Number)
	if err != nil {
		logErr := err
		if poster.LeaksText(logErr.Error(), r.secrets(ctx, job.Repo)) {
			logErr = errors.New("engine repair failed; its message was withheld because it contained a credential")
		}
		if after, ok := engine.IsTransient(err); ok {
			r.log().Warn("single-turn repair hit transient engine error; backing off",
				"reason", reason, "repo", job.Repo, "pr", pr.Number, "sha", pr.HeadSHA, "retry_after", after, "error", logErr)
			return nil, 0, false, &engine.TransientError{RetryAfter: after, Msg: logErr.Error()}
		}
		r.log().Warn("single-turn repair failed; falling back to retry",
			"reason", reason, "repo", job.Repo, "pr", pr.Number, "sha", pr.HeadSHA, "error", logErr)
		return nil, 0, false, nil
	}
	return out, dur, true, nil
}

func buildParseRepairPrompt(raw []byte, parseErr error, proofIDs []string) string {
	var b strings.Builder
	b.WriteString("Your previous review output could not be parsed as a valid JSON report.\n\n")
	b.WriteString("Parse error:\n")
	b.WriteString(boundedText(parseErr.Error(), excerptBytes))
	b.WriteString("\n\n")
	b.WriteString("Repair instructions:\n")
	b.WriteString("- Do NOT re-run the review or execute shell commands.\n")
	b.WriteString("- Fix the JSON formatting error in your previous output below and return ONLY a single valid JSON object matching the report schema.\n")
	b.WriteString("- Do not include any surrounding prose, explanation, or Markdown code fences.\n")
	if len(proofIDs) > 0 {
		b.WriteString("- Include one `proof` row for every required proof id: ")
		b.WriteString(strings.Join(proofIDs, ", "))
		b.WriteString(". Never fabricate `satisfied` without evidence already observed; use `missing` or `not_applicable` with honest evidence when not verified.\n")
	}
	b.WriteString("\nPrevious output:\n")
	b.Write(raw)
	b.WriteString("\n")
	return b.String()
}

func buildProofRepairPrompt(raw []byte, missingIDs []string) string {
	var b strings.Builder
	b.WriteString("Your previous review report omitted required `proof` rows.\n\n")
	b.WriteString("Missing proof requirement ids:\n")
	for _, id := range missingIDs {
		b.WriteString("- ")
		b.WriteString(id)
		b.WriteString("\n")
	}
	b.WriteString("\nRepair instructions:\n")
	b.WriteString("- Do NOT re-run the review or execute shell commands.\n")
	b.WriteString("- Preserve your existing `verdict`, `proof_tier`, `summary`, `not_checked`, `findings`, and existing `proof` rows from your previous report below.\n")
	b.WriteString("- Add truthful `proof` rows for ONLY the missing requirement ids listed above (using the exact id in `requirement`).\n")
	b.WriteString("- Never fabricate `status: \"satisfied\"` without concrete evidence you already observed. If you did not verify a requirement, set `status` to `\"missing\"` (or `\"not_applicable\"` if it genuinely does not apply) with honest `evidence`.\n")
	b.WriteString("- Output ONLY a single valid JSON object matching the report schema, with no surrounding prose or Markdown code fences.\n")
	b.WriteString("\nPrevious report:\n")
	b.Write(raw)
	b.WriteString("\n")
	return b.String()
}
