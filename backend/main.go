// 语音服务 的后端。提供内网共享语音合成接口（/api/tts/ext/v1/）以及音色试听、缓存管理界面。
package main

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/Beane-Big/vibebooth/packages/sdk-go/auth"
)

const moduleID = "tts"

func main() {
	dataDir := env("DATA_DIR", "/data")
	synth := NewSynthesizer(env("TTS_ENGINE_URL", "http://tts-engine:8880"), filepath.Join(dataDir, "cache"))
	verifier := auth.NewVerifier(env("JWKS_URL", "http://core:8080/api/platform/.well-known/jwks.json"), moduleID)

	guard := verifier.Middleware
	if os.Getenv("STANDALONE") == "1" {
		slog.Warn("独立模式：不校验令牌，所有请求都是拥有全部权限的本地用户")
		guard = auth.Standalone("本地用户")
	}

	mux := newServerMux(synth, guard)
	srv := &http.Server{Addr: ":8000", Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	slog.Info("tts 模块已启动", "addr", srv.Addr)
	if err := srv.ListenAndServe(); err != nil {
		slog.Error("服务退出", "err", err)
		os.Exit(1)
	}
}

func newServerMux(synth *Synthesizer, guard func(http.Handler) http.Handler) *http.ServeMux {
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
	api.HandleFunc("POST /api/tts/synthesize", requireHome(handleSynthesize(synth, false)))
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
	mux.HandleFunc("POST /api/tts/ext/v1/synthesize", handleSynthesize(synth, true))
	mux.Handle("/api/tts/", guard(api))
	return mux
}

func handleSynthesize(synth *Synthesizer, allowPrefetch bool) http.HandlerFunc {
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
		switch {
		case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
			return
		case errors.Is(err, errInvalidInput):
			writeError(w, http.StatusBadRequest, "参数无效")
			return
		case errors.Is(err, errEngineDown):
			slog.Warn("连不上语音引擎", "err", err)
			writeError(w, http.StatusServiceUnavailable, "语音服务不可用")
			return
		case errors.Is(err, errSynthFailed):
			slog.Warn("合成语音失败", "voice", in.Voice, "err", err)
			writeError(w, http.StatusBadGateway, "合成失败")
			return
		case err != nil:
			slog.Error("处理语音请求失败", "err", err)
			writeError(w, http.StatusInternalServerError, "服务器出错了")
			return
		}
		if etag != "" {
			w.Header().Set("ETag", etag)
		}
		w.Header().Set("Content-Type", "audio/mpeg")
		w.Header().Set("Cache-Control", "private, max-age=31536000, immutable")
		w.Write(data)
	}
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
