package domain

import "time"

// PublicState is the strictly bounded set of states exposed on /status.
type PublicState string

const (
	PublicOperational PublicState = "operational"
	PublicDegraded    PublicState = "degraded"
	PublicOutage      PublicState = "outage"
	PublicMaintenance PublicState = "maintenance"
	PublicUnknown     PublicState = "unknown"
)

// PublicSnapshot is the ONLY payload exposed by --role=public.
// Physically stripped of providers, keys, balances, raw errors, affected user counts, and internal IDs.
type PublicSnapshot struct {
	Version      int           `json:"version"`
	Revision     string        `json:"revision"`
	SiteTitle    string        `json:"site_title"`
	SiteSubtitle string        `json:"site_subtitle"`
	GeneratedAt  time.Time     `json:"generated_at"`
	ValidUntil   time.Time     `json:"valid_until"`
	Overall      PublicState   `json:"overall"`
	Models       []PublicModel `json:"models"`
	Banners      []PublicBanner `json:"banners,omitempty"`
}

// PublicModel represents one approved public catalog model on /status.
type PublicModel struct {
	Slug      string      `json:"slug"`
	Name      string      `json:"name"`
	Group     string      `json:"group,omitempty"`
	State     PublicState `json:"state"`
	Since     time.Time   `json:"since"`
	UpdatedAt time.Time   `json:"updated_at"`
	History   []TimeCell  `json:"history"` // 24h hourly or 30d daily sanitized cells
}

// TimeCell is one coarse uptime bar cell on /status (no raw counts or percentages leaked on low samples).
type TimeCell struct {
	Label string      `json:"label"`
	State PublicState `json:"state"`
}

// PublicBanner is an operator-authored public announcement or maintenance banner.
type PublicBanner struct {
	ID      string    `json:"id"`
	Title   string    `json:"title"`
	Message string    `json:"message"`
	Kind    string    `json:"kind"` // info | warning | maintenance
	StartsAt time.Time `json:"starts_at"`
	EndsAt   time.Time `json:"ends_at"`
}

// PublicModelCatalogEntry maps an internal model_ref to an approved public slug/name.
// Unlisted models NEVER appear automatically on /status.
type PublicModelCatalogEntry struct {
	Slug       string `json:"slug"`
	Name       string `json:"name"`
	Group      string `json:"group"`
	ModelRef   string `json:"model_ref"`
	Enabled    bool   `json:"enabled"`
	SortOrder  int    `json:"sort_order"`
}

// StatusOverride allows time-bounded manual status override (permanent forced green is rejected).
type StatusOverride struct {
	ID        string      `json:"id"`
	ModelSlug string      `json:"model_slug"`
	State     PublicState `json:"state"`
	Reason    string      `json:"reason"`
	ActorRef  string      `json:"actor_ref"`
	StartsAt  time.Time   `json:"starts_at"`
	EndsAt    time.Time   `json:"ends_at"`
}
