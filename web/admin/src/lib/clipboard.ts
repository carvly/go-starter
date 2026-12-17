// copyText 把文字放进剪贴板。navigator.clipboard 只在安全上下文（HTTPS、localhost）里有，后台部署在明文 HTTP 上时没有，
// 这时退回 execCommand("copy")；临时文本框放在当前焦点旁边，弹窗的焦点锁定不会把它挡掉。都不行时返回失败的 Promise。
export function copyText(text: string): Promise<void> {
  if (window.isSecureContext && navigator.clipboard) return navigator.clipboard.writeText(text);
  const area = document.createElement("textarea");
  area.value = text;
  area.setAttribute("readonly", "");
  area.style.position = "fixed";
  area.style.opacity = "0";
  const focused = document.activeElement;
  (focused?.parentElement ?? document.body).appendChild(area);
  area.focus();
  area.select();
  let ok = false;
  try {
    ok = document.execCommand("copy");
  } catch {
    ok = false;
  }
  area.remove();
  if (focused instanceof HTMLElement) focused.focus();
  return ok ? Promise.resolve() : Promise.reject(new Error("浏览器不允许复制"));
}
