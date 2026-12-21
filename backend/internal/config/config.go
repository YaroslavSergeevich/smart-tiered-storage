package config

import (
	"fmt"
	"math"
	"net"
	"os"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/minio/minio-go/v7/pkg/s3utils"
)

type Storage struct {
	Endpoint, AccessKey, SecretKey, Bucket string
	Capacity                               int64
}

type Config struct {
	DBHost, DBPort, DBName, DBUser, DBPassword                            string
	SSD, HDD                                                              Storage
	AdminLogin, AdminPassword, AdminDisplayName                           string
	JWTSecret                                                             string
	DBTimeout, MinIOTimeout, ReadHeaderTimeout, ReadTimeout, WriteTimeout time.Duration
}

func Load() (Config, error) {
	var c Config
	fields := []struct {
		name   string
		target *string
	}{
		{"DB_HOST", &c.DBHost}, {"DB_PORT", &c.DBPort},
		{"POSTGRES_DB", &c.DBName}, {"POSTGRES_USER", &c.DBUser}, {"POSTGRES_PASSWORD", &c.DBPassword},
		{"SSD_ENDPOINT", &c.SSD.Endpoint}, {"SSD_ACCESS_KEY", &c.SSD.AccessKey},
		{"SSD_SECRET_KEY", &c.SSD.SecretKey}, {"SSD_BUCKET", &c.SSD.Bucket},
		{"HDD_ENDPOINT", &c.HDD.Endpoint}, {"HDD_ACCESS_KEY", &c.HDD.AccessKey},
		{"HDD_SECRET_KEY", &c.HDD.SecretKey}, {"HDD_BUCKET", &c.HDD.Bucket},
		{"ADMIN_LOGIN", &c.AdminLogin},
		{"ADMIN_DISPLAY_NAME", &c.AdminDisplayName},
	}
	for _, field := range fields {
		value := os.Getenv(field.name)
		if strings.TrimSpace(value) == "" {
			return Config{}, invalid(field.name)
		}
		*field.target = value
	}
	c.JWTSecret = os.Getenv("JWT_SECRET")
	if len(c.JWTSecret) < 32 || strings.TrimSpace(c.JWTSecret) == "" {
		return Config{}, invalid("JWT_SECRET")
	}
	if !validHost(c.DBHost) {
		return Config{}, invalid("DB_HOST")
	}
	if !validPort(c.DBPort) {
		return Config{}, invalid("DB_PORT")
	}
	for _, item := range []struct {
		prefix  string
		storage *Storage
	}{{"SSD_", &c.SSD}, {"HDD_", &c.HDD}} {
		host, port, err := net.SplitHostPort(item.storage.Endpoint)
		if err != nil || !validHost(host) || !validPort(port) {
			return Config{}, invalid(item.prefix + "ENDPOINT")
		}
		if s3utils.CheckValidBucketNameStrict(item.storage.Bucket) != nil {
			return Config{}, invalid(item.prefix + "BUCKET")
		}
		name := item.prefix + "CAPACITY_BYTES"
		capacity, err := strconv.ParseInt(os.Getenv(name), 10, 64)
		if err != nil || capacity <= 0 {
			return Config{}, invalid(name)
		}
		item.storage.Capacity = capacity
	}
	if strings.EqualFold(c.SSD.Endpoint, c.HDD.Endpoint) {
		return Config{}, invalid("HDD_ENDPOINT")
	}
	c.AdminLogin = strings.TrimSpace(c.AdminLogin)
	c.AdminDisplayName = strings.TrimSpace(c.AdminDisplayName)
	if strings.ContainsFunc(c.AdminLogin, unicode.IsControl) {
		return Config{}, invalid("ADMIN_LOGIN")
	}
	if strings.ContainsFunc(c.AdminDisplayName, unicode.IsControl) {
		return Config{}, invalid("ADMIN_DISPLAY_NAME")
	}
	c.AdminPassword = os.Getenv("ADMIN_PASSWORD")
	if !utf8.ValidString(c.AdminPassword) || utf8.RuneCountInString(c.AdminPassword) < 4 {
		return Config{}, invalid("ADMIN_PASSWORD")
	}

	durations := []struct {
		name   string
		target *time.Duration
	}{
		{"DB_CONNECT_TIMEOUT", &c.DBTimeout}, {"MINIO_CONNECT_TIMEOUT", &c.MinIOTimeout},
		{"HTTP_READ_HEADER_TIMEOUT", &c.ReadHeaderTimeout}, {"HTTP_READ_TIMEOUT", &c.ReadTimeout},
		{"HTTP_WRITE_TIMEOUT", &c.WriteTimeout},
	}
	for _, field := range durations {
		value, err := time.ParseDuration(os.Getenv(field.name))
		if err != nil || value <= 0 {
			return Config{}, invalid(field.name)
		}
		*field.target = value
	}
	if c.MinIOTimeout > (math.MaxInt64-c.DBTimeout)/2 {
		return Config{}, invalid("DB_CONNECT_TIMEOUT или MINIO_CONNECT_TIMEOUT")
	}
	return c, nil
}

func invalid(name string) error {
	return fmt.Errorf("отсутствует или некорректен параметр %s", name)
}

func validHost(host string) bool {
	return host != "" && (net.ParseIP(host) != nil ||
		!strings.ContainsAny(host, ":/\\@?#%[]") && !strings.ContainsFunc(host, func(r rune) bool {
			return unicode.IsSpace(r) || unicode.IsControl(r)
		}))
}

func validPort(port string) bool {
	n, err := strconv.ParseUint(port, 10, 16)
	return err == nil && n != 0
}
