package imagetools

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/eino-contrib/jsonschema"
	"github.com/lmorg/ttyphoon/ai/agent/aitypes"
	"github.com/lmorg/ttyphoon/app"
	"github.com/lmorg/ttyphoon/types"
	"github.com/lmorg/ttyphoon/utils/envvars"
	"github.com/lmorg/ttyphoon/utils/filesystem"
	"github.com/lmorg/ttyphoon/utils/imageattachment"
)

type workspaceImageAgent struct {
	fakeAgent
	workspace *aitypes.WorkspaceContext
	calls     int
}

func (a *workspaceImageAgent) WorkspaceContext(context.Context) (*aitypes.WorkspaceContext, error) {
	a.calls++
	captured := *a.workspace
	return &captured, nil
}

func TestGenerateImageCapturesWorkspaceBeforeRequestAndRejectsRemote(t *testing.T) {
	first, second := t.TempDir(), t.TempDir()
	agt := &workspaceImageAgent{
		fakeAgent: fakeAgent{pwd: first, renderer: &imageTestRenderer{}, env: map[string]string{"OPENAI_API_KEY": "test-key"}},
		workspace: &aitypes.WorkspaceContext{ProjectRoot: first, Filesystem: filesystem.Local()},
	}
	requests := 0
	changed := make(chan struct{}, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		agt.pwd = second
		agt.workspace.ProjectRoot = second
		changed <- struct{}{}
		fmt.Fprintf(w, `{"data":[{"b64_json":%q}]}`, base64.StdEncoding.EncodeToString([]byte("image-data")))
	}))
	defer server.Close()
	agt.env["OPENAI_BASE_URL"] = server.URL
	tool := &GenerateImage{agent: agt}
	output, err := tool.generate(context.Background(), &generateImageInputT{Prompt: "test", File: "image.png"})
	if err != nil || strings.Contains(output, "ERROR") || agt.calls != 1 {
		t.Fatalf("generation output=%q, error=%v, workspace calls=%d", output, err, agt.calls)
	}
	<-changed
	if data, err := os.ReadFile(filepath.Join(first, "image.png")); err != nil || string(data) != "image-data" {
		t.Fatalf("captured output = %q, %v", data, err)
	}
	if _, err := os.Stat(filepath.Join(second, "image.png")); !os.IsNotExist(err) {
		t.Fatalf("generation switched workspace: %v", err)
	}
	agt.workspace.Remote = true
	if _, err := tool.generate(context.Background(), &generateImageInputT{Prompt: "test", File: "remote.png"}); err == nil {
		t.Fatal("unsafe remote generation accepted")
	}
	if requests != 1 {
		t.Fatal("remote generation reached the image provider")
	}
	if _, err := tool.resolveInputImagePath("image.png"); err == nil {
		t.Fatal("unsafe remote image input accepted")
	}
}

