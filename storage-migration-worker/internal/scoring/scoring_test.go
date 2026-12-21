package scoring

import (
	"math/big"
	"slices"
	"testing"
	"time"

	"smart-tiered-storage/internal/settings"
)

func TestScore(t *testing.T) {
	now := time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC)
	recent, old, future := now.AddDate(0, 0, -15), now.AddDate(0, 0, -30), now.Add(time.Hour)
	cfg := settings.Settings{
		MaxFileSizeBytes: 100, MigrationUsagePeriod: 30 * 24 * time.Hour,
		MigrationWeightRecency: big.NewRat(5, 10), MigrationWeightPriority: big.NewRat(3, 10),
		MigrationWeightSize: big.NewRat(2, 10),
	}
	for _, tc := range []struct {
		name     string
		lastUsed *time.Time
		priority string
		size     int64
		want     string
	}{
		{"половина периода", &recent, "medium", 50, "3/10"},
		{"без скачиваний", nil, "medium", 50, "1/20"},
		{"граница периода", &old, "medium", 50, "1/20"},
		{"сверх максимального размера", nil, "low", 200, "-1/5"},
		{"дата в будущем", &future, "low", 0, "1/2"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := Score(now, tc.lastUsed, tc.priority, tc.size, cfg); got.RatString() != tc.want {
				t.Fatalf("балл %s, ожидался %s", got, tc.want)
			}
		})
	}
}

func TestOrder(t *testing.T) {
	high, low := big.NewRat(1, 2), big.NewRat(0, 1)
	objects := []Object{
		{ID: "b", Size: 20, Score: high},
		{ID: "a", Size: 20, Score: high},
		{ID: "c", Size: 10, Score: high},
		{ID: "d", Size: 5, Score: low},
	}
	for _, tc := range []struct {
		promote bool
		want    []string
	}{
		{false, []string{"d", "a", "b", "c"}},
		{true, []string{"c", "a", "b", "d"}},
	} {
		Order(objects, tc.promote)
		var got []string
		for _, object := range objects {
			got = append(got, object.ID)
		}
		if !slices.Equal(got, tc.want) {
			t.Fatalf("порядок %v, ожидался %v", got, tc.want)
		}
	}
}
