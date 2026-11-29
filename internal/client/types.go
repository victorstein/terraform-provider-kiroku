package client

import "encoding/json"

type Project struct {
	ID          int64           `json:"id"`
	Slug        string          `json:"slug"`
	ShortPrefix string          `json:"shortPrefix"`
	Settings    json.RawMessage `json:"settings"`
	ArchivedAt  *string         `json:"archivedAt"`
}

type ProjectKey struct {
	PublicKey      string          `json:"publicKey"`
	Label          string          `json:"label"`
	Active         bool            `json:"active"`
	QuotaOverrides json.RawMessage `json:"quotaOverrides"`
	DSN            string          `json:"dsn"`
}

type Schedule struct {
	Type    string `json:"type,omitempty"`
	Crontab string `json:"crontab,omitempty"`
	Value   int64  `json:"value,omitempty"`
	Unit    string `json:"unit,omitempty"`
}

// Slug and Name are omitempty because PATCH refuses a slug and POST defaults the name to the slug.
type Monitor struct {
	Slug                 string   `json:"slug,omitempty"`
	Name                 string   `json:"name,omitempty"`
	Schedule             Schedule `json:"schedule"`
	Timezone             string   `json:"timezone,omitempty"`
	CheckinMarginMinutes int64    `json:"checkinMarginMinutes"`
	MaxRuntimeMinutes    int64    `json:"maxRuntimeMinutes"`
	FailureThreshold     int64    `json:"failureThreshold"`
	RecoveryThreshold    int64    `json:"recoveryThreshold"`
	Muted                bool     `json:"muted"`
}

// Key is omitempty because the PUT body refuses it; it travels in the path.
type AlertRule struct {
	Key             string          `json:"key,omitempty"`
	Kind            string          `json:"kind"`
	Enabled         bool            `json:"enabled"`
	Environment     *string         `json:"environment"`
	ThrottleMinutes int64           `json:"throttleMinutes"`
	Params          json.RawMessage `json:"params,omitempty"`
}

// Slug and Environment are omitempty because PATCH refuses both; JSONField is not, because null clears it.
type UptimeCheck struct {
	Slug              string  `json:"slug,omitempty"`
	Name              string  `json:"name,omitempty"`
	URL               string  `json:"url"`
	Method            string  `json:"method"`
	ExpectedStatus    int64   `json:"expectedStatus"`
	JSONField         *string `json:"jsonField"`
	TimeoutMs         int64   `json:"timeoutMs"`
	IntervalSeconds   int64   `json:"intervalSeconds"`
	FailureThreshold  int64   `json:"failureThreshold"`
	RecoveryThreshold int64   `json:"recoveryThreshold"`
	Muted             bool    `json:"muted"`
	Environment       string  `json:"environment,omitempty"`
}
