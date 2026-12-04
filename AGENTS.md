# 语音服务（tts）模块约定

这是一个 Vibebooth 模块，遵循模块规范 `platform: 1`：https://github.com/Beane-Big/vibebooth/blob/main/docs/module-spec.md 。

- 模块 id 是 `tts`：页面在 `/apps/tts/` 下，接口在 `/api/tts/` 下，对外接口在 `/api/tts/ext/v1/` 下（契约见 `contracts/openapi.yaml`），容器为 `tts-frontend`、`tts-backend`、`tts-engine`。
- 音色列表在 `engine/voices.py` 和 `backend/synthesizer.go` 两处保持一致。
- 保留 `engine/Dockerfile` 里的 `ARG PIP_INDEX_URL`、`ARG HF_ENDPOINT`、`ARG SPACY_MODEL_URL` 及 BuildKit 缓存挂载。
- 保留 `GET /api/tts/health` 免令牌健康检查接口。
- 视觉与组件沿用 `vocab` 的玻璃样式规范（`styles.css`、`Nav.tsx`、`Icon.tsx`、`Sheet.tsx`），页面保持简洁克制，不擅自添加多余说明文字。
- 当前平台耦合等级：3（分权，`manage` 权限控制缓存清理）。
