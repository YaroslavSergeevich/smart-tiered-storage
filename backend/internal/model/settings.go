package model

type DiskConfig struct {
	Name                 string `json:"name"`
	CapacityBytes        string `json:"capacity_bytes"`
	FillThresholdPercent int    `json:"fill_threshold_percent"`
	Enabled              bool   `json:"is_enabled"`
}

type Disk struct {
	DiskConfig
	ID          string  `json:"storage_id"`
	Type        string  `json:"type"`
	Available   bool    `json:"available"`
	UsedBytes   string  `json:"used_bytes"`
	FreeBytes   string  `json:"free_bytes"`
	FillPercent float64 `json:"fill_percent"`
}

type DiskPatch struct {
	Name                 *string `json:"name"`
	CapacityBytes        *string `json:"capacity_bytes"`
	FillThresholdPercent *int    `json:"fill_threshold_percent"`
	Enabled              *bool   `json:"is_enabled"`
}
