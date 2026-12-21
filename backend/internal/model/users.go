package model

type Statistics struct {
	FileCount  int64             `json:"file_count"`
	TotalBytes string            `json:"total_bytes"`
	UsedBytes  string            `json:"used_bytes"`
	ByStorage  map[string]string `json:"by_storage"`
	ByPriority map[string]string `json:"by_priority"`
}

type User struct {
	Profile
	UsedBytes string `json:"used_bytes"`
}

type UserPage struct {
	Page[User]
	UsersTotal int64 `json:"users_total"`
}
