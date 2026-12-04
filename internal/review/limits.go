package review

// minCheckProcs is the fewest processors a review's checks are given, so that
// many concurrent reviews on a small host do not serialize every build.
const minCheckProcs = 2

// CheckMaxProcs shares cpus between the reviews that may run at once and
// returns the processor cap for one of them, at least two. A concurrency below
// one counts as one.
func CheckMaxProcs(cpus, concurrent int) int {
	return max(minCheckProcs, cpus/max(1, concurrent))
}
