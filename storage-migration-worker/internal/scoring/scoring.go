package scoring

import (
	"cmp"
	"math/big"
	"slices"
	"time"

	"smart-tiered-storage/internal/settings"
)

type Object struct {
	ID    string
	Size  int64
	Score *big.Rat
}

// Score вычисляет дробные вклады точно, сохраняя равенство баллов и границу 0.5.
func Score(now time.Time, lastUsed *time.Time, priority string, size int64, cfg settings.Settings) *big.Rat {
	recency := new(big.Rat)
	if lastUsed != nil {
		age := max(0, now.Sub(*lastUsed))
		remaining := max(0, cfg.MigrationUsagePeriod-age)
		recency.SetFrac64(int64(remaining), int64(cfg.MigrationUsagePeriod))
	}
	rank := map[string]int64{"low": 0, "medium": 1, "high": 2}[priority]
	importance := big.NewRat(rank, 2)
	fraction := big.NewRat(min(size, cfg.MaxFileSizeBytes), cfg.MaxFileSizeBytes)
	recency.Mul(recency, cfg.MigrationWeightRecency)
	importance.Mul(importance, cfg.MigrationWeightPriority)
	fraction.Mul(fraction, cfg.MigrationWeightSize)
	return recency.Add(recency, importance).Sub(recency, fraction)
}

func Order(objects []Object, promote bool) {
	slices.SortFunc(objects, func(a, b Object) int {
		score := a.Score.Cmp(b.Score)
		size := cmp.Compare(b.Size, a.Size)
		if promote {
			score, size = -score, -size
		}
		if score != 0 {
			return score
		}
		if size != 0 {
			return size
		}
		return cmp.Compare(a.ID, b.ID)
	})
}
