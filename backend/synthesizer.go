package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const maxTextRunes = 500

type Voice struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Lang  string `json:"lang"`
	Zh    bool   `json:"zh"`
}

// voices 与 engine/voices.py 保持一致。
var voiceList = []Voice{
	{ID: "af_heart", Label: "美式女声", Lang: "en-US", Zh: false},
	{ID: "bf_emma", Label: "英式女声", Lang: "en-GB", Zh: false},
	{ID: "zf_001", Label: "中文女声", Lang: "zh-CN", Zh: true},
}

var voiceByID = func() map[string]Voice {
	m := make(map[string]Voice, len(voiceList))
	for _, v := range voiceList {
		m[v.ID] = v
	}
	return m
}()

var (
	errInvalidInput = errors.New("参数无效")
	errEngineDown   = errors.New("语音引擎不可用")
	errSynthFailed  = errors.New("语音合成失败")
)

type ttsCall struct {
	done chan struct{}
	data []byte
	err  error
}

type VoiceCacheStat struct {
	Voice string `json:"voice"`
	Label string `json:"label"`
	Files int    `json:"files"`
	Bytes int64  `json:"bytes"`
}

type CacheStats struct {
	Files  int              `json:"files"`
	Bytes  int64            `json:"bytes"`
	Voices []VoiceCacheStat `json:"voices"`
}

type Synthesizer struct {
	url    string
	dir    string
	client *http.Client

	cacheMu         sync.RWMutex
	mu              sync.Mutex
	busy            bool
	activeWaiters   []chan struct{}
	prefetchWaiters []chan struct{}
	inflight        map[string]*ttsCall
}

func NewSynthesizer(engineURL, dir string) *Synthesizer {
	return &Synthesizer{
		url:      strings.TrimRight(engineURL, "/"),
		dir:      dir,
		client:   &http.Client{Timeout: 60 * time.Second},
		inflight: map[string]*ttsCall{},
	}
}

func (s *Synthesizer) Voices() []Voice {
	out := make([]Voice, len(voiceList))
	copy(out, voiceList)
	return out
}

func (s *Synthesizer) EngineHealthy(ctx context.Context) bool {
	reqCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, s.url+"/health", nil)
	if err != nil {
		return false
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode >= 200 && resp.StatusCode < 300
}

func cacheInput(voice Voice, text string) string {
	// 沿用 vocab 已验证的缓存键版本：中文（v4）与孤立英文单词（v7）隔离旧缓存。
	if voice.Zh {
		return "tts-v4\n" + text
	}
	if !strings.ContainsAny(text, " \t\r\n") {
		return "tts-v7\n" + text
	}
	return text
}

func (s *Synthesizer) cacheKey(voice Voice, text string) string {
	sum := sha256.Sum256([]byte(voice.ID + "\n" + cacheInput(voice, text)))
	return hex.EncodeToString(sum[:])
}

func (s *Synthesizer) legacyCacheKey(voice Voice, text string) string {
	// 兼容旧版 vocab 卷（mod-vocab_data/tts/）里未带 voice 前缀的哈希文件名，迁移后可直接命中。
	sum := sha256.Sum256([]byte(cacheInput(voice, text)))
	return hex.EncodeToString(sum[:])
}

func (s *Synthesizer) cachePaths(voice Voice, text string) (primary, legacy string) {
	key := s.cacheKey(voice, text)
	legacyKey := s.legacyCacheKey(voice, text)
	return filepath.Join(s.dir, voice.ID, key[:2], key+".mp3"),
		filepath.Join(s.dir, voice.ID, legacyKey[:2], legacyKey+".mp3")
}

// ETag 返回规范化后对应的强 ETag（无效参数返回空串）。
func (s *Synthesizer) ETag(voiceID, text string) string {
	v, ok := voiceByID[voiceID]
	text = strings.TrimSpace(text)
	if !ok || text == "" || utf8.RuneCountInString(text) > maxTextRunes {
		return ""
	}
	return `"` + s.cacheKey(v, text) + `"`
}

func (s *Synthesizer) acquire(ctx context.Context, prefetch bool) error {
	s.mu.Lock()
	if !s.busy {
		s.busy = true
		s.mu.Unlock()
		return nil
	}
	ch := make(chan struct{})
	if prefetch {
		s.prefetchWaiters = append(s.prefetchWaiters, ch)
	} else {
		s.activeWaiters = append(s.activeWaiters, ch)
	}
	s.mu.Unlock()

	select {
	case <-ch:
		return nil
	case <-ctx.Done():
		s.mu.Lock()
		removed := false
		if prefetch {
			s.prefetchWaiters, removed = removeWaiter(s.prefetchWaiters, ch)
		} else {
			s.activeWaiters, removed = removeWaiter(s.activeWaiters, ch)
		}
		s.mu.Unlock()
		if !removed {
			select {
			case <-ch:
				s.release()
			default:
			}
		}
		return ctx.Err()
	}
}

func removeWaiter(list []chan struct{}, target chan struct{}) ([]chan struct{}, bool) {
	for i, ch := range list {
		if ch == target {
			return append(list[:i], list[i+1:]...), true
		}
	}
	return list, false
}