func TestGenerateImageAcceptsExactSavedInputboxAttachmentPath(t *testing.T) {
	t.Setenv("HOME", filepath.Join(t.TempDir(), "home with spaces"))
	var buffer bytes.Buffer
	if err := png.Encode(&buffer, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	stored, err := imageattachment.Store([]types.ImageAttachment{{
		MIMEType: "image/png", Base64: base64.StdEncoding.EncodeToString(buffer.Bytes()),
	}})
	if err != nil {
		t.Fatal(err)
	}
	tool := &GenerateImage{agent: &fakeAgent{pwd: t.TempDir()}}
	got, err := tool.resolveInputImagePath(stored[0].Path)
	if err != nil || got != stored[0].Path {
		t.Fatalf("pasted image required discovery or copying: path=%q, error=%v", got, err)
	}
	data, err := os.ReadFile(got)
	if err != nil || !bytes.Equal(data, buffer.Bytes()) {
		t.Fatalf("resolved attachment bytes changed: %v", err)
	}
}

type fakeAgent struct {
	pwd      string
	env      map[string]string
	envFiles []string
	renderer types.Renderer
}

func (a *fakeAgent) Renderer() types.Renderer { return a.renderer }
func (a *fakeAgent) ServiceName() string      { return "test" }
func (a *fakeAgent) GetMeta() *aitypes.Meta   { return &aitypes.Meta{Pwd: a.pwd} }
func (a *fakeAgent) ProjectRoot() string      { return a.pwd }
func (a *fakeAgent) RequestWritePermission(context.Context, string) error {
	return nil
}
func (a *fakeAgent) ServiceEnvironment() (*envvars.Environment, error) {
	return envvars.Resolve(a.envFiles, a.env)
}
func (a *fakeAgent) ImageGenerationEnvironment() (*envvars.Environment, error) {
	return envvars.Resolve(a.envFiles, a.env)
}

type imageTestRenderer struct{ types.Renderer }

func (*imageTestRenderer) DisplayNotification(types.NotificationType, string) {}

func TestGenerateImageUsesScopedEnvironment(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "host-key")
	t.Setenv("OPENAI_BASE_URL", "http://127.0.0.1:1")
	var pngData bytes.Buffer
	if err := png.Encode(&pngData, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	type imageRequest struct {
		authorization string
		path          string
		model         string
	}
	requests := make(chan imageRequest, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Model string `json:"model"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, "invalid request", http.StatusBadRequest)
			return
		}
		requests <- imageRequest{r.Header.Get("Authorization"), r.URL.Path, body.Model}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": []map[string]string{{"b64_json": base64.StdEncoding.EncodeToString(pngData.Bytes())}}})
	}))
	defer server.Close()
	dir := t.TempDir()
	path := filepath.Join(dir, "image.vars")
	content := "OPENAI_API_KEY=scoped-key\nOPENAI_BASE_URL=" + server.URL + "\nOPENAI_IMAGE_MODEL=scoped-image-model\n"
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	tool := &GenerateImage{agent: &fakeAgent{pwd: dir, envFiles: []string{path}, renderer: &imageTestRenderer{}}}
	result, err := tool.generate(context.Background(), &generateImageInputT{Prompt: "test", File: "test.png"})
	if err != nil || !strings.Contains(result, "image written") {
		t.Fatalf("image generation result = %q, error = %v", result, err)
	}
	request := <-requests
	if request.authorization != "Bearer scoped-key" || request.path != "/images/generations" || request.model != "scoped-image-model" {
		t.Fatal("image request did not use the scoped credentials, endpoint and model")
	}
	if got := os.Getenv("OPENAI_API_KEY"); got != "host-key" {
		t.Fatal("image generation changed the host environment")
	}
}

func TestGenerateImageReportsEnvironmentFileErrors(t *testing.T) {
	tool := &GenerateImage{agent: &fakeAgent{envFiles: []string{filepath.Join(t.TempDir(), "missing.vars")}}}
	_, err := tool.generate(context.Background(), &generateImageInputT{Prompt: "test"})
	if err == nil || !strings.Contains(err.Error(), "resolve image service environment") {
		t.Fatalf("error = %v, want environment file failure", err)
	}
}

func TestGenerateImageStructuredInputSchema(t *testing.T) {
	tool := &GenerateImage{}
	inputType := tool.InputType()
	if inputType != reflect.TypeOf(generateImageInputT{}) {
		t.Fatalf("InputType() = %v, want generateImageInputT", inputType)
	}
	schemaJSON, err := json.Marshal(jsonschema.ReflectFromType(inputType))
	if err != nil {
		t.Fatalf("marshal input schema: %v", err)
	}
	var document struct {
		Definitions map[string]struct {
			Properties map[string]json.RawMessage `json:"properties"`
			Required   []string                   `json:"required"`
		} `json:"$defs"`
	}
	if err := json.Unmarshal(schemaJSON, &document); err != nil {
		t.Fatalf("unmarshal input schema: %v", err)
	}
	schema, ok := document.Definitions["generateImageInputT"]
	if !ok {
		t.Fatalf("input schema missing generateImageInputT definition: %s", schemaJSON)
	}
	for _, field := range []string{"prompt", "file", "size", "quality", "inputImage"} {
		if _, ok := schema.Properties[field]; !ok {
			t.Errorf("input schema missing %q: %s", field, schemaJSON)
		}
	}
	if !reflect.DeepEqual(schema.Required, []string{"prompt"}) {
		t.Fatalf("required fields = %v, want [prompt]", schema.Required)
	}

	result, err := tool.CallStructured(context.Background(), &generateImageInputT{})
	if err != nil || result != "ERROR: 'prompt' is required" {
		t.Fatalf("CallStructured() = %q, %v; want prompt validation response", result, err)
	}
}

func TestImageEndpoint(t *testing.T) {
	tests := map[string]string{
		"":                              "https://api.openai.com/v1/images/generations",
		"https://openrouter.ai/api/v1":  "https://openrouter.ai/api/v1/images/generations",
		"https://openrouter.ai/api/v1/": "https://openrouter.ai/api/v1/images/generations",
		"  https://example.com/v1  ":    "https://example.com/v1/images/generations",
	}

	for input, want := range tests {
		if got := imageEndpoint(input, "generations"); got != want {
			t.Errorf("imageEndpoint(%q) = %q, want %q", input, got, want)
		}
	}

	if got := imageEndpoint("", "edits"); got != "https://api.openai.com/v1/images/edits" {
		t.Errorf("imageEndpoint(edits) = %q", got)
	}
}

func TestResolveOutputPath(t *testing.T) {
	pwd := t.TempDir()
	tool := &GenerateImage{agent: &fakeAgent{pwd: pwd}}

	t.Run("relative path", func(t *testing.T) {
		relative, absolute, err := tool.resolveOutputPath("images/out.png")
		if err != nil {
			t.Fatalf("resolveOutputPath() error = %v", err)
		}
		if relative != filepath.Join("images", "out.png") {
			t.Errorf("relative = %q", relative)
		}
		if absolute != filepath.Join(pwd, "images", "out.png") {
			t.Errorf("absolute = %q", absolute)
		}
	})

	t.Run("default filename", func(t *testing.T) {
		relative, absolute, err := tool.resolveOutputPath("")
		if err != nil {
			t.Fatalf("resolveOutputPath() error = %v", err)
		}
		if relative != absolute {
			t.Errorf("relative = %q, absolute = %q, want them equal", relative, absolute)
		}

		home, err := os.UserHomeDir()
		if err != nil {
			t.Fatalf("UserHomeDir() error = %v", err)
		}
		wantDir := filepath.Join(home, "Documents", app.DirName, ".images")
		if filepath.Dir(absolute) != wantDir {
			t.Errorf("directory = %q, want %q", filepath.Dir(absolute), wantDir)
		}

		base := filepath.Base(absolute)
		if !strings.HasPrefix(base, "generated-image-") || !strings.HasSuffix(base, ".png") {
			t.Errorf("filename = %q, want a timestamped png", base)
		}
	})

	t.Run("traversal is rejected", func(t *testing.T) {
		for _, name := range []string{"../escape.png", "images/../../escape.png", "/etc/passwd"} {
			if _, _, err := tool.resolveOutputPath(name); err == nil {
				t.Errorf("resolveOutputPath(%q) error = nil, want rejection", name)
			}
		}
	})

	t.Run("explicit path requires a project root", func(t *testing.T) {
		tool := &GenerateImage{agent: &fakeAgent{}}
		if _, _, err := tool.resolveOutputPath("/tmp/generated.png"); err == nil || !strings.Contains(err.Error(), "project root is unavailable") {
			t.Fatalf("resolveOutputPath() error = %v, want unavailable-root error", err)
		}
	})
}

func TestTruncate(t *testing.T) {
	if got := truncate("abcdef", 3); got != "abc…" {
		t.Errorf("truncate() = %q", got)
	}
	if got := truncate("abc", 10); got != "abc" {
		t.Errorf("truncate() = %q", got)
	}
}

func TestIsOpenRouterBaseURL(t *testing.T) {
	tests := map[string]bool{
		"":                             false,
		"https://api.openai.com/v1":    false,
		"https://openrouter.ai/api/v1": true,
		"https://OpenRouter.ai/api/v1": true,
	}
	for input, want := range tests {
		if got := isOpenRouterBaseURL(input); got != want {
			t.Errorf("isOpenRouterBaseURL(%q) = %v, want %v", input, got, want)
		}
	}
}

func TestEncodeImageDataURL(t *testing.T) {
	path := filepath.Join(t.TempDir(), "photo.png")
	pngHeader := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}
	if err := os.WriteFile(path, pngHeader, 0644); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}

	got, err := encodeImageDataURL(path)
	if err != nil {
		t.Fatalf("encodeImageDataURL() error = %v", err)
	}
	if !strings.HasPrefix(got, "data:image/png;base64,") {
		t.Errorf("encodeImageDataURL() = %q, want image/png data URL", got)
	}
}

func TestGenerateImageObservationRecordsOutputAndInputImage(t *testing.T) {
	observation := (&GenerateImage{}).Observation(
		`{"prompt":"make it brighter","inputImage":"before.png"}`,
		"INFO: image written to 'after.png' (123 bytes). Reference it in your reply as ![](after.png)\n",
		nil,
	)

	if observation.Tool != "generateImage" || observation.Status != "ok" {
		t.Fatalf("observation = %+v, want generateImage ok", observation)
	}
	if strings.Join(observation.Inputs, ",") != "before.png" {
		t.Fatalf("Inputs = %#v, want before.png", observation.Inputs)
	}
	if strings.Join(observation.Outputs, ",") != "after.png" {
		t.Fatalf("Outputs = %#v, want after.png", observation.Outputs)
	}
	if observation.Counts["images"] != 1 {
		t.Fatalf("images count = %d, want 1", observation.Counts["images"])
	}

	structured := (&GenerateImage{}).ObservationStructured(&generateImageInputT{
		Prompt:     "make it brighter",
		InputImage: "before.png",
	}, "INFO: image written to 'after.png' (123 bytes).", nil)
	if strings.Join(structured.Inputs, ",") != "before.png" || structured.Summary != "make it brighter" {
		t.Fatalf("structured observation = %+v, want typed prompt and input image", structured)
	}
}

func TestResolveInputImagePath(t *testing.T) {
	pwd := t.TempDir()
	tool := &GenerateImage{agent: &fakeAgent{pwd: pwd}}

	existing := filepath.Join(pwd, "photo.png")
	if err := os.WriteFile(existing, []byte("data"), 0644); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}

	t.Run("existing file within workspace", func(t *testing.T) {
		got, err := tool.resolveInputImagePath("photo.png")
		if err != nil {
			t.Fatalf("resolveInputImagePath() error = %v", err)
		}
		if got != existing {
			t.Errorf("resolveInputImagePath() = %q, want %q", got, existing)
		}
	})

	t.Run("missing file is rejected", func(t *testing.T) {
		if _, err := tool.resolveInputImagePath("missing.png"); err == nil {
			t.Error("resolveInputImagePath() error = nil, want rejection")
		}
	})

	t.Run("traversal outside workspace is rejected", func(t *testing.T) {
		if _, err := tool.resolveInputImagePath("../escape.png"); err == nil {
			t.Error("resolveInputImagePath() error = nil, want rejection")
		}
	})

	t.Run("images dir is allowed", func(t *testing.T) {
		dir, err := defaultImagesDir()
		if err != nil {
			t.Fatalf("defaultImagesDir() error = %v", err)
		}
		if err = os.MkdirAll(dir, 0755); err != nil {
			t.Fatalf("MkdirAll() error = %v", err)
		}
		generated := filepath.Join(dir, "generated-image-test.png")
		if err = os.WriteFile(generated, []byte("data"), 0644); err != nil {
			t.Fatalf("WriteFile() error = %v", err)
		}
		defer os.Remove(generated)

		got, err := tool.resolveInputImagePath(generated)
		if err != nil {
			t.Fatalf("resolveInputImagePath() error = %v", err)
		}
		if got != generated {
			t.Errorf("resolveInputImagePath() = %q, want %q", got, generated)
		}
	})
}
