// ============================================================
// 页面布局骨架
// ------------------------------------------------------------
// 所有功能页共用同一套结构，保证视觉与交互节奏一致：
//   PageShell   页面容器（标题在顶栏，页内只放内容）
//   PageNote    页首说明条（替代原来堆在标题下的一串 <p>）
//   SectionCard 标准卡片：卡头（图标 + 标题 + 说明 + 右侧操作）+ 卡身
//   CardGrid    响应式卡片网格（多张并列的卡片统一用它）
//   Field       表单字段（标签在上、控件在中、提示在下）
//   Notice      说明/警示条
//   SettingRow  设置项行（左标题说明 + 右控件）
// ============================================================
import type { ReactNode } from "react";
import { Info, TriangleAlert, CircleCheck, CircleX } from "lucide-react";

/** 页面容器 */
export function PageShell({ children, className = "" }: { children: ReactNode; className?: string }) {
  return <section className={`page ${className}`}>{children}</section>;
}

/** 页首说明条：把原来堆在标题下面的多段说明收进一条 */
export function PageNote({ children, kind = "info" }: { children: ReactNode; kind?: "info" | "warn" | "ok" | "err" }) {
  const Ico = kind === "warn" ? TriangleAlert : kind === "ok" ? CircleCheck : kind === "err" ? CircleX : Info;
  return (
    <div className={`pk-note pk-note-${kind}`}>
      <Ico size={14} strokeWidth={2} />
      <div>{children}</div>
    </div>
  );
}

/**
 * 页首卡：说明 + 操作（+ 筛选）合成一张卡
 * ------------------------------------------------------------
 * 之前是「说明条」和「右对齐悬空的按钮行」两块，既割裂又在宽屏上右侧拥挤、
 * 左侧大片空白；这里统一成一张卡：
 *   第一行  左侧说明文字，右侧操作按钮
 *   第二行  筛选区（分段控件 / 搜索框），带分隔线
 */
export function PageHeader({
  note,
  actions,
  filters,
  kind = "info",
  icon,
  className = "",
}: {
  note?: ReactNode;
  actions?: ReactNode;
  filters?: ReactNode;
  kind?: "info" | "warn" | "ok" | "err";
  /** 自定义图标；传 null 表示不显示图标 */
  icon?: ReactNode;
  className?: string;
}) {
  const Def = kind === "warn" ? TriangleAlert : kind === "ok" ? CircleCheck : kind === "err" ? CircleX : Info;
  const Ico = icon === null ? null : (icon ?? <Def size={14} strokeWidth={2} />);
  return (
    <div className={`pk-head ${className}`}>
      {note && (
        <div className="pk-head-note">
          {Ico}
          <div className="pk-head-notex">{note}</div>
        </div>
      )}
      {actions && <div className="pk-head-act">{actions}</div>}
      {filters && <div className="pk-head-filters">{filters}</div>}
    </div>
  );
}

/** 标准卡片 */
export function SectionCard({
  icon,
  title,
  sub,
  actions,
  children,
  className = "",
  bodyClassName = "",
  flat,
}: {
  icon?: ReactNode;
  title?: ReactNode;
  sub?: ReactNode;
  actions?: ReactNode;
  children?: ReactNode;
  className?: string;
  bodyClassName?: string;
  /** 去掉卡身内边距（表格类内容自带边距） */
  flat?: boolean;
}) {
  return (
    <section className={`card pk-card ${className}`}>
      {(title || actions) && (
        <div className="pk-card-h">
          <div className="pk-card-ht">
            {icon && <span className="pk-card-ico">{icon}</span>}
            <div className="pk-card-htx">
              {title && <h3>{title}</h3>}
              {sub && <p className="pk-card-sub">{sub}</p>}
            </div>
          </div>
          {actions && <div className="pk-card-act">{actions}</div>}
        </div>
      )}
      {children !== undefined && (
        <div className={`pk-card-b${flat ? " flat" : ""} ${bodyClassName}`}>{children}</div>
      )}
    </section>
  );
}

/** 卡片网格：多张并列卡片统一用它，宽度自适应 */
export function CardGrid({ children, min = 300, className = "" }: { children: ReactNode; min?: number; className?: string }) {
  return (
    <div className={`pk-grid${className ? " " + className : ""}`} style={{ gridTemplateColumns: `repeat(auto-fill, minmax(${min}px, 1fr))` }}>
      {children}
    </div>
  );
}

/** 表单字段：标签在上、控件在中、提示在下 */
export function Field({ label, hint, children, className = "" }: { label?: ReactNode; hint?: ReactNode; children?: ReactNode; className?: string }) {
  return (
    <label className={`pk-field ${className}`}>
      {label && <span className="pk-label">{label}</span>}
      {children}
      {hint && <span className="pk-hint">{hint}</span>}
    </label>
  );
}

/** 说明/警示条 */
export function Notice({ kind = "info", children, icon }: { kind?: "info" | "warn" | "ok" | "err"; children: ReactNode; icon?: ReactNode }) {
  const Ico =
    icon ??
    (kind === "warn" ? <TriangleAlert size={14} strokeWidth={2} /> :
     kind === "ok" ? <CircleCheck size={14} strokeWidth={2} /> :
     kind === "err" ? <CircleX size={14} strokeWidth={2} /> :
     <Info size={14} strokeWidth={2} />);
  return (
    <div className={`pk-notice pk-notice-${kind}`}>
      <span className="pk-notice-ico">{Ico}</span>
      <span className="pk-notice-tx">{children}</span>
    </div>
  );
}

/** 设置项行：左标题说明、右控件 */
export function SettingRow({ title, desc, children, className = "" }: { title: ReactNode; desc?: ReactNode; children?: ReactNode; className?: string }) {
  return (
    <div className={`pk-row ${className}`}>
      <div className="pk-row-tx">
        <div className="pk-row-title">{title}</div>
        {desc && <div className="pk-row-desc">{desc}</div>}
      </div>
      {children && <div className="pk-row-ctl">{children}</div>}
    </div>
  );
}

/** 工具条容器：筛选/搜索一行的统一外框 */
export function Toolbar({ children, className = "" }: { children: ReactNode; className?: string }) {
  return <div className={`pk-toolbar ${className}`}>{children}</div>;
}

/** 表尾条：左侧计数说明，右侧操作 */
export function TableFoot({ left, children }: { left?: ReactNode; children?: ReactNode }) {
  return (
    <div className="pk-foot">
      {left && <span className="pk-foot-l">{left}</span>}
      <span className="pk-foot-sp" />
      {children}
    </div>
  );
}
