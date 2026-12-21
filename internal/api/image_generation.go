package api

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/imagegen"
	"botsteam/internal/permissions"
	"botsteam/internal/piruntime"
)

func (s *Server) imageGenerationRoutes() {
	s.mux.HandleFunc("GET /api/image-generation", s.handleImageSettings)
	s.mux.HandleFunc("POST /api/image-generation", s.handleSaveImageSettings)
	s.mux.HandleFunc("POST /api/image-generation/models", s.handleImageModels)
	s.mux.HandleFunc("GET /api/tasks/{id}/images/{image}", s.handleGeneratedImage)
}

func (s *Server) handleImageSettings(w http.ResponseWriter, r *http.Request) {
	s.imageMu.Lock()
	defer s.imageMu.Unlock()
	config, err := imagegen.Load(s.agentDir())
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, imageSettings(config))
}

func (s *Server) handleSaveImageSettings(w http.ResponseWriter, r *http.Request) {
	var config imagegen.Config
	if decode(r, &config) != nil {
		writeError(w, 400, "invalid image settings")
		return
	}
	if err := config.Validate(); err != nil {
		writeError(w, 400, err.Error())
		return
	}
	s.imageMu.Lock()
	defer s.imageMu.Unlock()
	current, err := imagegen.Load(s.agentDir())
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	if current.Revision != config.Revision {
		writeError(w, 409, "image settings changed elsewhere; reload before saving")
		return
	}
	if config.Enabled() {
		if _, err = s.imageProvider(config); err != nil {
			writeError(w, 400, err.Error())
			return
		}
	}
	config.Revision++
	if err = imagegen.Save(s.agentDir(), config); err != nil {
		writeError(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, imageSettings(config))
}

func (s *Server) imageProvider(config imagegen.Config) (imagegen.Provider, error) {
	models, err := piruntime.ReadModelsFile(s.agentDir())
	if err != nil {
		return imagegen.Provider{}, errors.New("could not read saved image provider")
	}
	provider, exists := models.Providers[config.ProviderID]
	if !exists {
		return imagegen.Provider{}, errors.New("image provider no longer exists; select a saved provider in Settings > Image generation")
	}
	return imagegen.Resolve(provider)
}

type imageRequest struct {
	Prompt          string   `json:"prompt"`
	ReferenceImages []string `json:"reference_images"`
	OutputPath      string   `json:"output_path"`
}

func (s *Server) serveGenerateImages(ctx context.Context, w http.ResponseWriter, r *http.Request, run permissions.Run, callID string, raw json.RawMessage) {
	var args imageRequest
	if json.Unmarshal(raw, &args) != nil || strings.TrimSpace(args.Prompt) == "" || len(args.Prompt) > 32000 || len(args.ReferenceImages) > 4 || len(args.OutputPath) > 4096 || callID == "" {
		writeError(w, 400, "image prompt required (<=32000 bytes); at most four references and a valid call ID")
		return
	}
	s.imageMu.Lock()
	config, err := imagegen.Load(s.agentDir())
	s.imageMu.Unlock()
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	if !config.Enabled() {
		writeError(w, 409, "set the default image model in Settings > Image generation, then continue this task")
		return
	}
	provider, err := s.imageProvider(config)
	if err != nil {
		writeError(w, 409, err.Error())
		return
	}
	task, err := s.store.GetTask(ctx, run.TaskID)
	if err != nil || task == nil || task.ProjectID != run.ProjectID {
		writeError(w, 403, "image task scope is no longer available")
		return
	}
	var references []imagegen.Image
	total := 0
	for _, name := range args.ReferenceImages {
		ref, err := s.imageReference(ctx, r, run, task, name)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		total += len(ref.Data)
		if total > imagegen.MaxImageBytes {
			writeError(w, 400, "reference images together must be <=20 MiB")
			return
		}
		references = append(references, ref)
	}
	// Preparing an optional project save requires its own file capability and grant.
	// Do it BEFORE sending a possibly billed generation request.
	if args.OutputPath != "" {
		if _, err = s.projectRoot(r, run.ProjectID); err != nil {
			writeError(w, 400, "select a local project directory to save an output_path; omit it to generate in chat")
			return
		}
		if !run.AllowsTool("write") || s.allowedFile(run.Root, args.OutputPath) != nil || imagegen.Extension(imageMIMEForPath(args.OutputPath)) == "" {
			writeError(w, 403, "output_path must be a new allowed project-relative PNG/JPEG/WebP file and file tools must be enabled")
			return
		}
		if err = checkNewImagePath(run.Root, args.OutputPath); err != nil {
			writeError(w, 409, err.Error())
			return
		}
		if err = s.services.Permissions.BeginFile(ctx, run, callID, filepath.Join(run.Root, args.OutputPath)); err != nil {
			writeError(w, 403, err.Error())
			return
		}
		saved := false
		defer func() {
			if saved {
				s.services.Permissions.Release(run, callID)
			} else {
				s.services.Permissions.ReleaseFailed(run, callID)
			}
		}()
		if err = s.services.Permissions.Ask(ctx, run, "file_write", filepath.Join(run.Root, args.OutputPath), "Save a newly generated image to the project without overwriting an existing file."); err != nil {
			writeError(w, 403, err.Error())
			return
		}
		image, generationErr := imagegen.Generate(ctx, provider, config, args.Prompt, references)
		if generationErr != nil {
			writeError(w, 502, generationErr.Error())
			return
		}
		saved = s.publishGeneratedImage(ctx, w, run, config, image, args.OutputPath)
		return
	}
	image, err := imagegen.Generate(ctx, provider, config, args.Prompt, references)
	if err != nil {
		writeError(w, 502, err.Error())
		return
	}
	s.publishGeneratedImage(ctx, w, run, config, image, "")
}

func (s *Server) imageReference(ctx context.Context, r *http.Request, run permissions.Run, task *core.Task, name string) (imagegen.Image, error) {
	if len(name) > 4096 {
		return imagegen.Image{}, errors.New("invalid reference image")
	}
	if strings.HasPrefix(name, "image:") {
		meta, data, err := s.readGeneratedImage(ctx, run.ProjectID, strings.TrimPrefix(name, "image:"))
		if err != nil {
			return imagegen.Image{}, err
		}
		source, err := s.store.GetTask(ctx, meta.TaskID)
		if err != nil || source == nil || source.ProjectID != task.ProjectID {
			return imagegen.Image{}, errors.New("reference image is not available in this conversation")
		}
		sameBotChat := source.AssignedEmployeeID == run.EmployeeID && source.ConversationID == task.ConversationID && source.Channel == task.Channel
		sameTeam := source.ParentID == task.ID || task.ParentID != "" && (source.ID == task.ParentID || source.ParentID == task.ParentID)
		if source.ID != task.ID && !sameBotChat && !sameTeam {
			return imagegen.Image{}, errors.New("reference image belongs to another conversation")
		}
		return imagegen.Inspect(data)
	}
	if !run.AllowsTool("read") {
		return imagegen.Image{}, errors.New("project file references require the role's file tools")
	}
	if _, err := s.projectRoot(r, run.ProjectID); err != nil {
		return imagegen.Image{}, errors.New("project-file references require a local directory; previously generated image:IDs work without one")
	}
	if err := s.allowedFile(run.Root, name); err != nil {
		return imagegen.Image{}, errors.New("reference must be an allowed project-relative image, not a URL or protected path")
	}
	data, err := readLocalImage(run.Root, name)
	if err != nil {
		return imagegen.Image{}, err
	}
	return imagegen.Inspect(data)
}

func (s *Server) publishGeneratedImage(ctx context.Context, w http.ResponseWriter, run permissions.Run, config imagegen.Config, image imagegen.Image, outputPath string) bool {
	meta, err := s.saveGeneratedImage(run, config, image)
	if err != nil {
		writeError(w, 500, "image was generated but could not be saved; do not regenerate automatically")
		return false
	}
	saved, saveError := false, ""
	if outputPath != "" {
		leave, ok := s.workspaceGate.enter(workspaceClaim{roots: []string{run.Root}})
		if ok {
			defer leave()
		}
		if !ok || ctx.Err() != nil {
			saveError = "project save cancelled; generated original is preserved in chat"
		} else if s.validateRunRoot(ctx, run) != nil || s.allowedFile(run.Root, outputPath) != nil {
			saveError = "project output path changed; original preserved in chat"
		} else if imageMIMEForPath(outputPath) != image.MIME {
			saveError = "output extension does not match the returned image format; original preserved in chat"
		} else if err = saveNewProjectImage(run.Root, outputPath, image.Data); err != nil {
			saveError = err.Error()
		} else {
			saved = true
		}
	}
	payload, _ := json.Marshal(meta)
	auditCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if _, err = s.store.RecordEvent(auditCtx, run.TaskID, run.RunID, "image_generated", string(payload)); err != nil {
		writeError(w, 500, "image was saved but its chat event could not be recorded; do not regenerate automatically")
		return saved
	}
	result := map[string]any{"id": meta.ID, "image_id": "image:" + meta.ID, "url": meta.URL, "file_name": meta.FileName, "mime_type": meta.MIME, "width": meta.Width, "height": meta.Height, "provider_id": config.ProviderID, "model_id": config.ModelID}
	if preview, mime := imagegen.Preview(image); len(preview) > 0 {
		result["image_base64"], result["image_mime_type"] = base64.StdEncoding.EncodeToString(preview), mime
		result["preview_only"] = len(preview) != len(image.Data) || mime != image.MIME
	} else {
		result["preview_note"] = "Original saved and visible in chat; inline model preview unavailable. Do not claim visual inspection."
	}
	if saved {
		result["output_path"] = outputPath
	}
	if saveError != "" {
		result["save_error"] = saveError
		result["note"] = "Image generation succeeded. Do not generate again to retry a file save."
	}
	writeJSON(w, 200, result)
	return saved
}
