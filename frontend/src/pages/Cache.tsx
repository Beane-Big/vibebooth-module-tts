import { useEffect, useState } from "react";
import { api, errorText, formatBytes, type CacheStats } from "../api";
import { can, getMe } from "../platform";
import Sheet from "../components/Sheet";
import styles from "./pages.module.css";

export default function Cache() {
  const [stats, setStats] = useState<CacheStats>();
  const [manage, setManage] = useState(false);
  const [busy, setBusy] = useState(false);
  const [confirmVoice, setConfirmVoice] = useState<string | null>(null);
  const [error, setError] = useState("");

  async function load() {
    try {
      const [s, me] = await Promise.all([api.cache(), getMe()]);
      setStats(s);
      setManage(can(me, "manage"));
      setError("");
    } catch (err) {
      setError(errorText(err));
    }
  }

  useEffect(() => {
    void load();
  }, []);

  async function clear(voice: string) {
    setBusy(true);
    setError("");
    try {
      await api.clearCache(voice || undefined);
      setConfirmVoice(null);
      await load();
    } catch (err) {
      setError(errorText(err));
    } finally {
      setBusy(false);
    }
  }

  return (
    <main className="content stack">
      {stats && (
        <section className={styles.stats} style={{ gridTemplateColumns: "repeat(2, minmax(0, 1fr))" }}>
          <div className={styles.stat}>
            <span className={styles.statValue}>{stats.files}</span>
            <span className="muted">音频数</span>
          </div>
          <div className={styles.stat}>
            <span className={styles.statValue}>{formatBytes(stats.bytes)}</span>
            <span className="muted">占用空间</span>
          </div>
        </section>
      )}

      <section className="card stack">
        <div style={{ display: "flex", alignItems: "center", justifyContent: "space-between", gap: 12 }}>
          <h1>音频缓存</h1>
          {manage && stats && stats.files > 0 && (
            <button type="button" className="danger" disabled={busy} onClick={() => setConfirmVoice("")}>
              清空全部
            </button>
          )}
        </div>
        {stats ? (
          <ul className="list">
            {stats.voices.map((v) => (
              <li key={v.voice} style={{ display: "flex", alignItems: "center", justifyContent: "space-between", gap: 12 }}>
                <div>
                  <strong>{v.label}</strong>
                  <span className="muted" style={{ marginLeft: 8 }}>{v.voice}</span>
                </div>
                <div style={{ display: "flex", alignItems: "center", gap: 12 }}>
                  <span className="muted">{v.files} 条 · {formatBytes(v.bytes)}</span>
                  {manage && v.files > 0 && (
                    <button type="button" className="secondary" disabled={busy} onClick={() => setConfirmVoice(v.voice)}>
                      清空
                    </button>
                  )}
                </div>
              </li>
            ))}
          </ul>
        ) : (
          <p className="muted">加载中…</p>
        )}
        {error && <p className="error">{error}</p>}
      </section>

      <Sheet
        open={confirmVoice !== null}
        onClose={() => { if (!busy) setConfirmVoice(null); }}
        title={confirmVoice ? "清空该音色缓存？" : "清空全部缓存？"}
      >
        <div className={styles.sheetActions}>
          <button type="button" className="secondary" disabled={busy} onClick={() => setConfirmVoice(null)}>取消</button>
          <button type="button" className="danger" disabled={busy} onClick={() => confirmVoice !== null && void clear(confirmVoice)}>清空</button>
        </div>
      </Sheet>
    </main>
  );
}
