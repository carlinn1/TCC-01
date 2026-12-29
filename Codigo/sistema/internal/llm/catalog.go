package llm

import (
	"errors"
	"os"
	"strings"
	"time"
)

var (
	ErrUnknownModel       = errors.New("provedor ou modelo de IA inválido")
	ErrUnavailableModel   = errors.New("modelo indisponível neste provedor")
	ErrMissingProviderKey = errors.New("provedor de IA sem chave configurada")
)

type ModelOption struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	Unavailable bool   `json:"unavailable,omitempty"`
}

type ProviderOption struct {
	ID         string        `json:"id"`
	Label      string        `json:"label"`
	Configured bool          `json:"configured"`
	Models     []ModelOption `json:"models"`
}

type providerConfig struct {
	ProviderOption
	baseURL string
	key     string
}

// Catalog owns the allowed provider and model pairs and their server-side credentials.
type Catalog struct {
	providers []providerConfig
}

func NewCatalog() Catalog {
	return Catalog{providers: []providerConfig{
		{
			ProviderOption: ProviderOption{ID: "nvidia", Label: "NVIDIA Build", Models: []ModelOption{
				{ID: "nvidia/nemotron-3.5-super-vl-120b-a12b", Label: "Nemotron 3.5 Super VL 120B A12B"},
				{ID: "nvidia/nemotron-3-ultra-550b-a55b", Label: "Nemotron 3 Ultra 550B A55B"},
				{ID: "nvidia/nemotron-3.5-lightning-30b-a3b", Label: "Nemotron 3.5 Lightning 30B A3B"},
				{ID: "deepseek-ai/deepseek-v4.1-flash", Label: "DeepSeek V4.1 Flash · descontinuado", Unavailable: true},
				{ID: "qwen/qwen4-35b-a3b", Label: "Qwen4-35B-A3B"},
			}},
			baseURL: "https://integrate.api.nvidia.com",
			key:     providerKey("NVIDIA_API_KEY", "NVIDIA_BUILD_API"),
		},
		{
			ProviderOption: ProviderOption{ID: "groq", Label: "Groq", Models: []ModelOption{
				{ID: "openai/gpt-oss-120b", Label: "OpenAI GPT-OSS 120B"},
				{ID: "openai/gpt-oss-20b", Label: "OpenAI GPT-OSS 20B"},
			}},
			baseURL: "https://api.groq.com/openai",
			key:     providerKey("GROQ_API_KEY", "GROQ"),
		},
		{
			ProviderOption: ProviderOption{ID: "openrouter", Label: "OpenRouter", Models: []ModelOption{
				{ID: "nvidia/nemotron-3-ultra-550b-a55b:free", Label: "NVIDIA Nemotron 3 Ultra (free)"},
				{ID: "z-ai/glm-5.3:free", Label: "GLM 5.3 (free)"},
				{ID: "particle-ai/particle-1:free", Label: "Particle AI Particle-1 (free)"},
				{ID: "nvidia/nemotron-3.5-super-vl:free", Label: "NVIDIA Nemotron 3.5 Super VL (free)"},
				{ID: "nvidia/nemotron-3.5-lightning:free", Label: "NVIDIA Nemotron 3.5 Lightning (free)"},
				{ID: "google/gemma-4-26b-a4b-it:free", Label: "Google Gemma 4 26B A4B (free)"},
				{ID: "google/gemma-4-31b-it:free", Label: "Google Gemma 4 31B (free)"},
				{ID: "nvidia/nemotron-3-nano-omni-30b-a3b-reasoning:free", Label: "NVIDIA Nemotron 3 Nano Omni (free)"},
			}},
			baseURL: "https://openrouter.ai/api",
			key:     providerKey("OPENROUTER_API_KEY", "OPEN_ROUTER"),
		},
	}}
}

func providerKey(name, alias string) string {
	if key := strings.TrimSpace(os.Getenv(name)); key != "" {
		return key
	}
	return strings.TrimSpace(os.Getenv(alias))
}

func (c Catalog) Options() []ProviderOption {
	options := make([]ProviderOption, 0, len(c.providers))
	for _, provider := range c.providers {
		option := provider.ProviderOption
		option.Configured = provider.key != ""
		options = append(options, option)
	}
	return options
}

func (c Catalog) Client(providerID, modelID string) (Client, error) {
	for _, provider := range c.providers {
		if provider.ID == providerID {
			return provider.client(modelID)
		}
	}
	return nil, ErrUnknownModel
}

func (p providerConfig) client(modelID string) (Client, error) {
	for _, model := range p.Models {
		if model.ID != modelID {
			continue
		}
		if model.Unavailable {
			return nil, ErrUnavailableModel
		}
		if p.key == "" {
			return nil, ErrMissingProviderKey
		}
		return NewOpenAICompatClient(HTTPConfig{
			BaseURL: p.baseURL, APIKey: p.key, Model: model.ID,
			MaxTokens: 4096, Timeout: 90 * time.Second,
			DisableThinking: p.ID == "nvidia" && model.ID == "qwen/qwen4-35b-a3b",
		})
	}
	return nil, ErrUnknownModel
}