func (s *Synthesizer) release() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.activeWaiters) > 0 {
		next := s.activeWaiters[0]
		s.activeWaiters = s.activeWaiters[1:]
		close(next)
		return
	}
	if len(s.prefetchWaiters) > 0 {
		next := s.prefetchWaiters[0]
		s.prefetchWaiters = s.prefetchWaiters[1:]
		close(next)
		return
	}
	s.busy = false
}

func (s *Synthesizer) readCache(primary, legacy string) ([]byte, bool) {
	s.cacheMu.RLock()
	defer s.cacheMu.RUnlock()
	if b, err := os.ReadFile(primary); err == nil {
		return b, true
	}
	if legacy != "" && legacy != primary {
		if b, err := os.ReadFile(legacy); err == nil {
			return b, true
		}
	}
	return nil, false
}

func (s *Synthesizer) writeCache(path string, data []byte) error {
	s.cacheMu.RLock()
	defer s.cacheMu.RUnlock()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), "*.tmp")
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
	return os.Rename(tmp.Name(), path)
}

func (s *Synthesizer) Synthesize(ctx context.Context, voiceID, text string, prefetch bool) ([]byte, error) {
	v, ok := voiceByID[voiceID]
	text = strings.TrimSpace(text)
	if !ok || text == "" || utf8.RuneCountInString(text) > maxTextRunes {
		return nil, errInvalidInput
	}
	path, legacyPath := s.cachePaths(v, text)
	if b, hit := s.readCache(path, legacyPath); hit {
		return b, nil
	}

	for {
		s.mu.Lock()
		if call, exists := s.inflight[path]; exists {
			s.mu.Unlock()
			select {
			case <-call.done:
				// 领跑请求如果是中途被取消的预取，不能把仍在等待的正式播放一起打成取消/502；
				// 只要当前请求自己没取消，就重新查缓存或接管合成。
				if errors.Is(call.err, context.Canceled) && ctx.Err() == nil {
					if b, hit := s.readCache(path, legacyPath); hit {
						return b, nil
					}
					continue
				}
				return call.data, call.err
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		call := &ttsCall{done: make(chan struct{})}
		s.inflight[path] = call
		s.mu.Unlock()

		return s.synthesizeInflight(ctx, v, text, path, legacyPath, prefetch, call)
	}
}

func (s *Synthesizer) synthesizeInflight(ctx context.Context, v Voice, text, path, legacyPath string, prefetch bool, call *ttsCall) (data []byte, err error) {
	defer func() {
		call.data = data
		call.err = err
		s.mu.Lock()
		delete(s.inflight, path)
		s.mu.Unlock()
		close(call.done)
	}()

	if err = s.acquire(ctx, prefetch); err != nil {
		return nil, err
	}
	defer s.release()

	if b, hit := s.readCache(path, legacyPath); hit {
		return b, nil
	}

	reqCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 60*time.Second)
	defer cancel()
	body, _ := json.Marshal(map[string]string{"text": text, "voice": v.ID})
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, s.url+"/speak", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", errEngineDown, err)
	}
	defer resp.Body.Close()
	data, err = io.ReadAll(io.LimitReader(resp.Body, 10<<20))
	if err != nil || resp.StatusCode != http.StatusOK || len(data) == 0 {
		return nil, fmt.Errorf("%w: %s %v", errSynthFailed, resp.Status, err)
	}

	if err = s.writeCache(path, data); err != nil {
		return nil, err
	}
	return data, nil
}

func (s *Synthesizer) Stats() (CacheStats, error) {
	s.cacheMu.RLock()
	defer s.cacheMu.RUnlock()
	stats := CacheStats{Voices: make([]VoiceCacheStat, 0, len(voiceList))}
	for _, v := range voiceList {
		vs := VoiceCacheStat{Voice: v.ID, Label: v.Label}
		root := filepath.Join(s.dir, v.ID)
		err := filepath.WalkDir(root, func(_ string, d fs.DirEntry, err error) error {
			if err != nil {
				if os.IsNotExist(err) {
					return nil
				}
				return err
			}
			if d.IsDir() || !strings.HasSuffix(d.Name(), ".mp3") {
				return nil
			}
			info, err := d.Info()
			if err != nil {
				return nil
			}
			vs.Files++
			vs.Bytes += info.Size()
			return nil
		})
		if err != nil && !os.IsNotExist(err) {
			return CacheStats{}, err
		}
		stats.Files += vs.Files
		stats.Bytes += vs.Bytes
		stats.Voices = append(stats.Voices, vs)
	}
	return stats, nil
}

func (s *Synthesizer) ClearCache(voiceID string) error {
	if voiceID != "" {
		if _, ok := voiceByID[voiceID]; !ok {
			return errInvalidInput
		}
	}
	s.cacheMu.Lock()
	defer s.cacheMu.Unlock()
	if voiceID != "" {
		return os.RemoveAll(filepath.Join(s.dir, voiceID))
	}
	for _, v := range voiceList {
		if err := os.RemoveAll(filepath.Join(s.dir, v.ID)); err != nil {
			return err
		}
	}
	return nil
}
