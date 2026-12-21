package config

import (
	"strings"
	"testing"
	"time"
)

func TestLoad(t *testing.T) {
	env := map[string]string{
		"POSTGRES_DB": "test", "POSTGRES_USER": "test", "POSTGRES_PASSWORD": "fixture",
		"DB_HOST": "postgres", "DB_PORT": "5432",
		"SSD_ENDPOINT": "minio-ssd:9000", "SSD_ACCESS_KEY": "ssd",
		"SSD_SECRET_KEY": "fixture-secret", "SSD_BUCKET": "test.ssd", "SSD_CAPACITY_BYTES": "100",
		"HDD_ENDPOINT": "minio-hdd:9010", "HDD_ACCESS_KEY": "hdd",
		"HDD_SECRET_KEY": "fixture-secret", "HDD_BUCKET": "test.hdd", "HDD_CAPACITY_BYTES": "200",
		"JWT_SECRET":  strings.Repeat("a", 32),
		"ADMIN_LOGIN": "  test  ", "ADMIN_PASSWORD": "  пароль  ", "ADMIN_DISPLAY_NAME": " Тест ",
		"DB_CONNECT_TIMEOUT": "5s", "MINIO_CONNECT_TIMEOUT": "5s",
		"HTTP_READ_HEADER_TIMEOUT": "10s", "HTTP_READ_TIMEOUT": "30m", "HTTP_WRITE_TIMEOUT": "30m",
	}
	for key, value := range env {
		t.Setenv(key, value)
	}
	got, err := Load()
	if err != nil || got.AdminLogin != "test" || got.AdminDisplayName != "Тест" ||
		got.AdminPassword != env["ADMIN_PASSWORD"] || got.HDD.Capacity != 200 ||
		got.ReadHeaderTimeout != 10*time.Second {
		t.Fatalf("не удалось разобрать конфигурацию: %v", err)
	}
	t.Run("сохраняет пароль из пробелов", func(t *testing.T) {
		t.Setenv("ADMIN_PASSWORD", "    ")
		got, err := Load()
		if err != nil || got.AdminPassword != "    " {
			t.Fatal("ожидалось сохранение пароля без обрезки")
		}
	})

	for _, test := range []struct{ key, value string }{
		{"DB_PORT", "65536"},
		{"SSD_ENDPOINT", "http://minio-ssd:9000"},
		{"HDD_ENDPOINT", env["SSD_ENDPOINT"]},
		{"SSD_BUCKET", "Invalid!"},
		{"HDD_CAPACITY_BYTES", "0"},
		{"ADMIN_PASSWORD", "абв"},
		{"JWT_SECRET", "fixture-too-short"},
		{"JWT_SECRET", ""},
		{"MINIO_CONNECT_TIMEOUT", "2562047h"},
		{"HTTP_READ_TIMEOUT", "-1s"},
	} {
		t.Run(test.key, func(t *testing.T) {
			t.Setenv(test.key, test.value)
			_, err := Load()
			if err == nil || !strings.Contains(err.Error(), test.key) ||
				(test.value != "" && strings.Contains(err.Error(), test.value)) {
				t.Fatalf("ожидался безопасный отказ с именем параметра %s", test.key)
			}
		})
	}
}
