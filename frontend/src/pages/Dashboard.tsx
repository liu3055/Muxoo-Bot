import { useCallback, useEffect, useMemo, useState } from "react";
import { Activity, Coins, KeyRound, Power, RefreshCw, ScrollText, TimerReset, Users, Zap } from "lucide-react";
import { gatewayApi, logsApi, statsApi, systemApi } from "../services/api";
import { broadcastRefresh, errText, useAsync } from "../hooks/useAsync";
import { EVENT, onEvent } from "../services/events";
import { toast } from "../components/common/Feedback";
import { EmptyBlock, ErrorBlock, LoadingBlock } from "../components/common/StateBlock";
import type { Dashboard as DashboardData, GatewayStatus, SystemInfo, TaskLog } from "../types";
import { useT } from "../i18n";

const RANGES = [
  { days: 7, label: "近 7 天" },
  { days: 30, label: "近 30 天" },
];

export default function Dashboard() {
  const [days, setDays] = useState(7);
  const [busy, setBusy] = useState(false);
  const t = useT();

  const dash = useAsync<DashboardData>(() => statsApi.dashboard(days), [days]);
  const status = useAsync<GatewayStatus>(() => gatewayApi.status(), []);
  const sys = useAsync<SystemInfo>(() => systemApi.info(), []);
  const tasks = useAsync(() => logsApi.taskLogs({ page: 1, pageSize: 6 }), []);

  const load = useCallback(async () => {
    await Promise.all([dash.reload(), status.reload(), sys.reload(), tasks.reload()]);
  }, [dash.reload, status.reload, sys.reload, tasks.reload]);

  // 30s 自动刷新 + 后端事件即时刷新
  useEffect(() => {
    const timer = setInterval(() => void load(), 30000);
    const onRefresh = () => void load();
    window.addEventListener("app:refresh", onRefresh);
    const offTask = onEvent(EVENT.taskCompleted, () => void load());
    return () => {
      clearInterval(timer);
      window.removeEventListener("app:refresh", onRefresh);
      offTask();
    };
  }, [load]);

  const toggleGateway = async () => {
    const running = status.data?.running;
    setBusy(true);
    try {
      if (running) {
        await gatewayApi.stop();
        toast.info(t("网关已停止"), t("客户端请求将全部失败"));
      } else {
        await gatewayApi.start();
        toast.success(t("网关已启动"), status.data?.listen);
      }
      await status.reload();
      broadcastRefresh();
    } catch (e) {
      toast.error(running ? t("停止失败") : t("启动失败"), errText(e));
    } finally {
      setBusy(false);
    }
  };

  const ov = dash.data?.overview;
  const daily = dash.data?.daily ?? [];
  const hasTraffic = (ov?.requests ?? 0) > 0;

  const onlineRate = ov?.accountsTotal ? Math.round((ov.accountsOnline / ov.accountsTotal) * 100) : 0;

  const poolStats = useMemo(
    () => [
      { name: "在线可用", num: status.data?.poolOnline ?? 0, cls: "var(--green)" },
      { name: "冷却中", num: status.data?.poolCooldown ?? 0, cls: "var(--amber)" },
      { name: "已禁用", num: status.data?.poolDisabled ?? 0, cls: "var(--red)" },
      { name: "Token 过期", num: status.data?.poolExpired ?? 0, cls: "var(--text-2)" },
      { name: "有效期未知", num: status.data?.poolUnknown ?? 0, cls: "var(--text-2)" },
    ],
    [status.data],
  );

  return (
    <section className="page page-dash">
      {status.error && <ErrorBlock message={status.error} onRetry={() => void status.reload()} />}

      {/* ---- 第一行：主卡 + 两张统计卡 + 快捷操作 ---- */}
      <div className="dash-row dash-row-1">
        <div className="dash-hero">
          <span className="hero-badge">
            <span className="d" /> {status.data?.running ? t("正在使用") : t("已停止")}
          </span>
          <h2 className="hero-title">{t("Muxoo-Bot 账号池网关")}</h2>
          <p className="hero-sub">
            {t("账号池 {n} 个 · 在线 {m} 个 · 今日 {r} 次请求", {
              n: ov?.accountsTotal ?? 0,
              m: ov?.accountsOnline ?? 0,
              r: ov?.todayRequests ?? 0,
            })}
          </p>
          <div className="hero-progress">
            <i style={{ width: `${onlineRate}%` }} />
          </div>
          <p className="hero-meta">
            {status.data?.running ? t("网关已运行 {u}", { u: status.data.uptime }) : t("网关未运行，点击右侧按钮启动")}
          </p>
          <div className="hero-actions">
            <button className="hero-btn" onClick={() => void load()}>
              <RefreshCw size={13} strokeWidth={2.2} /> {t("刷新")}
            </button>
            <button className="hero-btn solid" disabled={busy} onClick={() => void toggleGateway()}>
              <Power size={13} strokeWidth={2.2} /> {status.data?.running ? t("停止网关") : t("启动网关")}
            </button>
          </div>
        </div>

        <div className="dash-stat stat-blue">
          <div className="stat-ico">
            <Users size={16} strokeWidth={2} />
          </div>
          <div className="stat-num">{ov?.accountsOnline ?? 0}</div>
          <div className="stat-label">{t("在线账号")}</div>
          <div className="stat-sub">{t("共 {n} 个", { n: ov?.accountsTotal ?? 0 })}</div>
          <div className="stat-bar">
            <i style={{ width: `${onlineRate}%` }} />
          </div>
        </div>

        <div className="dash-stat stat-green">
          <div className="stat-ico">
            <Coins size={16} strokeWidth={2} />
          </div>
          <div className="stat-num">{(ov?.creditsTotal ?? 0).toLocaleString()}</div>
          <div className="stat-label">{t("账号积分余额")}</div>
          <div className="stat-sub">
            {ov && ov.creditsUnknown > 0 && ov.creditsTotal === 0
              ? t("{n} 个账号暂无余额来源", { n: ov.creditsUnknown })
              : t("近 {d} 天消耗 {k}K", { d: ov?.days ?? 0, k: ((ov?.tokens ?? 0) / 1000).toFixed(0) })}
          </div>
        </div>

        <div className="card dash-quick">
          <div className="card-h">
            <div>
              <h3>{t("快捷操作")}</h3>
            </div>
          </div>
          <div className="card-b">
            <div className="quick-grid">
              <button className="quick-btn" onClick={() => void load()}>
                <RefreshCw size={15} strokeWidth={1.9} />
                <span>{t("刷新数据")}</span>
              </button>
              <button className="quick-btn" disabled={busy} onClick={() => void toggleGateway()}>
                <Power size={15} strokeWidth={1.9} />
                <span>{status.data?.running ? t("停止网关") : t("启动网关")}</span>
              </button>
              <button className="quick-btn" onClick={() => { window.location.hash = "#/accounts"; }}>
                <KeyRound size={15} strokeWidth={1.9} />
                <span>{t("管理密钥")}</span>
              </button>
              <button className="quick-btn" onClick={() => { window.location.hash = "#/logs"; }}>
                <ScrollText size={15} strokeWidth={1.9} />
                <span>{t("查看日志")}</span>
              </button>
            </div>
          </div>
        </div>
      </div>

      {/* ---- 第二行：趋势图 + 账号池健康 + 余额明细 ---- */}
      <div className="dash-row dash-row-2">
        <div className="card dash-chart">
          <div className="card-h">
            <div>
              <h3>{t("近 {d} 天请求活动", { d: days })}</h3>
              <div className="sub">{t("真实请求量与 Token 消耗（无数据的日期按 0 显示）")}</div>
            </div>
            <div className="seg">
              {RANGES.map((r) => (
                <button key={r.days} className={days === r.days ? "on" : ""} onClick={() => setDays(r.days)}>
                  {t(r.label)}
                </button>
              ))}
            </div>
          </div>
          <div className="card-b">
            {dash.error ? (
              <ErrorBlock message={dash.error} onRetry={() => void dash.reload()} />
            ) : !dash.settled ? (
              <LoadingBlock />
            ) : !hasTraffic ? (
              <EmptyBlock
                title={t("暂无请求记录")}
                desc={t("网关尚未处理过请求。启动网关后用任意客户端发一次请求，这里会出现真实曲线。")}
              />
            ) : (
              <BarChart points={daily} />
            )}
            <div className="axis-lab">
              {daily.map((p) => (
                <span key={p.date}>{p.date}</span>
              ))}
            </div>
          </div>
        </div>

        <div className="dash-stat stat-green tall">
          <div className="stat-ico">
            <Activity size={16} strokeWidth={2} />
          </div>
          <div className="stat-label big">{t("账号池状态健康")}</div>
          <div className="health-list">
            {poolStats.map((s) => (
              <div className="health-row" key={s.name}>
                <span className="d" style={{ background: s.cls }} />
                <span className="n">{t(s.name)}</span>
                <span className="v" style={{ color: s.cls }}>
                  {s.num}
                </span>
              </div>
            ))}
          </div>
          {(status.data?.poolExpired ?? 0) > 0 && (
            <div className="stat-warn">
              {t("{n} 个账号令牌已过期，请重新授权", { n: status.data?.poolExpired ?? 0 })}
            </div>
          )}
        </div>

        <div className="dash-stat stat-purple tall">
          <div className="stat-ico">
            <Zap size={16} strokeWidth={2} />
          </div>
          <div className="stat-label big">{t("账户余额")}</div>
          <div className="balance-line">
            <span>{t("积分")}</span>
            <b>{(ov?.creditsTotal ?? 0).toLocaleString()}</b>
          </div>
          <div className="balance-line">
            <span>{t("今日 Token")}</span>
            <b>{(ov?.todayTokens ?? 0).toLocaleString()}</b>
          </div>
          <div className="balance-line">
            <span>{t("平均延迟")}</span>
            <b>{status.data ? `${(status.data.avgLatency ?? 0).toFixed(0)} ms` : "—"}</b>
          </div>
        </div>
      </div>

      {/* ---- 第三行：最近活动 + 运行时指标 ---- */}
      <div className="dash-row dash-row-3">
        <div className="card">
          <div className="card-h">
            <div>
              <h3>{t("最近活动")}</h3>
              <div className="sub">{t("任务流水（跟随 task:completed 事件实时刷新）")}</div>
            </div>
            <a className="btn btn-soft sm" href="#/logs">
              {t("查看全部")}
            </a>
          </div>
          <div className="card-b">
            {tasks.error ? (
              <ErrorBlock message={tasks.error} />
            ) : !tasks.settled ? (
              <LoadingBlock />
            ) : (tasks.data?.items?.length ?? 0) === 0 ? (
              <EmptyBlock title={t("暂无任务记录")} desc={t("定时任务或手动触发后会在这里留下真实执行结果。")} />
            ) : (
              (tasks.data?.items ?? []).map((e, i) => <TaskRow key={e.id} log={e} index={i} />)
            )}
          </div>
        </div>

        <div className="card">
          <div className="card-h">
            <div>
              <h3>{t("系统健康")}</h3>
              <div className="sub">
                {status.data?.running ? t("网关已运行 {u}", { u: status.data.uptime }) : t("网关未运行")}
                {sys.data ? t(" · 进程已运行 {p}", { p: sys.data.processUptime }) : ""}
              </div>
            </div>
          </div>
          <div className="card-b">
            {[
              { k: "成功率", v: `${(status.data?.successRate ?? 0).toFixed(1)}%`, pct: status.data?.successRate ?? 0, c: "var(--green)" },
              { k: "错误请求", v: t("{n} 次", { n: status.data?.errors ?? 0 }), pct: status.data?.requests ? ((status.data.errors / status.data.requests) * 100) : 0, c: "var(--red)" },
              { k: "平均延迟", v: `${(status.data?.avgLatency ?? 0).toFixed(0)} ms`, pct: Math.min(100, (status.data?.avgLatency ?? 0) / 30), c: "var(--blue)" },
              { k: "P90 延迟", v: `${(status.data?.p90 ?? 0).toFixed(0)} ms`, pct: Math.min(100, (status.data?.p90 ?? 0) / 50), c: "var(--primary)" },
              { k: "在途请求", v: String(status.data?.inflight ?? 0), pct: Math.min(100, (status.data?.inflight ?? 0) * 10), c: "var(--accent)" },
              { k: "内存占用", v: sys.data ? `${sys.data.memoryAlloc.toFixed(1)} MB` : "—", pct: sys.data ? Math.min(100, (sys.data.memoryAlloc / 256) * 100) : 0, c: "var(--green)" },
            ].map((r) => (
              <div className="field" key={r.k} style={{ marginBottom: 12 }}>
                <div style={{ display: "flex", justifyContent: "space-between", fontSize: 12, color: "var(--text-2)", marginBottom: 6 }}>
                  <span>{t(r.k)}</span>
                  <b style={{ color: "var(--text-1)" }}>{r.v}</b>
                </div>
                <div className="quota">
                  <div className="qb" style={{ height: 7 }}>
                    <i style={{ width: `${Math.max(0, Math.min(100, r.pct))}%`, background: r.c }} />
                  </div>
                </div>
              </div>
            ))}
            <div className="muted" style={{ fontSize: 11.5, display: "flex", alignItems: "center", gap: 6 }}>
              <TimerReset size={12} strokeWidth={2} />
              {t("全部指标为运行时真实采样（内存 / 协程 / 延迟分位）")}
            </div>
          </div>
        </div>
      </div>
    </section>
  );
}

