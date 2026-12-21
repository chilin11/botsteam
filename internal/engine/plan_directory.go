package engine

import (
	"os"
	"path/filepath"

	"botsteam/internal/store"
)

func planningDirectory(root string) (store.PlanDirectory, error) {
	path, err := filepath.Abs(root)
	if err != nil {
		return store.PlanDirectory{}, store.ErrPlanStale
	}
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return store.PlanDirectory{}, store.ErrPlanStale
	}
	file, err := os.Open(real)
	if err != nil {
		return store.PlanDirectory{}, store.ErrPlanStale
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.IsDir() {
		return store.PlanDirectory{}, store.ErrPlanStale
	}
	current, err := os.Stat(path)
	if err != nil || !os.SameFile(info, current) {
		return store.PlanDirectory{}, store.ErrPlanStale
	}
	device, inode, err := planningFileID(file, info)
	if err != nil {
		return store.PlanDirectory{}, store.ErrPlanStale
	}
	return store.PlanDirectory{Path: real, Device: device, Inode: inode}, nil
}
