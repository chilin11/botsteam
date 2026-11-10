package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"botsteam/internal/imagegen"
	"botsteam/internal/permissions"
)

var imageIDPattern = regexp.MustCompile(`^image_[a-f0-9]{32}$`)

type generatedImage struct {
	ID         string `json:"id"`
	TaskID     string `json:"task_id"`
	RunID      string `json:"run_id"`
	URL        string `json:"url"`
	FileName   string `json:"file_name"`
	MIME       string `json:"mime_type"`
	ProviderID string `json:"provider_id"`
	ModelID    string `json:"model_id"`
	Width      int    `json:"width"`
	Height     int    `json:"height"`
}

func (s *Server) imageDirectory() string {
	root := s.services.DataDir
	if root == "" {
		root = s.agentDir()
	}
	return filepath.Join(root, "generated-images")
}

func (s *Server) saveGeneratedImage(run permissions.Run, config imagegen.Config, image imagegen.Image) (generatedImage, error) {
	id := "image_" + secret()[:32]
	meta := generatedImage{ID: id, TaskID: run.TaskID, RunID: run.RunID, URL: "/api/tasks/" + url.PathEscape(run.TaskID) + "/images/" + id, FileName: id + imagegen.Extension(image.MIME), MIME: image.MIME, ProviderID: config.ProviderID, ModelID: config.ModelID, Width: image.Width, Height: image.Height}
	dir := s.imageDirectory()
	if err := imagegen.WritePrivate(filepath.Join(dir, meta.FileName), image.Data); err != nil {
		return meta, err
	}
	raw, _ := json.Marshal(meta)
	if err := imagegen.WritePrivate(filepath.Join(dir, id+".json"), raw); err != nil {
		_ = os.Remove(filepath.Join(dir, meta.FileName))
		return meta, err
	}
	return meta, nil
}

func readImageBytes(root *os.Root, name string, limit int64) ([]byte, error) {
	st, err := root.Lstat(name)
	if err != nil || !st.Mode().IsRegular() || st.Size() > limit {
		return nil, errors.New("image file unavailable or too large")
	}
	f, err := root.Open(name)
	if err != nil {
		return nil, errors.New("image file unavailable")
	}
	defer f.Close()
	st, err = f.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Size() > limit {
		return nil, errors.New("image file unavailable or too large")
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || int64(len(data)) > limit {
		return nil, errors.New("could not read complete image file")
	}
	return data, nil
}

func readLocalImage(root, name string) ([]byte, error) {
	if st, err := os.Lstat(root); err != nil || st.Mode()&os.ModeSymlink != 0 {
		return nil, errors.New("project root changed")
	}
	dir, err := os.OpenRoot(root)
	if err != nil {
		return nil, errors.New("image directory unavailable")
	}
	defer dir.Close()
	return readImageBytes(dir, name, imagegen.MaxImageBytes)
}

func (s *Server) readGeneratedImage(ctx context.Context, projectID, id string) (generatedImage, []byte, error) {
	var meta generatedImage
	if !imageIDPattern.MatchString(id) {
		return meta, nil, errors.New("invalid generated image ID")
	}
	dir, err := os.OpenRoot(s.imageDirectory())
	if err != nil {
		return meta, nil, errors.New("generated image unavailable")
	}
	defer dir.Close()
	raw, err := readImageBytes(dir, id+".json", 4096)
	if err != nil || json.Unmarshal(raw, &meta) != nil || meta.ID != id || imagegen.Extension(meta.MIME) == "" || meta.FileName != id+imagegen.Extension(meta.MIME) {
		return meta, nil, errors.New("generated image metadata unavailable")
	}
	task, err := s.store.GetTask(ctx, meta.TaskID)
	if err != nil || task == nil || task.ProjectID != projectID {
		return meta, nil, errors.New("generated image is not available in this project")
	}
	data, err := readImageBytes(dir, meta.FileName, imagegen.MaxImageBytes)
	return meta, data, err
}

func (s *Server) handleGeneratedImage(w http.ResponseWriter, r *http.Request) {
	task, err := s.store.GetTask(r.Context(), r.PathValue("id"))
	if err != nil || task == nil {
		writeError(w, 404, "image task unavailable")
		return
	}
	meta, data, err := s.readGeneratedImage(r.Context(), task.ProjectID, r.PathValue("image"))
	if err != nil || meta.TaskID != task.ID {
		writeError(w, 404, "generated image unavailable for this task")
		return
	}
	image, err := imagegen.Inspect(data)
	if err != nil || image.MIME != meta.MIME {
		writeError(w, 404, "generated image is invalid")
		return
	}
	w.Header().Set("Content-Type", meta.MIME)
	w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	if r.URL.Query().Get("download") == "1" {
		w.Header().Set("Content-Disposition", `attachment; filename="`+meta.FileName+`"`)
	}
	http.ServeContent(w, r, meta.FileName, time.Time{}, bytes.NewReader(data))
}

func imageMIMEForPath(name string) string {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".webp":
		return "image/webp"
	}
	return ""
}

func checkNewImagePath(root, name string) error {
	if st, err := os.Lstat(root); err != nil || st.Mode()&os.ModeSymlink != 0 {
		return errors.New("project root changed")
	}
	dir, err := os.OpenRoot(root)
	if err != nil {
		return errors.New("project directory unavailable")
	}
	defer dir.Close()
	if _, err = dir.Lstat(name); !os.IsNotExist(err) {
		return errors.New("output_path already exists or cannot be checked; choose a new filename")
	}
	return nil
}

func saveNewProjectImage(root, name string, data []byte) error {
	if err := checkNewImagePath(root, name); err != nil {
		return err
	}
	dir, err := os.OpenRoot(root)
	if err != nil {
		return errors.New("could not open project directory; original preserved in chat")
	}
	defer dir.Close()
	if err = dir.MkdirAll(filepath.Dir(name), 0755); err != nil {
		return errors.New("could not create image output directory; original preserved in chat")
	}
	tmp := filepath.Join(filepath.Dir(name), ".botsteam-image-"+secret())
	f, err := dir.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
	if err != nil {
		return errors.New("could not create image output; original preserved in chat")
	}
	defer dir.Remove(tmp)
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err == nil {
		err = closeErr
	}
	// Hard-link publication is atomic and fails if another writer created name.
	if err == nil {
		err = dir.Link(tmp, name)
	}
	if err != nil {
		return errors.New("could not publish new project image without overwriting; original preserved in chat")
	}
	return nil
}
