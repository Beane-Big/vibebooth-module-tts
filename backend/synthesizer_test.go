package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Beane-Big/vibebooth/packages/sdk-go/auth"
)

func TestSynthesizeCacheAndDedup(t *testing.T) {
	var calls atomic.Int32
	engine := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			w.WriteHeader(http.StatusOK)
			return
		}
		calls.Add(1)
		time.Sleep(40 * time.Millisecond)
		w.Header().Set("Content-Type", "audio/mpeg")
		w.Write([]byte("fake-mp3-data"))
	}))
	defer engine.Close()

	synth := NewSynthesizer(engine.URL, t.TempDir())
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			b, err := synth.Synthesize(context.Background(), "af_heart", "hello", false)
			if err != nil {
				t.Errorf("unexpected err: %v", err)
			}
			if string(b) != "fake-mp3-data" {
				t.Errorf("unexpected data: %q", string(b))
			}
		}()
	}
	wg.Wait()
	if calls.Load() != 1 {
		t.Fatalf("expected 1 engine call due to singleflight, got %d", calls.Load())
	}

	// Second call should hit disk cache
	b, err := synth.Synthesize(context.Background(), "af_heart", "hello", false)
	if err != nil || string(b) != "fake-mp3-data" {
		t.Fatalf("cache hit failed: %v", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("expected disk cache hit, got %d calls", calls.Load())
	}

	stats, err := synth.Stats()
	if err != nil {
		t.Fatal(err)
	}
	if stats.Files != 1 || stats.Bytes != int64(len("fake-mp3-data")) {
		t.Fatalf("unexpected stats: %+v", stats)
	}

	if err := synth.ClearCache("af_heart"); err != nil {
		t.Fatal(err)
	}
	stats, _ = synth.Stats()
	if stats.Files != 0 {
		t.Fatalf("expected 0 files after clear, got %d", stats.Files)
	}
}

func TestExtAPIAndPermissions(t *testing.T) {
	engine := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			w.WriteHeader(http.StatusOK)
			return
		}
		w.Write([]byte("zh-audio"))
	}))
	defer engine.Close()

	dir := t.TempDir()
	synth := NewSynthesizer(engine.URL, filepath.Join(dir, "cache"))
	history, err := NewHistoryStore(filepath.Join(dir, "history.json"))
	if err != nil {
		t.Fatal(err)
	}
	mux := newServerMux(synth, history, auth.Standalone("tester"))

	// External synthesize (no auth needed) returns ETag and supports 304
	req := httptest.NewRequest(http.MethodPost, "/api/tts/ext/v1/synthesize", bytes.NewBufferString(`{"voice":"zf_001","text":"你好"}`))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Body.String() != "zh-audio" {
		t.Fatalf("ext synthesize failed: %d %q", rec.Code, rec.Body.String())
	}
	etag := rec.Header().Get("ETag")
	if etag == "" {
		t.Fatal("expected ETag header")
	}
	req = httptest.NewRequest(http.MethodPost, "/api/tts/ext/v1/synthesize", bytes.NewBufferString(`{"voice":"zf_001","text":"你好"}`))
	req.Header.Set("If-None-Match", etag)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotModified {
		t.Fatalf("expected 304 Not Modified, got %d", rec.Code)
	}

	// External health reports engine status
	req = httptest.NewRequest(http.MethodGet, "/api/tts/ext/v1/health", nil)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !bytes.Contains(rec.Body.Bytes(), []byte(`"engine":"ok"`)) {
		t.Fatalf("ext health failed: %d %s", rec.Code, rec.Body.String())
	}

	// External voices
	req = httptest.NewRequest(http.MethodGet, "/api/tts/ext/v1/voices", nil)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("ext voices failed: %d", rec.Code)
	}
	var vs []Voice
	if err := json.Unmarshal(rec.Body.Bytes(), &vs); err != nil || len(vs) != 3 {
		t.Fatalf("unexpected voices: %v %+v", err, vs)
	}

	// Invalid voice returns 400
	req = httptest.NewRequest(http.MethodPost, "/api/tts/ext/v1/synthesize", bytes.NewBufferString(`{"voice":"bad","text":"hi"}`))
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid voice, got %d", rec.Code)
	}

	// External synthesize must NOT pollute UI trial history
	if got := history.List("", ""); len(got) != 0 {
		t.Fatalf("expected empty history after ext call, got %d", len(got))
	}

	// User-facing routes reject unprivileged user without home menu
	noMenuGuard := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(w, r) // no auth.User in context
		})
	}
	restricted := newServerMux(synth, history, noMenuGuard)
	for _, tc := range []struct{ method, path, body string }{
		{http.MethodGet, "/api/tts/voices", ""},
		{http.MethodGet, "/api/tts/cache", ""},
		{http.MethodPost, "/api/tts/synthesize", `{"voice":"af_heart","text":"hi"}`},
		{http.MethodGet, "/api/tts/history", ""},
		{http.MethodDelete, "/api/tts/history", ""},
	} {
		req = httptest.NewRequest(tc.method, tc.path, bytes.NewBufferString(tc.body))
		rec = httptest.NewRecorder()
		restricted.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("%s %s without home menu: got %d, want 403", tc.method, tc.path, rec.Code)
		}
	}
}

