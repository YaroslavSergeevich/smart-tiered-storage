package storage

import (
	"context"
	"errors"
	"math/big"

	"github.com/jackc/pgx/v5"
)

type UsageQueryer interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}

type DiskUsage struct {
	ID                   string
	Name                 string
	Type                 string
	CapacityBytes        int64
	FillThresholdPercent int
	Enabled              bool
	UsedBytes            *big.Int
	ThresholdExceeded    bool
}

type UserUsage struct {
	FileCount  int64
	TotalBytes *big.Int
	UsedBytes  *big.Int
	ByStorage  map[string]*big.Int
	ByPriority map[string]*big.Int
}

const objectSize = "max(size_bytes) AS used_bytes"

const objectUsage = `SELECT storage_id, object_id, ` + objectSize + `,
	count(*) AS file_count, sum(size_bytes) AS total_bytes,
	max(CASE priority WHEN 'high' THEN 2 WHEN 'medium' THEN 1 ELSE 0 END) AS priority
	FROM files`

const groupObjects = " GROUP BY storage_id, object_id"

// UsedBytesByUserSQL возвращает занятый объём каждого владельца с файлами.
const UsedBytesByUserSQL = `SELECT creator_id, sum(used_bytes) AS used_bytes FROM (
	SELECT creator_id, ` + objectSize + ` FROM files GROUP BY creator_id, storage_id, object_id
) objects GROUP BY creator_id`

// ReadDiskUsage использует переданный снимок БД, в том числе текущую транзакцию под блокировкой A5.
func ReadDiskUsage(ctx context.Context, q UsageQueryer) ([]DiskUsage, error) {
	rows, err := q.Query(ctx, `WITH objects AS (`+objectUsage+groupObjects+`),
		usage AS (
			SELECT storage_id, sum(used_bytes) AS used_bytes FROM objects GROUP BY storage_id
		)
		SELECT s.storage_id::text, s.name, s.type, s.capacity_bytes, s.fill_threshold_percent,
			s.is_enabled, coalesce(u.used_bytes, 0)::text,
			100 * coalesce(u.used_bytes, 0) > s.fill_threshold_percent * s.capacity_bytes::numeric
		FROM storages s LEFT JOIN usage u USING (storage_id)
		ORDER BY s.type, s.storage_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make([]DiskUsage, 0, 2)
	for rows.Next() {
		var disk DiskUsage
		var used string
		if err := rows.Scan(&disk.ID, &disk.Name, &disk.Type, &disk.CapacityBytes, &disk.FillThresholdPercent,
			&disk.Enabled, &used, &disk.ThresholdExceeded); err != nil {
			return nil, err
		}
		disk.UsedBytes, err = parseByteCount(used)
		if err != nil {
			return nil, err
		}
		result = append(result, disk)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return result, nil
}

func ReadUserUsage(ctx context.Context, q UsageQueryer, ownerID string) (UserUsage, error) {
	rows, err := q.Query(ctx, `WITH objects AS (`+objectUsage+" WHERE creator_id = $1"+groupObjects+`)
		SELECT s.type, coalesce(o.priority, 0), coalesce(sum(o.file_count), 0)::bigint,
			coalesce(sum(o.total_bytes), 0)::text, coalesce(sum(o.used_bytes), 0)::text
		FROM storages s LEFT JOIN objects o USING (storage_id)
		GROUP BY s.type, coalesce(o.priority, 0)`, ownerID)
	if err != nil {
		return UserUsage{}, err
	}
	defer rows.Close()
	priorities := [...]string{"low", "medium", "high"}
	result := UserUsage{
		TotalBytes: new(big.Int),
		UsedBytes:  new(big.Int),
		ByStorage:  make(map[string]*big.Int),
		ByPriority: map[string]*big.Int{"low": new(big.Int), "medium": new(big.Int), "high": new(big.Int)},
	}
	for rows.Next() {
		var tier, total, used string
		var rank int
		var count int64
		if err := rows.Scan(&tier, &rank, &count, &total, &used); err != nil {
			return UserUsage{}, err
		}
		totalBytes, err := parseByteCount(total)
		if err != nil {
			return UserUsage{}, err
		}
		usedBytes, err := parseByteCount(used)
		if err != nil {
			return UserUsage{}, err
		}
		result.FileCount += count
		result.TotalBytes.Add(result.TotalBytes, totalBytes)
		result.UsedBytes.Add(result.UsedBytes, usedBytes)
		if result.ByStorage[tier] == nil {
			result.ByStorage[tier] = new(big.Int)
		}
		result.ByStorage[tier].Add(result.ByStorage[tier], usedBytes)
		priority := result.ByPriority[priorities[rank]]
		priority.Add(priority, usedBytes)
	}
	if err := rows.Err(); err != nil {
		return UserUsage{}, err
	}
	return result, nil
}

func (d DiskUsage) FreeBytes() *big.Int {
	free := big.NewInt(d.CapacityBytes)
	return free.Sub(free, d.UsedBytes)
}

func (d DiskUsage) FillPercent() *big.Rat {
	numerator := new(big.Int).Mul(d.UsedBytes, big.NewInt(100))
	return new(big.Rat).SetFrac(numerator, big.NewInt(d.CapacityBytes))
}

func (d DiskUsage) CanSetCapacity(capacity int64) bool {
	return capacity > 0 && d.UsedBytes.Cmp(big.NewInt(capacity)) <= 0
}

func parseByteCount(value string) (*big.Int, error) {
	bytes, ok := new(big.Int).SetString(value, 10)
	if !ok {
		return nil, errors.New("недопустимое значение объёма из БД")
	}
	return bytes, nil
}
