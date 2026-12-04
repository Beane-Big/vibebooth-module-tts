# 语音服务（tts）

中英文离线语音合成与共享音频缓存服务，供 Vibebooth 平台内的其他模块（如背单词 `vocab`、视频工坊 `vidcraft`）复用。

## 能力

- **英文**：Kokoro-82M v1.0（`af_heart` 美式女声、`bf_emma` 英式女声），内置孤立功能词强读与词尾防吞音优化。
- **中文与中英混读**：Kokoro-82M-v1.1-zh（`sherpa-onnx`，`zf_001` 中文女声），内置多音字修正词典。
- **共享缓存与优先级调度**：同一音色与文本只合成一次并落盘共享；活跃播放请求优先于后台预取（`X-TTS-Prefetch: 1`），并发同文本自动合并。

## 对外接口

仅限平台内部网络（`http://tts-backend:8000`）调用，契约见 `contracts/openapi.yaml`：

- `GET /api/tts/ext/v1/voices`
- `POST /api/tts/ext/v1/synthesize`

## 构建参数（国内镜像源）

在平台构建器设置中可按需添加：

| 参数 | 例子 |
| --- | --- |
| `PIP_INDEX_URL` | `https://pypi.tuna.tsinghua.edu.cn/simple` |
| `HF_ENDPOINT` | `https://hf-mirror.com` |
| `SPACY_MODEL_URL` | `en_core_web_sm` 的 wheel 镜像地址 |