func TestHistoryLifecycle(t *testing.T) {
	engine := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct{ Voice, Text string }
		_ = json.NewDecoder(r.Body).Decode(&body)
		w.Write([]byte("mp3:" + body.Voice + ":" + body.Text))
	}))
	defer engine.Close()

	dir := t.TempDir()
	synth := NewSynthesizer(engine.URL, filepath.Join(dir, "cache"))
	historyPath := filepath.Join(dir, "history.json")
	history, err := NewHistoryStore(historyPath)
	if err != nil {
		t.Fatal(err)
	}
	mux := newServerMux(synth, history, auth.Standalone("tester"))

	for _, payload := range []string{
		`{"voice":"af_heart","text":"Good morning."}`,
		`{"voice":"zf_001","text":"早上好。"}`,
		`{"voice":"af_heart","text":"Good morning."}`,
	} {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/tts/synthesize", strings.NewReader(payload)))
		if rec.Code != http.StatusOK {
			t.Fatalf("ui synthesize failed: %d %s", rec.Code, rec.Body.String())
		}
	}

	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/tts/history", nil))
	var items []HistoryItem
	if err := json.Unmarshal(rec.Body.Bytes(), &items); err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 || items[0].Text != "Good morning." || items[1].Text != "早上好。" {
		t.Fatalf("unexpected deduped history order: %+v", items)
	}

	// Search filter
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/tts/history?q=早上", nil))
	var filtered []HistoryItem
	if err := json.Unmarshal(rec.Body.Bytes(), &filtered); err != nil || len(filtered) != 1 || filtered[0].Text != "早上好。" {
		t.Fatalf("unexpected filtered history: %v %+v", err, filtered)
	}

	// Replay & download by ID with ETag
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/tts/history/"+items[0].ID+"/audio?download=1", nil))
	if rec.Code != http.StatusOK || rec.Body.String() != "mp3:af_heart:Good morning." {
		t.Fatalf("history audio failed: %d %q", rec.Code, rec.Body.String())
	}
	if cd := rec.Header().Get("Content-Disposition"); !strings.Contains(cd, "Good morning..mp3") {
		t.Fatalf("unexpected content-disposition: %q", cd)
	}
	if rec.Header().Get("ETag") == "" {
		t.Fatal("expected ETag on history audio")
	}

	// Persists across restart
	reloaded, err := NewHistoryStore(historyPath)
	if err != nil {
		t.Fatal(err)
	}
	if got := reloaded.List("", ""); len(got) != 2 {
		t.Fatalf("expected 2 persisted items, got %d", len(got))
	}

	// Delete single & clear all
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodDelete, "/api/tts/history/"+items[0].ID, nil))
	if rec.Code != http.StatusNoContent || len(history.List("", "")) != 1 {
		t.Fatalf("delete history failed: %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodDelete, "/api/tts/history", nil))
	if rec.Code != http.StatusNoContent || len(history.List("", "")) != 0 {
		t.Fatalf("clear history failed: %d", rec.Code)
	}
}

func TestLegacyVocabCacheHit(t *testing.T) {
	var calls atomic.Int32
	engine := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.Write([]byte("fresh"))
	}))
	defer engine.Close()

	dir := t.TempDir()
	synth := NewSynthesizer(engine.URL, dir)

	cases := []struct {
		voice, text, cacheText, payload string
	}{
		{"af_heart", "hello", "tts-v7\nhello", "legacy-word"},
		{"af_heart", "The morning air felt fresh and cool.", "The morning air felt fresh and cool.", "legacy-sent"},
		{"zf_001", "清晨的空气清新而凉爽。", "tts-v4\n清晨的空气清新而凉爽。", "legacy-zh"},
	}
	for _, tc := range cases {
		sum := sha256.Sum256([]byte(tc.cacheText))
		name := hex.EncodeToString(sum[:])
		p := filepath.Join(dir, tc.voice, name[:2], name+".mp3")
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(tc.payload), 0o600); err != nil {
			t.Fatal(err)
		}
		got, err := synth.Synthesize(context.Background(), tc.voice, tc.text, false)
		if err != nil {
			t.Fatalf("%s %q failed: %v", tc.voice, tc.text, err)
		}
		if string(got) != tc.payload {
			t.Fatalf("%s %q: want %q, got %q", tc.voice, tc.text, tc.payload, string(got))
		}
	}
	if calls.Load() != 0 {
		t.Fatalf("expected 0 engine calls for legacy cache hits, got %d", calls.Load())
	}
}

