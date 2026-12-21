package settings

import (
	"fmt"
	"math"
	"math/big"
	"regexp"
	"strconv"
	"time"
)

type Entry struct {
	Key   string
	Value string
}

type Settings struct {
	MaxFileSizeBytes        int64
	TrashRetention          time.Duration
	OrphanObjectGrace       time.Duration
	CleanupInterval         time.Duration
	ActionLogRetention      time.Duration
	MigrationUsagePeriod    time.Duration
	MigrationInterval       time.Duration
	MigrationWeightRecency  *big.Rat
	MigrationWeightPriority *big.Rat
	MigrationWeightSize     *big.Rat
}

var (
	integerPattern = regexp.MustCompile(`^[0-9]+$`)
	weightPattern  = regexp.MustCompile(`^(0|1|[0-9]+\.[0-9]+)$`)
)

// Parse проверяет полный снимок настроек и возвращает его только при отсутствии ошибок.
func Parse(entries []Entry) (Settings, error) {
	values := make(map[string]string, len(entries))
	for _, entry := range entries {
		if _, exists := values[entry.Key]; exists {
			return Settings{}, fmt.Errorf("повтор настройки %q", entry.Key)
		}
		values[entry.Key] = entry.Value
	}

	var result Settings
	maxFileSize, err := readInteger(values, "max_file_size_bytes", math.MaxInt64, false)
	if err != nil {
		return Settings{}, err
	}
	result.MaxFileSizeBytes = maxFileSize

	const day = 24 * time.Hour
	durations := []struct {
		key       string
		unit      time.Duration
		allowZero bool
		target    *time.Duration
	}{
		{"trash_retention_days", day, false, &result.TrashRetention},
		{"orphan_object_grace_hours", time.Hour, false, &result.OrphanObjectGrace},
		{"cleanup_interval_days", day, false, &result.CleanupInterval},
		{"action_log_retention_days", day, true, &result.ActionLogRetention},
		{"migration_usage_period_days", day, false, &result.MigrationUsagePeriod},
		{"migration_interval_days", day, false, &result.MigrationInterval},
	}
	for _, field := range durations {
		count, err := readInteger(values, field.key, math.MaxInt64/int64(field.unit), field.allowZero)
		if err != nil {
			return Settings{}, err
		}
		*field.target = time.Duration(count) * field.unit
	}

	one := big.NewRat(1, 1)
	sum := new(big.Rat)
	weights := []struct {
		key    string
		target **big.Rat
	}{
		{"migration_weight_recency", &result.MigrationWeightRecency},
		{"migration_weight_priority", &result.MigrationWeightPriority},
		{"migration_weight_size", &result.MigrationWeightSize},
	}
	for _, field := range weights {
		raw, exists := values[field.key]
		if !exists {
			return Settings{}, fmt.Errorf("отсутствует настройка %q", field.key)
		}
		if !weightPattern.MatchString(raw) {
			return Settings{}, fmt.Errorf("недопустимый формат настройки %q", field.key)
		}
		weight, ok := new(big.Rat).SetString(raw)
		if !ok || weight.Cmp(one) > 0 {
			return Settings{}, fmt.Errorf("настройка %q должна быть в диапазоне от 0 до 1", field.key)
		}
		delete(values, field.key)
		*field.target = weight
		sum.Add(sum, weight)
	}
	for key := range values {
		return Settings{}, fmt.Errorf("неизвестная настройка %q", key)
	}
	if sum.Cmp(one) != 0 {
		return Settings{}, fmt.Errorf("сумма весов миграции должна быть равна 1")
	}
	return result, nil
}

func readInteger(values map[string]string, key string, limit int64, allowZero bool) (int64, error) {
	raw, exists := values[key]
	if !exists {
		return 0, fmt.Errorf("отсутствует настройка %q", key)
	}
	value, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || !integerPattern.MatchString(raw) || value > limit || (value == 0 && !allowZero) {
		return 0, fmt.Errorf("недопустимое целое значение настройки %q", key)
	}
	delete(values, key)
	return value, nil
}
