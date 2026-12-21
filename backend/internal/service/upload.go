package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"smart-tiered-storage/backend/internal/model"
	"smart-tiered-storage/backend/internal/repository"
	"smart-tiered-storage/internal/actionlog"
	"smart-tiered-storage/internal/settings"
	"smart-tiered-storage/internal/storage"
)

var (
	ErrFileTooLarge     = errors.New("превышен допустимый размер файла")
	ErrHashMismatch     = errors.New("хеш потока не совпадает")
	ErrFileNameConflict = errors.New("файл с таким именем уже существует")
	uploadHash          = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

type Uploads struct {
	pool        *pgxpool.Pool
	buckets     map[string]storage.Bucket
	statTimeout time.Duration
}

func NewUploads(pool *pgxpool.Pool, ssd, hdd storage.Bucket, statTimeout time.Duration) *Uploads {
	return &Uploads{pool: pool, buckets: map[string]storage.Bucket{"SSD": ssd, "HDD": hdd}, statTimeout: statTimeout}
}

type UploadMetadata struct {
	Name, Hash, Storage, Priority string
	FolderID                      *string
	Size                          int64
}

type UploadedFile struct {
	Duplicate bool       `json:"duplicate"`
	File      model.File `json:"file"`
}

type UploadOptions struct {
	Duplicate  bool            `json:"duplicate"`
	Storages   []UploadStorage `json:"storages"`
	Priorities []string        `json:"priorities"`
}

type UploadStorage struct {
	Type      string `json:"type"`
	Enabled   bool   `json:"is_enabled"`
	Available bool   `json:"available"`
	FreeBytes string `json:"free_bytes"`
}

func (s *Uploads) Check(ctx context.Context, owner string, meta UploadMetadata) (any, error) {
	meta.Name = strings.TrimSpace(meta.Name)
	var result any
	err := repository.Write(ctx, s.pool, func(tx pgx.Tx) error {
		object, duplicate, err := checkUpload(ctx, tx, owner, meta)
		if err != nil {
			return err
		}
		if duplicate {
			if err := s.stat(ctx, object); err != nil {
				return err
			}
			result, err = saveUpload(ctx, tx, owner, meta, object, true)
			return err
		}
		disks, err := storage.ReadDiskUsage(ctx, tx)
		if err != nil {
			return err
		}
		options := UploadOptions{Priorities: []string{"low", "medium", "high"}, Storages: make([]UploadStorage, 0, len(disks))}
		for _, disk := range disks {
			options.Storages = append(options.Storages, UploadStorage{
				Type: disk.Type, Enabled: disk.Enabled, FreeBytes: disk.FreeBytes().String(),
				Available: s.buckets[disk.Type].Available(ctx, s.statTimeout),
			})
		}
		result = options
		return ctx.Err()
	})
	return result, uploadError(err)
}

func (s *Uploads) Upload(ctx context.Context, owner string, meta UploadMetadata, part io.Reader, finish func() error) (UploadedFile, error) {
	meta.Name = strings.TrimSpace(meta.Name)
	var result UploadedFile
	err := repository.Write(ctx, s.pool, func(tx pgx.Tx) error {
		object, duplicate, err := checkUpload(ctx, tx, owner, meta)
		if err != nil {
			return err
		}
		if !duplicate {
			disks, err := storage.ReadDiskUsage(ctx, tx)
			if err != nil {
				return err
			}
			disk, ok := uploadDisk(disks, meta.Storage)
			if !ok {
				return storage.ErrStorageUnavailable
			}
			if err := disk.CheckWrite(meta.Size, disk.Enabled && s.buckets[disk.Type].Available(ctx, s.statTimeout)); err != nil {
				return err
			}
			object = repository.FileObject{Storage: disk.Type, StorageID: disk.ID, Size: meta.Size, Priority: meta.Priority}
			for {
				object.ID = uuid.NewString()
				reserved, err := storage.HasCandidate(ctx, tx, object.StorageID, object.ID)
				if err != nil {
					return err
				}
				if !reserved {
					break
				}
			}
		}
		if err := s.receive(ctx, part, finish, meta.Hash, &object, duplicate); err != nil {
			return err
		}
		if duplicate {
			if err := s.stat(ctx, object); err != nil {
				return err
			}
		}
		result, err = saveUpload(ctx, tx, owner, meta, object, duplicate)
		if err != nil {
			return err
		}
		if !duplicate {
			disks, err := storage.ReadDiskUsage(ctx, tx)
			if err != nil {
				return err
			}
			if ssd, ok := uploadDisk(disks, "SSD"); ok && ssd.ThresholdExceeded {
				if err := repository.NotifyMigrationThreshold(ctx, tx); err != nil {
					return err
				}
			}
		}
		return ctx.Err()
	})
	return result, uploadError(err)
}

func checkUpload(ctx context.Context, tx pgx.Tx, owner string, meta UploadMetadata) (repository.FileObject, bool, error) {
	var empty repository.FileObject
	if !validFolderName(meta.Name) || meta.Size < 0 || !uploadHash.MatchString(meta.Hash) {
		return empty, false, ErrInvalidInput
	}
	cfg, err := settings.Load(ctx, tx)
	if err != nil {
		return empty, false, err
	}
	if meta.Size > cfg.MaxFileSizeBytes {
		return empty, false, ErrFileTooLarge
	}
	if _, err := repository.Ancestors(ctx, tx, owner, meta.FolderID); err != nil {
		return empty, false, folderError(err)
	}
	taken, err := repository.FileNameTaken(ctx, tx, owner, meta.FolderID, meta.Name)
	if err != nil {
		return empty, false, err
	}
	if taken {
		return empty, false, ErrFileNameConflict
	}
	object, err := repository.DuplicateObject(ctx, tx, owner, meta.Hash)
	if errors.Is(err, pgx.ErrNoRows) {
		return empty, false, nil
	}
	if err == nil && object.Size != meta.Size {
		return empty, false, ErrInvalidInput
	}
	return object, err == nil, err
}

func (s *Uploads) stat(ctx context.Context, object repository.FileObject) error {
	statCtx, cancel := context.WithTimeout(ctx, s.statTimeout)
	defer cancel()
	size, err := s.buckets[object.Storage].StatSize(statCtx, object.ID)
	if err != nil || size != object.Size {
		return storage.ErrStorageUnavailable
	}
	return nil
}

func uploadDisk(disks []storage.DiskUsage, tier string) (storage.DiskUsage, bool) {
	for _, disk := range disks {
		if disk.Type == tier {
			return disk, true
		}
	}
	return storage.DiskUsage{}, false
}

type uploadPart struct {
	io.Reader
	err error
}

func (p *uploadPart) Read(buf []byte) (int, error) {
	n, err := p.Reader.Read(buf)
	if err != nil {
		p.err = err
	}
	return n, err
}

func (s *Uploads) receive(ctx context.Context, part io.Reader, finish func() error, expectedHash string, object *repository.FileObject, duplicate bool) error {
	source := &uploadPart{Reader: part}
	limited := &io.LimitedReader{R: source, N: object.Size}
	digest := sha256.New()
	stream := io.TeeReader(limited, digest)
	if duplicate {
		if _, err := io.Copy(io.Discard, stream); err != nil {
			return ErrInvalidInput
		}
	} else {
		var prefix [512]byte
		head := prefix[:min(int64(len(prefix)), object.Size)]
		if _, err := io.ReadFull(stream, head); err != nil {
			return ErrInvalidInput
		}
		contentType := "application/octet-stream"
		if len(head) != 0 {
			contentType = http.DetectContentType(head)
		}
		object.Type = &contentType
		err := s.buckets[object.Storage].Put(ctx, object.ID, io.MultiReader(bytes.NewReader(head), stream), object.Size, contentType)
		if err != nil {
			if source.err != nil && limited.N != 0 {
				return ErrInvalidInput
			}
			return err
		}
	}
	var extra [1]byte
	if limited.N != 0 {
		return ErrInvalidInput
	}
	if _, err := io.ReadFull(part, extra[:]); err != io.EOF {
		return ErrInvalidInput
	}
	if err := finish(); err != nil {
		return err
	}
	if hex.EncodeToString(digest.Sum(nil)) != expectedHash {
		return ErrHashMismatch
	}
	return ctx.Err()
}

func saveUpload(ctx context.Context, tx pgx.Tx, owner string, meta UploadMetadata, object repository.FileObject, duplicate bool) (UploadedFile, error) {
	if err := ctx.Err(); err != nil {
		return UploadedFile{}, err
	}
	file, err := repository.CreateFile(ctx, tx, owner, meta.FolderID, meta.Name, meta.Hash, object)
	if err != nil {
		return UploadedFile{}, err
	}
	event := actionlog.Event{ActorType: "user", UserID: &owner, FileID: &file.ID, Details: map[string]any{
		"result": "success", "file_id": file.ID, "file_name": file.Name, "object_id": object.ID,
		"storage": file.Storage, "duplicate": duplicate,
	}}
	if duplicate {
		if err := storage.ForgetCandidate(ctx, tx, object.StorageID, object.ID); err != nil {
			return UploadedFile{}, err
		}
		event.Type = "file_duplicate_detected"
		if err := actionlog.Append(ctx, tx, event); err != nil {
			return UploadedFile{}, err
		}
	}
	event.Type = "file_uploaded"
	if err := actionlog.Append(ctx, tx, event); err != nil {
		return UploadedFile{}, err
	}
	return UploadedFile{Duplicate: duplicate, File: file}, ctx.Err()
}

func uploadError(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == "uq_files_active_name" {
		return ErrFileNameConflict
	}
	return err
}
