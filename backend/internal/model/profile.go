package model

import "time"

type Profile struct {
	UserID       string    `json:"user_id"`
	Login        string    `json:"login"`
	DisplayName  *string   `json:"display_name"`
	Role         string    `json:"role"`
	RegisteredAt time.Time `json:"registered_at"`
}
