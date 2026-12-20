import { t } from "./i18n";

/**
 * 路由 → 页面标题（顶栏左侧显示）。
 * 与侧边栏菜单共用同一套名称，避免两处各写一份。
 */
export const PAGE_TITLES: Record<string, string> = {
  "/": "控制台",
  "/accounts": "账号管理",
  "/tokens": "Token 消耗",
  "/client-tokens": "客户端消耗",
  "/keys": "API 密钥",
  "/chat": "聊天测试",
  "/agents": "智能体接入",
  "/ferry": "免费额度",
  "/plugins": "插件中心",
  "/skills": "技能市场",
  "/prompts": "提效指令库",
  "/logs": "日志查看",
  "/settings": "设置",
};

export function pageTitle(pathname: string): string {
  return t(PAGE_TITLES[pathname] ?? "控制台");
}
