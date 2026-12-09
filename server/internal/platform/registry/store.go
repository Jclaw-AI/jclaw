package registry

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/manifest"
)

type AppRecord struct {
	ID            string            `json:"id"`
	BaseURL       string            `json:"base_url"`
	Manifest      manifest.Manifest `json:"manifest"`
	Status        string            `json:"status"`
	LastCheckedAt time.Time         `json:"last_checked_at,omitempty"`
	LastError     string            `json:"last_error,omitempty"`
}

type AppStore interface {
	List() []AppRecord
	Get(id string) (AppRecord, bool)
	Upsert(app AppRecord) error
	Delete(id string) error
}

type Store struct {
	mu   sync.RWMutex
	path string
	apps map[string]AppRecord
}

func NewStore(path string) (*Store, error) {
	store := &Store{
		path: path,
		apps: map[string]AppRecord{},
	}
	if err := store.load(); err != nil {
		return nil, err
	}
	return store, nil
}

func (s *Store) List() []AppRecord {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]AppRecord, 0, len(s.apps))
	for _, app := range s.apps {
		out = append(out, app)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].ID < out[j].ID
	})
	return out
}

func (s *Store) Get(id string) (AppRecord, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	app, ok := s.apps[id]
	return app, ok
}

func (s *Store) Upsert(app AppRecord) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.apps[app.ID] = app
	return s.saveLocked()
}

func (s *Store) Delete(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.apps, id)
	return s.saveLocked()
}

func (s *Store) load() error {
	if s.path == "" {
		return nil
	}
	body, err := os.ReadFile(s.path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	var records []AppRecord
	if err := json.Unmarshal(body, &records); err != nil {
		return err
	}
	for _, record := range records {
		if record.ID == "" {
			record.ID = record.Manifest.ID
		}
		if record.ID != "" {
			s.apps[record.ID] = record
		}
	}
	return nil
}

func (s *Store) saveLocked() error {
	if s.path == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o755); err != nil {
		return err
	}
	records := make([]AppRecord, 0, len(s.apps))
	for _, app := range s.apps {
		records = append(records, app)
	}
	sort.Slice(records, func(i, j int) bool {
		return records[i].ID < records[j].ID
	})
	body, err := json.MarshalIndent(records, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, append(body, '\n'), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}
