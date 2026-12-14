package agent

import (
	"fmt"
	"slices"
	"strings"

	"github.com/lmorg/ttyphoon/config"
	"github.com/lmorg/ttyphoon/types"
	"github.com/lmorg/ttyphoon/utils/envvars"
)

const (
	LLM_OPENAI    = "openai"
	LLM_ANTHROPIC = "anthropic"
	LLM_OLLAMA    = "ollama"
	LLM_COPILOT   = "copilot"
)

func init() {
	refreshServiceList()
}

func (agt *Agent) ServiceName() string {
	return agt.serviceName
}

func (agt *Agent) ModelName() string {
	return agt.modelName
}

func (agt *Agent) SummariseModelName() string {
	service := findService(agt.serviceName)
	if service == nil {
		return agt.modelName
	}
	return service.SummariseModel()
}

func (agt *Agent) ProviderName() string {
	service := findService(agt.serviceName)
	if service == nil || service.Provider == "" {
		return agt.serviceName
	}
	return service.Provider
}

func (agt *Agent) ServiceEnvironment() (*envvars.Environment, error) {
	return resolveServiceEnvironment(findService(agt.serviceName))
}

func (agt *Agent) ImageGenerationEnvironment() (*envvars.Environment, error) {
	service := findService(agt.serviceName)
	if service != nil && service.ImageGenService != "" {
		service = findService(service.ImageGenService)
	}
	return resolveServiceEnvironment(service)
}

func resolveServiceEnvironment(service *config.AIServiceT) (*envvars.Environment, error) {
	files := slices.Clone(config.Config.Ai.EnvFiles)
	var values map[string]string
	if service != nil {
		files = append(files, service.EnvFiles...)
		values = service.Env
	}
	return envvars.Resolve(files, values)
}

type ServiceModelIndexT struct {
	service string
	modelId int
}

func modelSelectionLabel(serviceName, modelName string) string {
	return fmt.Sprintf("%s: %s", serviceName, modelName)
}

func (agt *Agent) CurrentModelLabel() string {
	return modelSelectionLabel(agt.serviceName, agt.modelName)
}

// ListModelsInputVariable returns a pre-configured InputBox variable definition
// that can be used directly in InputBoxWT options.
func (agt *Agent) ListModelsInputVariable() types.InputBoxWTVariables {
	_, labels := agt.ListModels()

	return types.InputBoxWTVariables{
		Name:        "model",
		Label:       "Model",
		Description: "AI LLM model to use for query",
		Default:     agt.CurrentModelLabel(),
		Options:     labels,
		Type:        "list",
	}
}
func (agt *Agent) SetModelFromInputVariable(variables map[string]any) {
	if raw, ok := variables["model"]; ok {
		selectedModel := strings.TrimSpace(fmt.Sprint(raw))
		if selectedModel != "" {
			err := agt.SetServiceModelFromSelection(selectedModel)
			if err != nil {
				agt.Renderer().DisplayNotification(types.NOTIFY_ERROR, err.Error())
				return
			}
		}
	}
}

func (agt *Agent) ListModels() ([]ServiceModelIndexT, []string) {
	var (
		modelXRef []ServiceModelIndexT
		labels    []string
	)

	for _, service := range config.Config.Ai.Services() {
		for modelId, modelName := range service.Models {
			modelXRef = append(modelXRef, ServiceModelIndexT{
				service: service.Label,
				modelId: modelId,
			})
			labels = append(labels, modelSelectionLabel(service.Label, modelName))
		}
	}

	return modelXRef, labels
}

// SetServiceModelFromSelection sets the active service/model from a list label
// formatted as "<Service>: <Model>".
func (agt *Agent) SetServiceModelFromSelection(selection string) error {
	parts := strings.SplitN(strings.TrimSpace(selection), ":", 2)
	if len(parts) != 2 {
		return fmt.Errorf("invalid model selection format: %q", selection)
	}

	serviceName := strings.TrimSpace(parts[0])
	modelName := strings.TrimSpace(parts[1])
	if serviceName == "" || modelName == "" {
		return fmt.Errorf("invalid model selection format: %q", selection)
	}

	service := findService(serviceName)
	if service == nil {
		return fmt.Errorf("unknown model service: %q", serviceName)
	}

	if !slices.Contains(service.Models, modelName) {
		return fmt.Errorf("unknown model for service %q: %q", serviceName, modelName)
	}

	agt.serviceName = serviceName
	agt.modelName = modelName
	agt.Reload()

	return nil
}

func (agt *Agent) SwitchServiceModel(modelXRef []ServiceModelIndexT, i int) {
	service := findService(modelXRef[i].service)
	if service == nil || modelXRef[i].modelId >= len(service.Models) {
		return
	}
	agt.serviceName = modelXRef[i].service
	agt.modelName = service.Models[modelXRef[i].modelId]
	agt.Reload()
}

func (agt *Agent) SelectServiceModel(returnFn func()) {
	modelXRef, labels := agt.ListModels()

	selectFn := func(i int) {
		agt.SwitchServiceModel(modelXRef, i)
		if returnFn != nil {
			returnFn()
		}
	}

	agt.renderer.DisplayMenu("Select model to use", labels, nil, selectFn, nil)
}

func refreshServiceList() {
	/*go func() {
		ollama := ollamaModels()
		if len(ollama) > 0 {
			models[LLM_OLLAMA] = ollamaModels()
		}
	}()*/
}

// findService returns nil when the service isn't configured; callers fall back
// to the agent's own service/model names.
func findService(serviceName string) *config.AIServiceT {
	for _, service := range config.Config.Ai.Services() {
		if service.Label == serviceName {
			return service
		}
	}

	return nil
}
