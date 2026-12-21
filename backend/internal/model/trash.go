package model

import "time"

type TrashItem struct {
	ItemName
	Path      string    `json:"path"`
	DeletedAt time.Time `json:"deleted_at"`
}

type ItemName struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
	Name string `json:"name"`
}

type RestoreConflict struct {
	ItemName
	Path string `json:"path"`
}

type Restored struct {
	ID             string `json:"id"`
	RestoredToRoot bool   `json:"restored_to_root"`
}
