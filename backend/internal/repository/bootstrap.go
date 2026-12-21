package repository

import (
	"context"
	"errors"
	"fmt"
	"io/fs"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"smart-tiered-storage/backend/internal/auth"
	"smart-tiered-storage/backend/internal/config"
	"smart-tiered-storage/database"
)

func Bootstrap(ctx context.Context, pool *pgxpool.Pool, cfg config.Config, ensureBuckets func() error) error {
	stage := "начать транзакцию и получить блокировку"
	err := Write(ctx, pool, func(tx pgx.Tx) error {
		stage = "применить миграции"
		migrations, err := fs.Glob(database.Scripts, "migrations/*.sql")
		if err != nil {
			return err
		}
		for _, path := range migrations {
			sql, err := database.Scripts.ReadFile(path)
			if err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, string(sql), pgx.QueryExecModeSimpleProtocol); err != nil {
				return err
			}
		}
		stage = "проверить русскую ICU-сортировку"
		if _, err := tx.Exec(ctx, "SELECT 'Ё' COLLATE "+russianCollation); err != nil {
			return err
		}
		stage = "применить начальные данные"
		seed, err := database.Scripts.ReadFile("seeds/001_defaults.sql")
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, string(seed), cfg.SSD.Capacity, cfg.HDD.Capacity); err != nil {
			return err
		}
		stage = "инициализировать администратора"
		if err := ensureAdmin(ctx, tx, cfg); err != nil {
			return err
		}
		stage = "проверить объектные хранилища"
		if err := ensureBuckets(); err != nil {
			return err
		}
		stage = "зафиксировать транзакцию"
		return nil
	})
	if err != nil {
		if stage == "проверить объектные хранилища" {
			return err
		}
		return fmt.Errorf("не удалось %s", stage)
	}
	return nil
}

func ensureAdmin(ctx context.Context, tx pgx.Tx, cfg config.Config) error {
	var hasUsers, hasAdmin bool
	err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM users),
		EXISTS (SELECT 1 FROM users WHERE role = 'admin')`).Scan(&hasUsers, &hasAdmin)
	if err != nil {
		return err
	}
	if hasAdmin {
		return nil
	}
	if hasUsers {
		return errors.New("в существующей базе отсутствует администратор")
	}
	hash, err := auth.HashPassword(cfg.AdminPassword)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO users (user_id, login, password_hash, display_name, role)
		VALUES (gen_random_uuid(), $1, $2, $3, 'admin')`, cfg.AdminLogin, hash, cfg.AdminDisplayName)
	return err
}
