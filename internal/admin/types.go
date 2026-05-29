package admin

type CreateRequest struct {
	Key       string `json:"key"`
	Name      string `json:"name,omitempty"`
	UserID    string `json:"user_id,omitempty"`
	Status    int    `json:"status"`
	StartsAt  string `json:"starts_at,omitempty"`
	ExpiresAt string `json:"expires_at,omitempty"`
}

type UpdateRequest struct {
	Key       string  `json:"key"`
	Name      *string `json:"name,omitempty"`
	UserID    *string `json:"user_id,omitempty"`
	Status    *int    `json:"status,omitempty"`
	StartsAt  *string `json:"starts_at,omitempty"`
	ExpiresAt *string `json:"expires_at,omitempty"`
}

type DeleteRequest struct {
	Key string `json:"key"`
}

type GetRequest struct {
	Key string `json:"key"`
}

type ListRequest struct {
	Offset      int  `json:"offset"`
	Limit       int  `json:"limit"`
	ShowFullKey bool `json:"show_full_key,omitempty"`
}

type SyncRequest struct {
	Keys []SyncKeyItem `json:"keys"`
	Mode string        `json:"mode"`
}

type SyncKeyItem struct {
	Key       string `json:"key"`
	Name      string `json:"name,omitempty"`
	UserID    string `json:"user_id,omitempty"`
	Status    int    `json:"status"`
	StartsAt  string `json:"starts_at,omitempty"`
	ExpiresAt string `json:"expires_at,omitempty"`
}

type Response struct {
	Success bool       `json:"success"`
	Message string     `json:"message"`
	Data    any        `json:"data,omitempty"`
	Error   *ErrorBody `json:"error,omitempty"`
}

type ErrorBody struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

type ListResponse struct {
	Keys  []*APIKey `json:"keys"`
	Total int       `json:"total"`
}
