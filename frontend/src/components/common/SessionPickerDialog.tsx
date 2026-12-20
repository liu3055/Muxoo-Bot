// 切号时「勾选要复制哪些会话」的选择器。
//
// 上游默认行为是切号时把当前账号名下**全部**本地会话克隆一份给目标账号，
// 来回切号会把同名会话指数级堆叠，侧边栏被副本刷屏。这个弹窗让用户在切换前
// 逐条勾选，勾多少复制多少；一个都不勾 = 目标账号看不到源账号历史，也不会产生副本。
//
// 会话清单来自后端 Precheck 的 sessions 字段（标题 / 工作区 / 时间 / 正文大小）。
import { useMemo, useState } from "react";
import { createPortal } from "react-dom";
import { Check, FolderOpen, Search, X } from "lucide-react";
import type { ClientSessionBrief } from "../../types";
import { useT } from "../../i18n";

function fmtSize(bytes?: number): string {
  if (!bytes) return "";
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(0)} KB`;
  return `${(bytes / 1024 / 1024).toFixed(1)} MB`;
}

function fmtTime(ms?: number): string {
  if (!ms) return "";
  const d = new Date(ms);
  const p = (n: number) => String(n).padStart(2, "0");
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())} ${p(d.getHours())}:${p(d.getMinutes())}`;
}

export default function SessionPickerDialog({
  sessions,
  targetName,
  onCancel,
  onConfirm,
}: {
  sessions: ClientSessionBrief[];
  targetName: string;
  onCancel: () => void;
  onConfirm: (ids: string[]) => void;
}) {
  const t = useT();
  const [q, setQ] = useState("");
  // 默认不勾选：上游是「全量复制」，这里改成「按需复制」，默认应是最保守的一侧
  const [picked, setPicked] = useState<Set<string>>(new Set());

  const list = useMemo(() => {
    const kw = q.trim().toLowerCase();
    if (!kw) return sessions;
    return sessions.filter(
      (s) =>
        (s.title ?? "").toLowerCase().includes(kw) ||
        (s.cwd ?? "").toLowerCase().includes(kw) ||
        s.id.toLowerCase().includes(kw),
    );
  }, [sessions, q]);

  const visibleIds = useMemo(() => list.map((s) => s.id), [list]);
  const allPicked = visibleIds.length > 0 && visibleIds.every((id) => picked.has(id));

  const toggle = (id: string) => {
    setPicked((prev) => {
      const next = new Set(prev);
      if (next.has(id)) next.delete(id);
      else next.add(id);
      return next;
    });
  };

  const toggleAll = () => {
    setPicked((prev) => {
      const next = new Set(prev);
      if (allPicked) visibleIds.forEach((id) => next.delete(id));
      else visibleIds.forEach((id) => next.add(id));
      return next;
    });
  };

  const totalBytes = useMemo(
    () => sessions.filter((s) => picked.has(s.id)).reduce((a, s) => a + (s.bytes ?? 0), 0),
    [sessions, picked],
  );

  return createPortal(
    <div className="overlay" onMouseDown={(e) => e.target === e.currentTarget && onCancel()}>
      <div className="dialog sp-dlg">
        <div className="dlg-head">
          <div>
            <h3>{t("切换时复制哪些会话")}</h3>
            <p>
              {t("复制到 {name}：勾选的会话会在目标账号下生成一份副本，源账号保持不变。", { name: targetName })}
            </p>
          </div>
          <button className="icon-btn" data-tip={t("关闭")} onClick={onCancel}>
            <X size={14} strokeWidth={2.2} />
          </button>
        </div>

        <div className="dlg-body">
          <div className="sp-toolbar">
            <label className="sp-search">
              <Search size={13} strokeWidth={2.2} />
              <input
                value={q}
                placeholder={t("按标题 / 工作区筛选")}
                onChange={(e) => setQ(e.target.value)}
              />
            </label>
            <button className="btn btn-ghost" onClick={toggleAll}>
              {allPicked ? t("取消全选") : t("全选本页")}
            </button>
            <button className="btn btn-ghost" onClick={() => setPicked(new Set())}>
              {t("清空")}
            </button>
          </div>

          <div className="sp-list">
            {list.length === 0 && <p className="sp-empty">{t("没有可复制的会话")}</p>}
            {list.map((s) => (
              <label key={s.id} className={`sp-row${picked.has(s.id) ? " on" : ""}`}>
                <input type="checkbox" checked={picked.has(s.id)} onChange={() => toggle(s.id)} />
                <span className="sp-title" title={s.title || s.id}>
                  {s.title || t("(无标题)")}
                </span>
                <span className="sp-meta">
                  {s.cwd && (
                    <span className="sp-cwd" title={s.cwd}>
                      <FolderOpen size={11} strokeWidth={2} />
                      {s.cwd.split(/[\\/]/).filter(Boolean).slice(-1)[0]}
                    </span>
                  )}
                  {fmtTime(s.updatedAt) && <span className="mono">{fmtTime(s.updatedAt)}</span>}
                  {s.hasBody && <span className="chip">{fmtSize(s.bytes)}</span>}
                </span>
              </label>
            ))}
          </div>
        </div>

        <div className="dlg-foot">
          <span className="sp-summary">
            {t("已选 {n} / {total} 个会话", { n: picked.size, total: sessions.length })}
            {totalBytes > 0 && <span className="mono"> · {fmtSize(totalBytes)}</span>}
          </span>
          <button className="btn btn-ghost" onClick={onCancel}>
            {t("取消")}
          </button>
          <button className="btn btn-primary" onClick={() => onConfirm([...picked])}>
            <Check size={13} strokeWidth={2.4} />
            {t("开始切换")}
          </button>
        </div>
      </div>
    </div>,
    document.body,
  );
}
