package storage

import (
	"errors"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestCheckWrite(t *testing.T) {
	disk := DiskUsage{CapacityBytes: 20, UsedBytes: big.NewInt(10), Enabled: true}
	for _, item := range []struct {
		size      int64
		available bool
		enabled   bool
		want      error
	}{
		{0, true, true, nil}, {10, true, true, nil}, {11, true, true, ErrNoSpace},
		{-1, true, true, ErrInvalidSize}, {1, false, true, ErrStorageUnavailable},
		{1, true, false, ErrStorageDisabled},
	} {
		disk.Enabled = item.enabled
		if err := disk.CheckWrite(item.size, item.available); !errors.Is(err, item.want) {
			t.Fatalf("размер %d, доступность %t, enabled %t: получено %v, ожидалось %v",
				item.size, item.available, item.enabled, err, item.want)
		}
	}
	disk.CapacityBytes = 10
	disk.Enabled = true
	if err := disk.CheckWrite(0, true); err != nil {
		t.Fatalf("пустой объект на заполненном диске: %v", err)
	}
}

func TestBucketProbeTimeout(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(2 * time.Second):
			w.WriteHeader(http.StatusOK)
		}
	}))
	defer server.Close()
	bucket, err := NewBucket(strings.TrimPrefix(server.URL, "http://"), "fixture", "fixture-key", "fixture-timeout")
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	if bucket.Available(t.Context(), 25*time.Millisecond) {
		t.Fatal("бакет ответил после истечения таймаута")
	}
	if time.Since(start) >= time.Second {
		t.Fatal("проверка не завершилась по собственному таймауту")
	}
}
