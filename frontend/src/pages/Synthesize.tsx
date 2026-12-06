import { useEffect, useMemo, useRef, useState } from "react";
import { api, errorText, formatBytes, type HistoryItem, type Voice } from "../api";
import Icon from "../components/Icon";
import Sheet from "../components/Sheet";
import styles from "./pages.module.css";

function formatStamp(iso: string): string {
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return "";
  const pad = (n: number) => String(n).padStart(2, "0");
  return `${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}`;
}

export default function Synthesize() {
  const [voices, setVoices] = useState<Voice[]>([]);
  const [voice, setVoice] = useState("af_heart");
  const [text, setText] = useState("");
  const [busy, setBusy] = useState(false);
  const [audioUrl, setAudioUrl] = useState("");
  const [audioIsBlob, setAudioIsBlob] = useState(false);
  const [playingId, setPlayingId] = useState<string | null>(null);
  const [history, setHistory] = useState<HistoryItem[]>([]);
  const [query, setQuery] = useState("");
  const [confirmClear, setConfirmClear] = useState(false);
  const [deletingId, setDeletingId] = useState<string | null>(null);
  const [error, setError] = useState("");
  const audioRef = useRef<HTMLAudioElement>(null);

  async function loadHistory() {
    try {
      const list = await api.history();
      setHistory(list);
    } catch (err) {
      setError(errorText(err));
    }
  }

  useEffect(() => {
    api.voices().then((list) => {
      setVoices(list);
      if (list.length > 0 && !list.some((v) => v.id === voice)) {
        setVoice(list[0].id);
      }
    }).catch((err) => setError(errorText(err)));
    void loadHistory();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  useEffect(() => {
    return () => {
      if (audioUrl && audioIsBlob) URL.revokeObjectURL(audioUrl);
    };
  }, [audioUrl, audioIsBlob]);

  function setPlayerSource(url: string, isBlob: boolean, id: string | null) {
    setAudioUrl(url);
    setAudioIsBlob(isBlob);
    setPlayingId(id);
    requestAnimationFrame(() => {
      const el = audioRef.current;
      if (!el) return;
      el.currentTime = 0;
      el.play().catch(() => {});
    });
  }

  async function submit(e: React.FormEvent) {
    e.preventDefault();
    const content = text.trim();
    if (!content || busy) return;
    setBusy(true);
    setError("");
    try {
      const blob = await api.synthesize(voice, content);
      setPlayerSource(URL.createObjectURL(blob), true, null);
      void loadHistory();
    } catch (err) {
      setError(errorText(err));
    } finally {
      setBusy(false);
    }
  }

  function playItem(item: HistoryItem) {
    setError("");
    setVoice(item.voice);
    setText(item.text);
    setPlayerSource(api.historyAudioUrl(item.id), false, item.id);
  }

  async function removeItem(id: string) {
    setDeletingId(id);
    setError("");
    try {
      await api.deleteHistory(id);
      setHistory((prev) => prev.filter((item) => item.id !== id));
      if (playingId === id) setPlayingId(null);
    } catch (err) {
      setError(errorText(err));
    } finally {
      setDeletingId(null);
    }
  }

  async function clearAllHistory() {
    setDeletingId("*");
    setError("");
    try {
      await api.clearHistory();
      setHistory([]);
      setConfirmClear(false);
      setPlayingId(null);
    } catch (err) {
      setError(errorText(err));
    } finally {
      setDeletingId(null);
    }
  }

  const filtered = useMemo(() => {
    const q = query.trim().toLowerCase();
    if (!q) return history;
    return history.filter((item) => item.text.toLowerCase().includes(q) || item.label.toLowerCase().includes(q));
  }, [history, query]);

  return (
    <main className="content stack">
      <section className="card stack">
        <h1>语音试听</h1>
        <form className="stack" onSubmit={submit}>
          <div className={styles.chips} role="radiogroup" aria-label="音色">
            {voices.map((v) => (
              <button
                key={v.id}
                type="button"
                className={`${styles.chip} ${voice === v.id ? styles.on : ""}`}
                onClick={() => setVoice(v.id)}
              >
                {v.label}
              </button>
            ))}
          </div>
          <textarea
            value={text}
            onChange={(e) => setText(e.target.value)}
            maxLength={500}
            rows={4}
            style={{
              width: "100%",
              padding: "10px 12px",
              fontSize: 16,
              borderRadius: 12,
              border: "1px solid var(--border)",
              background: "color-mix(in srgb, var(--surface) 75%, transparent)",
              color: "var(--text)",
              fontFamily: "inherit",
              resize: "vertical",
            }}
          />
          <div className="actions">
            <button type="submit" disabled={busy || !text.trim()}>
              {busy ? "合成中…" : "合成播放"}
            </button>
          </div>
        </form>
        {audioUrl && <audio ref={audioRef} src={audioUrl} controls style={{ width: "100%" }} />}
        {error && <p className="error">{error}</p>}
      </section>

      {history.length > 0 && (
        <section className="card stack">
          <div style={{ display: "flex", alignItems: "center", justifyContent: "space-between", gap: 12 }}>
            <h2>试听历史（{history.length}）</h2>
            <button
              type="button"
              className="secondary"
              style={{ padding: "6px 14px", fontSize: 14 }}
              disabled={deletingId !== null}
              onClick={() => setConfirmClear(true)}
            >
              清空
            </button>
          </div>
          <input
            type="search"
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            placeholder="搜索"
            aria-label="搜索试听历史"
          />
          {filtered.length > 0 ? (
            <ul className="list">
              {filtered.map((item) => (
                <li
                  key={item.id}
                  style={{
                    display: "flex",
                    alignItems: "center",
                    justifyContent: "space-between",
                    gap: 12,
                    borderColor: playingId === item.id ? "var(--accent)" : undefined,
                  }}
                >
                  <div style={{ minWidth: 0, flex: 1, display: "flex", flexDirection: "column", gap: 4 }}>
                    <span style={{ wordBreak: "break-word", lineHeight: 1.45 }}>{item.text}</span>
                    <span className="muted" style={{ fontSize: 12.5 }}>
                      {item.label} · {formatBytes(item.bytes)} · {formatStamp(item.updatedAt)}
                    </span>
                  </div>
                  <div style={{ display: "flex", alignItems: "center", gap: 6, flexShrink: 0 }}>
                    <button
                      type="button"
                      className="secondary"
                      aria-label="播放"
                      style={{ padding: "7px 10px", display: "inline-flex", alignItems: "center" }}
                      onClick={() => playItem(item)}
                    >
                      <Icon name="play" size={16} />
                    </button>
                    <a
                      className="secondary"
                      href={api.historyAudioUrl(item.id, true)}
                      download
                      aria-label="下载"
                      style={{
                        padding: "7px 10px",
                        borderRadius: 999,
                        display: "inline-flex",
                        alignItems: "center",
                        textDecoration: "none",
                      }}
                    >
                      <Icon name="download" size={16} />
                    </a>
                    <button
                      type="button"
                      className="secondary"
                      aria-label="删除"
                      disabled={deletingId === item.id}
                      style={{ padding: "7px 10px", display: "inline-flex", alignItems: "center" }}
                      onClick={() => void removeItem(item.id)}
                    >
                      <Icon name="trash" size={16} />
                    </button>
                  </div>
                </li>
              ))}
            </ul>
          ) : (
            <p className="muted">没有匹配的记录</p>
          )}
        </section>
      )}

      <Sheet
        open={confirmClear}
        onClose={() => { if (deletingId === null) setConfirmClear(false); }}
        title="清空全部试听历史？"
      >
        <div className={styles.sheetActions}>
          <button type="button" className="secondary" disabled={deletingId !== null} onClick={() => setConfirmClear(false)}>取消</button>
          <button type="button" className="danger" disabled={deletingId !== null} onClick={() => void clearAllHistory()}>清空</button>
        </div>
      </Sheet>
    </main>
  );
}
