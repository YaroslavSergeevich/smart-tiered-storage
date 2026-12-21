package storage

import (
	"context"
	"errors"
	"math/big"
	"time"
)

var (
	ErrInvalidSize        = errors.New("недопустимый размер объекта")
	ErrStorageDisabled    = errors.New("хранилище отключено")
	ErrStorageUnavailable = errors.New("хранилище недоступно")
	ErrNoSpace            = errors.New("недостаточно свободного места")
)

// Available проверяет существование бакета с отдельным таймаутом.
func (b Bucket) Available(ctx context.Context, timeout time.Duration) bool {
	if b.client == nil {
		return false
	}
	checkCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	exists, err := b.client.BucketExists(checkCtx, b.name)
	return err == nil && exists
}

// CheckWrite проверяет допуск записи нового объекта по текущему снимку. Вызывающий удерживает блокировку A5.
func (d DiskUsage) CheckWrite(size int64, available bool) error {
	switch {
	case size < 0:
		return ErrInvalidSize
	case !d.Enabled:
		return ErrStorageDisabled
	case !available:
		return ErrStorageUnavailable
	case d.FreeBytes().Cmp(big.NewInt(size)) < 0:
		return ErrNoSpace
	default:
		return nil
	}
}

// FitsThreshold проверяет прогнозируемое заполнение без округления и переполнения.
func (d DiskUsage) FitsThreshold(size int64) bool {
	used := new(big.Int).Add(d.UsedBytes, big.NewInt(size))
	used.Mul(used, big.NewInt(100))
	limit := new(big.Int).Mul(big.NewInt(d.CapacityBytes), big.NewInt(int64(d.FillThresholdPercent)))
	return used.Cmp(limit) <= 0
}
