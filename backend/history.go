package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const maxHistoryItems = 200

type HistoryItem struct {
	ID        string    `json:"id"`
	Voice     string    `json:"voice"`
	Label     string    `json:"label"`
	Text      string    `json:"text"`
	Bytes     int64     `json:"bytes"`
	UpdatedAt time.Time `json:"updatedAt"`
}

// HistoryStore 持久化保存语音试听页的合成历史（不记录模块间 ext/v1 调用），按最近使用时间倒序。
type HistoryStore struct {
	path  string
	mu    sync.Mutex
	items []HistoryItem
}

func NewHistoryStore(path string) (*HistoryStore, error) {
	s := &HistoryStore{path: path, items: []HistoryItem{}}
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return s, nil
		}
		return nil, err
	}
	if len(strings.TrimSpace(string(raw))) == 0 {
		return s, nil
	}
	var items []HistoryItem
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil, err
	}
	if items != nil {
		s.items = items
	}
	return s, nil
}

func historyID(voice, text string) string {
	sum := sha256.Sum256([]byte(voice + "\n" + text))
	return hex.EncodeToString(sum[:8])
}

func (s *HistoryStore) Record(v Voice, text string, size int64) (HistoryItem, error) {
	text = strings.TrimSpace(text)
	item := HistoryItem{
		ID:        historyID(v.ID, text),
		Voice:     v.ID,
		Label:     v.Label,
		Text:      text,
		Bytes:     size,
		UpdatedAt: time.Now().UTC(),
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	next := make([]HistoryItem, 0, min(len(s.items)+1, maxHistoryItems))
	next = append(next, item)
	for _, old := range s.items {
		if old.ID == item.ID {
			continue
		}
		if len(next) >= maxHistoryItems {
			break
		}
		next = append(next, old)
	}
	prev := s.items
	s.items = next
	if err := s.saveLocked(); err != nil {
		s.items = prev
		return HistoryItem{}, err
	}
	return item, nil
}

func (s *HistoryStore) List(query, voice string) []HistoryItem {
	q := strings.ToLower(strings.TrimSpace(query))
	voice = strings.TrimSpace(voice)
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]HistoryItem, 0, len(s.items))
	for _, item := range s.items {
		if voice != "" && item.Voice != voice {
			continue
		}
		if q != "" && !strings.Contains(strings.ToLower(item.Text), q) && !strings.Contains(strings.ToLower(item.Label), q) {
			continue
		}
		out = append(out, item)
	}
	return out
}

func (s *HistoryStore) Get(id string) (HistoryItem, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, item := range s.items {
		if item.ID == id {
			return item, true
		}
	}
	return HistoryItem{}, false
}

func (s *HistoryStore) Delete(id string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	idx := -1
	for i, item := range s.items {
		if item.ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		return false, nil
	}
	prev := s.items
	next := make([]HistoryItem, 0, len(s.items)-1)
	next = append(next, s.items[:idx]...)
	next = append(next, s.items[idx+1:]...)
	s.items = next
	if err := s.saveLocked(); err != nil {
		s.items = prev
		return false, err
	}
	return true, nil
}

func (s *HistoryStore) Clear() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.items) == 0 {
		return nil
	}
	prev := s.items
	s.items = []HistoryItem{}
	if err := s.saveLocked(); err != nil {
		s.items = prev
		return err
	}
	return nil
}

func (s *HistoryStore) saveLocked() error {
	if err := os.MkdirAll(filepath.Dir(s.path), 0o755); err != nil {
		return err
	}
	data, err := json.Marshal(s.items)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(s.path), "history-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), s.path)
}
