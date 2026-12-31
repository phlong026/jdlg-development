package agent

import (
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"strconv"
	"strings"
)

const (
	fullBatchPrefix    = "整套出图 "
	autoBatchKeyPrefix = "auto_batch_"
	autoBookletPrompt  = "继续编排方案册"
)

// A grant covers exactly the yet-to-be-delivered items in this quote. Offset
// advances only after the preceding run has attested every item in its slice.
type fullBatchApproval struct {
	Version   int64    `json:"version"`
	QuoteCode string   `json:"quote_code"`
	Unit      int64    `json:"unit"`
	MaxStones int64    `json:"max_stones"`
	Targets   []string `json:"targets"`
	Offset    int      `json:"offset"`
	Sections  int      `json:"sections"`
}

func parseFullBatch(prompt string) (string, int, int64) {
	raw, ok := strings.CutPrefix(prompt, fullBatchPrefix)
	if !ok {
		return "", 0, 0
	}
	parts := strings.Split(raw, " ")
	if len(parts) != 3 || len(parts[0]) != 32 || strings.Trim(parts[0], "0123456789abcdef") != "" {
		return "", 0, 0
	}
	n, err := strconv.Atoi(parts[1])
	if err != nil || n <= 0 || strconv.Itoa(n) != parts[1] {
		return "", 0, 0
	}
	total, err := strconv.ParseInt(parts[2], 10, 64)
	if err != nil || total < 0 || strconv.FormatInt(total, 10) != parts[2] {
		return "", 0, 0
	}
	return parts[0], n, total
}

// The revision is separate from the single-batch selector. The total is in
// whole stones and must survive a round trip through the Mini Program.
func (g designGoal) fullBatchOffer() (string, []string, int64) {
	return g.fullBatchOfferForRevision(g.batchToken())
}

// revision must be computed from this same snapshot, never from the request.
func (g designGoal) fullBatchOfferForRevision(revision string) (string, []string, int64) {
	if revision == "" || (g.PlanRevision > 0 && g.samplePending()) || g.Intent.Action != "generate" || g.Document != "" || len(g.Review) > 0 {
		return "", nil, 0
	}
	var targets []string
	seen := make(map[string]bool, len(g.Items))
	for _, t := range g.Items {
		if t.Question != "" || !t.matchesSource(g.Sources) || seen[t.ID] || t.Editing || (t.ArtifactID == "" && t.ExecutionID != "") {
			return "", nil, 0
		}
		seen[t.ID] = true
		if t.ArtifactID == "" {
			targets = append(targets, t.ID)
		}
	}
	if len(targets) == 0 || g.Quote.Unit > 9007199254740991/int64(len(targets)) {
		return "", nil, 0
	}
	sum := sha256.Sum256([]byte("full:" + revision))
	return hex.EncodeToString(sum[:16]), targets, g.Quote.Unit * int64(len(targets))
}

func (g *designGoal) approveFullBatch(prompt string, previous, run int64) error {
	token, n, total := parseFullBatch(prompt)
	expected, targets, maxStones := g.fullBatchOffer()
	if token == "" || token != expected || n != len(targets) || total != maxStones || previous != g.LastRun || run <= previous {
		return errDesignNotAllowed
	}
	g.FullBatch = &fullBatchApproval{Version: g.Version, QuoteCode: g.Quote.Code, Unit: g.Quote.Unit, MaxStones: total, Targets: targets}
	g.startFullBatch(run, 0, 0)
	return nil
}

func (g *designGoal) startFullBatch(run int64, offset, sections int) {
	f := g.FullBatch
	f.Offset, f.Sections = offset, sections
	g.LastRun, g.BatchRun, g.Quote.ApprovedRun = run, run, run
	g.BatchTargets = slices.Clone(f.Targets[offset:min(offset+3, len(f.Targets))])
	g.Attempts, g.OrderedBatch = 0, true
}

func (g *designGoal) validFullBatch(run int64) bool {
	f := g.FullBatch
	if f == nil || g.LastRun != run || g.BatchRun != run || g.Quote.ApprovedRun != run || !g.OrderedBatch ||
		g.Note != "" || g.SelectionPending || len(g.Review) > 0 || g.Version != f.Version || g.Quote.Code != f.QuoteCode || g.Quote.Unit != f.Unit ||
		len(f.Targets) == 0 || len(f.Targets) > len(g.Items) || f.Unit < 0 || f.Unit > 9007199254740991/int64(len(f.Targets)) || f.MaxStones != int64(len(f.Targets))*f.Unit ||
		f.Offset < 0 || f.Offset > len(f.Targets) || !slices.Equal(g.BatchTargets, f.Targets[f.Offset:min(f.Offset+3, len(f.Targets))]) {
		return false
	}
	// Prior items (including ones already delivered before this confirmation)
	// cannot disappear and later items cannot be claimed early.
	next := 0
	for _, t := range g.Items {
		if t.Editing || t.Question != "" {
			return false
		}
		if next == len(f.Targets) || t.ID != f.Targets[next] {
			if t.ArtifactID == "" {
				return false
			}
			continue
		}
		if next < f.Offset && t.ArtifactID == "" || next >= f.Offset+len(g.BatchTargets) && (t.ExecutionID != "" || t.ArtifactID != "") {
			return false
		}
		if next >= f.Offset && next < f.Offset+len(g.BatchTargets) && (t.ArtifactID != "" || t.ExecutionID != "") && (t.RunID != run || t.ClaimUnit != f.Unit) {
			return false
		}
		next++
	}
	return next == len(f.Targets)
}
