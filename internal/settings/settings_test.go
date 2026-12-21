package settings

import (
	"math/big"
	"testing"
	"time"
)

func TestParse(t *testing.T) {
	valid := []Entry{
		{"max_file_size_bytes", "9223372036854775807"},
		{"trash_retention_days", "106751"},
		{"orphan_object_grace_hours", "2562047"},
		{"cleanup_interval_days", "1"},
		{"action_log_retention_days", "0"},
		{"migration_usage_period_days", "30"},
		{"migration_interval_days", "7"},
		{"migration_weight_recency", "0.1"},
		{"migration_weight_priority", "0.2"},
		{"migration_weight_size", "0.7"},
	}
	got, err := Parse(valid)
	if err != nil {
		t.Fatal(err)
	}
	if got.MaxFileSizeBytes != 9223372036854775807 ||
		got.TrashRetention != 106751*24*time.Hour ||
		got.OrphanObjectGrace != 2562047*time.Hour ||
		got.CleanupInterval != 24*time.Hour ||
		got.ActionLogRetention != 0 ||
		got.MigrationUsagePeriod != 30*24*time.Hour ||
		got.MigrationInterval != 7*24*time.Hour ||
		got.MigrationWeightRecency.Cmp(big.NewRat(1, 10)) != 0 ||
		got.MigrationWeightPriority.Cmp(big.NewRat(2, 10)) != 0 ||
		got.MigrationWeightSize.Cmp(big.NewRat(7, 10)) != 0 {
		t.Fatal("настройки разобраны неправильно")
	}
	boundary := append([]Entry(nil), valid...)
	boundary[7].Value, boundary[8].Value, boundary[9].Value = "1", "0", "0"
	if _, err := Parse(boundary); err != nil {
		t.Fatalf("целые веса 0 и 1 должны приниматься: %v", err)
	}

	for _, test := range []struct {
		name string
		key  string
		raw  string
	}{
		{"переполнение bigint", "max_file_size_bytes", "9223372036854775808"},
		{"нулевой размер", "max_file_size_bytes", "0"},
		{"переполнение суток", "trash_retention_days", "106752"},
		{"переполнение часов", "orphan_object_grace_hours", "2562048"},
		{"дробные сутки", "cleanup_interval_days", "0.5"},
		{"отрицательное", "action_log_retention_days", "-1"},
		{"недопустимый ноль", "migration_interval_days", "0"},
		{"нецелая сумма", "migration_weight_size", "0.6999999999999999"},
		{"дробь с чертой", "migration_weight_size", "7/10"},
		{"экспонента", "migration_weight_size", "7e-1"},
		{"выше единицы", "migration_weight_size", "1.1"},
		{"ниже нуля", "migration_weight_size", "-0.1"},
		{"не число", "migration_weight_size", "NaN"},
	} {
		t.Run(test.name, func(t *testing.T) {
			entries := append([]Entry(nil), valid...)
			for i := range entries {
				if entries[i].Key == test.key {
					entries[i].Value = test.raw
				}
			}
			if got, err := Parse(entries); err == nil || got.MaxFileSizeBytes != 0 {
				t.Fatal("ожидался отказ от всего набора")
			}
		})
	}

	for name, entries := range map[string][]Entry{
		"пропуск":     valid[1:],
		"повтор":      append(append([]Entry(nil), valid...), valid[0]),
		"лишний ключ": append(append([]Entry(nil), valid...), Entry{"other", "1"}),
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := Parse(entries); err == nil {
				t.Fatal("ожидался отказ от неполного набора или лишнего ключа")
			}
		})
	}
}
