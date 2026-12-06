// 语音服务 的后端。提供内网共享语音合成接口（/api/tts/ext/v1/）以及音色试听、缓存管理界面。
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Beane-Big/vibebooth/packages/sdk-go/auth"
)

const moduleID = "tts"

func main() {
	dataDir := env("DATA_DIR", "/data")
	synth := NewSynthesizer(env("TTS_ENGINE_URL", "http://tts-engine:8880"), filepath.Join(dataDir, "cache"))
	history, err := NewHistoryStore(filepath.Join(dataDir, "history.json"))
	if err != nil {
		slog.Error("加载试听历史失败", "err", err)
		os.Exit(1)
	}
	verifier := auth.NewVerifier(env("JWKS_URL", "http://core:8080/api/platform/.well-known/jwks.json"), moduleID)

	guard := verifier.Middleware
	if os.Getenv("STANDALONE") == "1" {
		slog.Warn("独立模式：不校验令牌，所有请求都是拥有全部权限的本地用户")
		guard = auth.Standalone("本地用户")
	}

	mux := newServerMux(synth, history, guard)
	srv := &http.Server{Addr: ":8000", Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	slog.Info("tts 模块已启动", "addr", srv.Addr)
	if err := srv.ListenAndServe(); err != nil {
		slog.Error("服务退出", "err", err)
		os.Exit(1)
	}
}

func newServerMux(synth *Synthesizer, history *HistoryStore, guard func(http.Handler) http.Handler) *http.ServeMux {
	requireHome := func(fn http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			user := auth.UserFrom(r.Context())
			if user == nil || (!user.HasMenu("home") && !user.Has("manage")) {
				writeError(w, http.StatusForbidden, "没有语音服务访问权限")
				return
			}
			fn(w, r)
		}
	}

	api := http.NewServeMux()
	api.HandleFunc("GET /api/tts/me", func(w http.ResponseWriter, r *http.Request) {
		user := auth.UserFrom(r.Context())
		writeJSON(w, http.StatusOK, map[string]any{"name": user.Name, "menus": user.Menus, "perms": user.Perms, "all": user.All})
	})
	api.HandleFunc("GET /api/tts/voices", requireHome(func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, synth.Voices())
	}))
	api.HandleFunc("POST /api/tts/synthesize", requireHome(handleSynthesize(synth, history, false)))
	api.HandleFunc("GET /api/tts/history", requireHome(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "private, no-store")
		writeJSON(w, http.StatusOK, history.List(r.URL.Query().Get("q"), r.URL.Query().Get("voice")))
	}))
	api.HandleFunc("GET /api/tts/history/{id}/audio", requireHome(func(w http.ResponseWriter, r *http.Request) {
		item, ok := history.Get(r.PathValue("id"))
		if !ok {
			writeError(w, http.StatusNotFound, "没有这条试听记录")
			return
		}
		etag := synth.ETag(item.Voice, item.Text)
		if etag != "" && r.Header.Get("If-None-Match") == etag {
			w.Header().Set("ETag", etag)
			w.WriteHeader(http.StatusNotModified)
			return
		}
		data, err := synth.Synthesize(r.Context(), item.Voice, item.Text, false)
		if handleSynthErr(w, item.Voice, err) {
			return
		}
		if etag != "" {
			w.Header().Set("ETag", etag)
		}
		w.Header().Set("Content-Type", "audio/mpeg")
		w.Header().Set("Cache-Control", "private, max-age=31536000, immutable")
		if r.URL.Query().Get("download") == "1" {
			w.Header().Set("Content-Disposition", audioDownloadDisposition(item.ID, item.Text))
		}
		w.Write(data)
	}))
	api.HandleFunc("DELETE /api/tts/history/{id}", requireHome(func(w http.ResponseWriter, r *http.Request) {
		ok, err := history.Delete(r.PathValue("id"))
		if err != nil {
			slog.Error("删除试听记录失败", "err", err)
			writeError(w, http.StatusInternalServerError, "服务器出错了")
			return
		}
		if !ok {
			writeError(w, http.StatusNotFound, "没有这条试听记录")
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	api.HandleFunc("DELETE /api/tts/history", requireHome(func(w http.ResponseWriter, _ *http.Request) {
		if err := history.Clear(); err != nil {
			slog.Error("清空试听记录失败", "err", err)
			writeError(w, http.StatusInternalServerError, "服务器出错了")
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	api.HandleFunc("GET /api/tts/cache", requireHome(func(w http.ResponseWriter, _ *http.Request) {
		stats, err := synth.Stats()
		if err != nil {
			slog.Error("读取缓存统计失败", "err", err)
			writeError(w, http.StatusInternalServerError, "服务器出错了")
			return
		}
		writeJSON(w, http.StatusOK, stats)
	}))
	api.HandleFunc("DELETE /api/tts/cache", func(w http.ResponseWriter, r *http.Request) {
		user := auth.UserFrom(r.Context())
		if user == nil || !user.Has("manage") {
			writeError(w, http.StatusForbidden, "没有缓存管理权限")
			return
		}
		voice := r.URL.Query().Get("voice")
		if err := synth.ClearCache(voice); err != nil {
			if errors.Is(err, errInvalidInput) {
				writeError(w, http.StatusBadRequest, "无效的音色")
				return
			}
			slog.Error("清理缓存失败", "err", err)
			writeError(w, http.StatusInternalServerError, "服务器出错了")
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})

	healthHandler := func(w http.ResponseWriter, r *http.Request) {
		engine := "ok"
		if !synth.EngineHealthy(r.Context()) {
			engine = "down"
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok", "engine": engine})
	}

	mux := http.NewServeMux()
	// 健康检查由平台内部网络调用，免令牌。
	mux.HandleFunc("GET /api/tts/health", healthHandler)
	// 对外接口：仅平台内部网络可达，网关排除 /api/tts/ext/。
	mux.HandleFunc("GET /api/tts/ext/v1/health", healthHandler)
	mux.HandleFunc("GET /api/tts/ext/v1/voices", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, synth.Voices())
	})
	mux.HandleFunc("POST /api/tts/ext/v1/synthesize", handleSynthesize(synth, nil, true))
	mux.Handle("/api/tts/", guard(api))
	return mux
}

func handleSynthErr(w http.ResponseWriter, voice string, err error) bool {
	if err == nil {
		return false
	}
	switch {
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
	case errors.Is(err, errInvalidInput):
		writeError(w, http.StatusBadRequest, "参数无效")
	case errors.Is(err, errEngineDown):
		slog.Warn("连不上语音引擎", "err", err)
		writeError(w, http.StatusServiceUnavailable, "语音服务不可用")
	case errors.Is(err, errSynthFailed):
		slog.Warn("合成语音失败", "voice", voice, "err", err)
		writeError(w, http.StatusBadGateway, "合成失败")
	default:
		slog.Error("处理语音请求失败", "err", err)
		writeError(w, http.StatusInternalServerError, "服务器出错了")
	}
	return true
}

func handleSynthesize(synth *Synthesizer, history *HistoryStore, allowPrefetch bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Text  string `json:"text"`
			Voice string `json:"voice"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&in); err != nil {
			writeError(w, http.StatusBadRequest, "请求格式不对")
			return
		}
		etag := synth.ETag(in.Voice, in.Text)
		if etag != "" && r.Header.Get("If-None-Match") == etag {
			w.Header().Set("ETag", etag)
			w.WriteHeader(http.StatusNotModified)
			return
		}
		prefetch := allowPrefetch && r.Header.Get("X-TTS-Prefetch") == "1"
		data, err := synth.Synthesize(r.Context(), in.Voice, in.Text, prefetch)
		if handleSynthErr(w, in.Voice, err) {
			return
		}
		if history != nil {
			if v, ok := voiceByID[in.Voice]; ok {
				if _, recErr := history.Record(v, in.Text, int64(len(data))); recErr != nil {
					slog.Warn("保存试听历史失败", "err", recErr)
				}
			}
		}
		if etag != "" {
			w.Header().Set("ETag", etag)
		}
		w.Header().Set("Content-Type", "audio/mpeg")
		w.Header().Set("Cache-Control", "private, max-age=31536000, immutable")
		w.Write(data)
	}
}

func audioDownloadDisposition(id, text string) string {
	fallback := fmt.Sprintf("tts-%s.mp3", id)
	var b strings.Builder
	count := 0
	for _, r := range strings.TrimSpace(text) {
		if r < 0x20 || r == 0x7f || strings.ContainsRune(`/\\:*?"<>|`, r) {
			continue
		}
		if count >= 40 {
			break
		}
		b.WriteRune(r)
		count++
	}
	name := strings.TrimSpace(b.String())
	if name == "" {
		return fmt.Sprintf("attachment; filename=%q", fallback)
	}
	filename := name + ".mp3"
	ascii := filename
	for _, r := range filename {
		if r < 0x20 || r > 0x7e || r == '"' || r == '\\' || r == ';' {
			ascii = fallback
			break
		}
	}
	return fmt.Sprintf("attachment; filename=%q; filename*=UTF-8''%s", ascii, url.PathEscape(filename))
}

func env(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}
