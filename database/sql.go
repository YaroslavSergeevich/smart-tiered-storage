package database

import "embed"

// Scripts включают SQL bootstrap в бинарник и не зависят от рабочего каталога.
//
//go:embed migrations/*.sql seeds/*.sql
var Scripts embed.FS