function TaskRow({ log, index }: { log: TaskLog; index: number }) {
  const color = log.status === "success" ? "var(--green)" : log.status === "failed" ? "var(--red)" : "var(--amber)";
  const label = log.type === "checkin" ? "每日签到" : log.type === "travel" ? "猫猫旅行" : "token 保活";
  const state = log.status === "success" ? "成功" : log.status === "failed" ? "失败" : "跳过";
  const t = useT();
  return (
    <div className="tl-item in" style={{ animationDelay: `${index * 40}ms` }}>
      <span className="tl-dot" style={{ background: color }} />
      <div>
        <div className="t">
          {t(label)} · {log.uid}{" "}
          <span className={`badge ${log.status === "success" ? "b-green" : log.status === "failed" ? "b-red" : "b-amber"}`} style={{ marginLeft: 6 }}>
            <span className="d" />
            {t(state)}
          </span>
        </div>
        <div className="m">{log.message}</div>
        <time>
          {log.time} · {log.trigger === "manual" ? t("手动") : t("排程")} · {log.duration.toFixed(0)}ms
        </time>
      </div>
    </div>
  );
}

/** 柱状图：请求量为主、Token 为辅，数据全部来自后端聚合 */
function BarChart({ points }: { points: { date: string; requests: number; tokens: number }[] }) {
  const maxReq = Math.max(1, ...points.map((p) => p.requests));
  const maxTok = Math.max(1, ...points.map((p) => p.tokens));
  return (
    <div className="bar-chart">
      {points.map((p) => (
        <div className="bar-col" key={p.date}>
          <div className="bar-pair">
            <i className="bar-req" style={{ height: `${(p.requests / maxReq) * 100}%` }} title={`${p.requests}`} />
            <i className="bar-tok" style={{ height: `${(p.tokens / maxTok) * 100}%` }} title={`${p.tokens}`} />
          </div>
        </div>
      ))}
    </div>
  );
}
