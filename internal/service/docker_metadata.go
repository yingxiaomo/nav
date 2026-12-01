package service

import (
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"sync"

	"github.com/YingXiaoMo/nav/internal/model"
)

// dockerUnordered 是从未排过序的容器的排序值，排在手动排序的容器之后（前端缺省同样按 999）。
const dockerUnordered = 999

// DockerMetadataStore manages per-container metadata persisted in a JSON file.
type DockerMetadataStore struct {
	filePath string
	mu       sync.RWMutex
	data     map[string]model.DockerMetadata
}

// NewDockerMetadataStore creates a new store backed by the given file path.
func NewDockerMetadataStore(filePath string) *DockerMetadataStore {
	s := &DockerMetadataStore{
		filePath: filePath,
		data:     make(map[string]model.DockerMetadata),
	}
	s.load()
	return s
}

// load reads all metadata from the JSON file into memory.
func (s *DockerMetadataStore) load() {
	s.mu.Lock()
	defer s.mu.Unlock()

	dir := filepath.Dir(s.filePath)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return // will create on first write
	}

	data, err := os.ReadFile(s.filePath)
	if err != nil {
		slog.Debug("读取 Docker 元数据文件失败", "path", s.filePath, "error", err)
		return // file doesn't exist yet
	}

	var store map[string]model.DockerMetadata
	if err := json.Unmarshal(data, &store); err != nil {
		slog.Warn("Docker 元数据文件损坏，重新创建", "path", s.filePath, "error", err)
		return // corrupt file, start fresh
	}
	s.data = store
}

// save writes all metadata to the JSON file.
// 使用 tmp+rename 原子写：直接 WriteFile 在写入中途崩溃会让文件损坏，
// 下次启动时 load 会把用户全部容器图标/排序/标签静默清空。
func (s *DockerMetadataStore) save() error {
	dir := filepath.Dir(s.filePath)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}

	data, err := json.MarshalIndent(s.data, "", "  ")
	if err != nil {
		return err
	}

	tmp := s.filePath + ".tmp"
	if err := os.WriteFile(tmp, data, 0644); err != nil {
		return err
	}
	return os.Rename(tmp, s.filePath)
}

// Get returns metadata for a specific container by name.
func (s *DockerMetadataStore) Get(name string) (model.DockerMetadata, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	meta, ok := s.data[name]
	if !ok {
		return model.DockerMetadata{}, os.ErrNotExist
	}
	return meta, nil
}

// Set saves metadata for a specific container by name.
func (s *DockerMetadataStore) Set(name string, meta model.DockerMetadata) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.data[name] = meta
	return s.save()
}

// SetInfo 只更新图标、备注名、地址，保留已有排序（整体覆盖会把拖拽好的顺序清掉）。
func (s *DockerMetadataStore) SetInfo(name, icon, label, url string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	meta, ok := s.data[name]
	if !ok {
		meta.Order = dockerUnordered // 新条目默认 0 会被排到第一位
	}
	meta.Name, meta.Icon, meta.Label, meta.URL = name, icon, label, url
	s.data[name] = meta
	return s.save()
}

// SetOrder 按 names 的先后写入排序，没有元数据的容器新建条目，最后一次性落盘。
func (s *DockerMetadataStore) SetOrder(names []string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	for i, name := range names {
		meta := s.data[name]
		meta.Name = name
		meta.Order = i
		s.data[name] = meta
	}
	return s.save()
}

// GetAll returns all stored container metadata.
// GetOrder returns the display order for a container name.
func (s *DockerMetadataStore) GetOrder(name string) int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if meta, ok := s.data[name]; ok {
		return meta.Order
	}
	return dockerUnordered
}

func (s *DockerMetadataStore) GetAll() map[string]model.DockerMetadata {
	s.mu.RLock()
	defer s.mu.RUnlock()

	// Return a copy to avoid race conditions
	result := make(map[string]model.DockerMetadata, len(s.data))
	for k, v := range s.data {
		result[k] = v
	}
	return result
}
