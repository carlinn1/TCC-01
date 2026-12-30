// Package aicontract defines pure DTO contracts shared between core-pm and ai-agent without coupling to internal/llm.
package aicontract

// ModelOption represents one selectable model entry for a provider.
type ModelOption struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	Unavailable bool   `json:"unavailable,omitempty"`
}

// ProviderOption represents one configured or unconfigured provider in the catalog.
type ProviderOption struct {
	ID         string        `json:"id"`
	Label      string        `json:"label"`
	Configured bool          `json:"configured"`
	Models     []ModelOption `json:"models"`
}

// ModelsCatalog mirrors GET /internal/v1/models and GET /api/v1/projects/{id}/ai/models.
type ModelsCatalog struct {
	DefaultLabel string           `json:"default_label"`
	Mode         string           `json:"mode"`
	Providers    []ProviderOption `json:"providers"`
}
