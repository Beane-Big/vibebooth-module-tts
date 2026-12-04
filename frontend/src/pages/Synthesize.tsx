import { useEffect, useRef, useState } from "react";
import { api, errorText, type Voice } from "../api";
import styles from "./pages.module.css";

export default function Synthesize() {
  const [voices, setVoices] = useState<Voice[]>([]);
  const [voice, setVoice] = useState("af_heart");
  const [text, setText] = useState("");
  const [busy, setBusy] = useState(false);
  const [audioUrl, setAudioUrl] = useState("");
  const [error, setError] = useState("");
  const audioRef = useRef<HTMLAudioElement>(null);

  useEffect(() => {
    api.voices().then((list) => {
      setVoices(list);
      if (list.length > 0 && !list.some((v) => v.id === voice)) {
        setVoice(list[0].id);
      }
    }).catch((err) => setError(errorText(err)));
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  useEffect(() => {
    return () => {
      if (audioUrl) URL.revokeObjectURL(audioUrl);
    };
  }, [audioUrl]);

  async function submit(e: React.FormEvent) {
    e.preventDefault();
    const content = text.trim();
    if (!content || busy) return;
    setBusy(true);
    setError("");
    try {
      const blob = await api.synthesize(voice, content);
      const nextUrl = URL.createObjectURL(blob);
      setAudioUrl((prev) => {
        if (prev) URL.revokeObjectURL(prev);
        return nextUrl;
      });
      requestAnimationFrame(() => {
        audioRef.current?.play().catch(() => {});
      });
    } catch (err) {
      setError(errorText(err));
    } finally {
      setBusy(false);
    }
  }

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
    </main>
  );
}
