package model

import "time"

const PageSize = 20

type Page[T any] struct {
	Items    []T   `json:"items"`
	Number   int64 `json:"page"`
	PageSize int   `json:"page_size"`
	Total    int64 `json:"total"`
}

type Folder struct {
	ID        string    `json:"folder_id"`
	ParentID  *string   `json:"parent_id"`
	Name      string    `json:"name"`
	CreatedAt time.Time `json:"created_at"`
}

type Breadcrumb struct {
	ID   string `json:"folder_id"`
	Name string `json:"name"`
}

type FolderItem struct {
	Kind string `json:"kind"`
	Breadcrumb
}

type FileItem struct {
	Kind      string    `json:"kind"`
	ID        string    `json:"file_id"`
	Name      string    `json:"name"`
	SizeBytes string    `json:"size_bytes"`
	FileType  *string   `json:"file_type"`
	CreatedAt time.Time `json:"created_at"`
	Priority  string    `json:"priority"`
	Storage   string    `json:"storage"`
}

type File struct {
	FileItem
	LastUsedAt *time.Time `json:"last_used_at"`
}

type FileMatch struct {
	FileItem
	Path string `json:"path"`
}

type FolderContents struct {
	Page[any]
	Breadcrumbs []Breadcrumb `json:"breadcrumbs"`
}

type FolderFilter struct {
	ByDate   bool
	FileType *string
	Storage  *string
	Priority *string
}