func TestCanceledPrefetchDoesNotPoisonActiveWaiter(t *testing.T) {
	blockerStarted := make(chan struct{})
	releaseBlocker := make(chan struct{})
	engine := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct{ Voice, Text string }
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body.Text == "occupy" {
			close(blockerStarted)
			<-releaseBlocker
		}
		w.Write([]byte("mp3:" + body.Text))
	}))
	defer engine.Close()

	synth := NewSynthesizer(engine.URL, t.TempDir())

	// 1. 先占住引擎唯一名额。
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		if _, err := synth.Synthesize(context.Background(), "af_heart", "occupy", false); err != nil {
			t.Errorf("occupy failed: %v", err)
		}
	}()
	<-blockerStarted

	// 2. 预取请求入队并登记 inflight["target"]。
	prefetchCtx, cancelPrefetch := context.WithCancel(context.Background())
	prefetchDone := make(chan error, 1)
	go func() {
		_, err := synth.Synthesize(prefetchCtx, "af_heart", "target", true)
		prefetchDone <- err
	}()
	// 等预取挂进 prefetchWaiters。
	for {
		synth.mu.Lock()
		n := len(synth.prefetchWaiters)
		synth.mu.Unlock()
		if n == 1 {
			break
		}
		time.Sleep(time.Millisecond)
	}

	// 3. 正式播放请求随后到达，挂在同一个 inflight["target"] 上等待。
	activeDone := make(chan struct {
		data []byte
		err  error
	}, 1)
	go func() {
		data, err := synth.Synthesize(context.Background(), "af_heart", "target", false)
		activeDone <- struct {
			data []byte
			err  error
		}{data, err}
	}()
	time.Sleep(15 * time.Millisecond)

	// 4. 取消预取请求并释放占位请求：正式播放必须自动接管合成成功，不能继承 context.Canceled。
	cancelPrefetch()
	if err := <-prefetchDone; err != context.Canceled {
		t.Fatalf("expected canceled prefetch error, got %v", err)
	}
	close(releaseBlocker)

	res := <-activeDone
	if res.err != nil || string(res.data) != "mp3:target" {
		t.Fatalf("active request poisoned by canceled prefetch: data=%q err=%v", string(res.data), res.err)
	}
	wg.Wait()
}
