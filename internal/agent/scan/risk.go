package scan

import "math"

// Exposure is from where somebody can attack a target, in percent.
type Exposure int32

// The exposures.
const (
	FromInternet   Exposure = 100
	FromHome       Exposure = 80
	FromContainers Exposure = 50
)

// scores stand for those that CVSS does not have yet. As long as nobody has rated a new
// vulnerability at all, it is not harmless.
var scores = map[Severity]float64{Critical: 9.5, High: 8, Medium: 5.5, Low: 2.5, Unknown: 5.5}

// Risk says how urgent a finding is here. Its score counts in full if attacks are known
// already and everybody can reach the target, and less otherwise.
type Risk struct {
	// Score, Attack, and Reach are in percent.
	Score, Attack, Reach int32
}

// Total is from 0 to 100.
func (r Risk) Total() int32 { return (r.Score*r.Attack*r.Reach + 5000) / 10000 }

// Risk rates a finding in a target.
func (t Threat) Risk(finding Finding, exposure Exposure) Risk {
	score := finding.Score
	if score == 0 {
		score = scores[finding.Severity]
	}
	return Risk{Score: int32(math.Round(score * 10)), Attack: t.weight(), Reach: int32(exposure)}
}

// weight is how much a score counts. Most vulnerabilities are never exploited, and even one
// in a hundred is much more than usual.
func (t Threat) weight() int32 {
	switch {
	case t.Exploited:
		return 100
	case t.Likelihood >= 0.1:
		return 85
	case t.Likelihood >= 0.01:
		return 70
	}
	return 50
}
