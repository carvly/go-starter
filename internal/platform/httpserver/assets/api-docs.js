// 把 Redoc 输出的 mermaid 代码块渲染成图。Redoc v3 把 ```mermaid 输出为 <pre data-language="mermaid">，
// 只做高亮；正文是虚拟化的，切换 tag 或滚动时 <pre> 会卸载、重新挂载，甚至复用同一节点换内容。
// Mermaid 加载失败时整个模块不执行，代码块和文字步骤照常可读。
import mermaid from 'https://cdn.jsdelivr.net/npm/mermaid@11.12.0/dist/mermaid.esm.min.mjs';

const PRE = 'pre[data-language="mermaid"]';
const SOURCE = 'data-api-docs-source';
const FAILED = 'data-api-docs-failed';

const style = document.createElement('style');
style.textContent =
  `${PRE}[${SOURCE}]:not([${FAILED}]){display:none!important}` +
  '.api-docs-mermaid{overflow-x:auto;margin:16px 0;padding:16px;background:#f8f9fb;border-radius:4px}' +
  '.redoc.dark .api-docs-mermaid{background:rgba(255,255,255,.04)}' +
  '.api-docs-mermaid svg{display:block;height:auto}';
document.head.appendChild(style);

function hash(text) {
  let h = 0x811c9dc5;
  for (let i = 0; i < text.length; i++) {
    h ^= text.charCodeAt(i);
    h = Math.imul(h, 0x01000193);
  }
  return (h >>> 0).toString(16);
}

// Redoc v3 在根节点 div.redoc 上用 light / dark 类表示明暗：初始跟随系统，切换按钮只改这个类。
function theme() {
  return document.querySelector('div.redoc')?.classList.contains('dark') ? 'dark' : 'default';
}

// 标记记录图源和主题：React 复用节点换了图源，或切换了明暗，都按未处理重新渲染。
function key(current, pre) {
  return hash(`${current}\n${pre.textContent}`);
}

let counter = 0;
let initialized = '';

async function scan() {
  const current = theme();
  if (current !== initialized) {
    // Redoc v3 的正文栏只有 450px 左右：消息文字折行、收窄参与者间距，图的自然宽度才放得下。
    mermaid.initialize({
      startOnLoad: false,
      securityLevel: 'strict',
      theme: current,
      suppressErrorRendering: true,
      sequence: { wrap: true, width: 130, actorMargin: 10 },
    });
    initialized = current;
  }
  const pres = [...document.querySelectorAll(PRE)].map((pre) => ({ pre, id: key(current, pre) }));
  const unmark = (pre) => {
    pre.removeAttribute(SOURCE);
    pre.removeAttribute(FAILED);
  };
  // 标记作废的 <pre> 重新渲染，旧图在下面按孤儿清掉。
  for (const { pre, id } of pres) {
    if (pre.hasAttribute(SOURCE) && pre.getAttribute(SOURCE) !== id) unmark(pre);
  }
  // React 只卸载了 <pre> 而没卸载父节点时，旧图会留下；重新挂载后不清掉就会出现两张。
  for (const div of document.querySelectorAll('div.api-docs-mermaid')) {
    const prev = div.previousElementSibling;
    if (!prev || !prev.matches(PRE) || prev.hasAttribute(FAILED) || prev.getAttribute(SOURCE) !== div.dataset.source) {
      div.remove();
    }
  }
  // 已渲染的 <pre> 一直隐藏：它后面的图不见了（被当作孤儿清掉，或被 React 移走）就重新渲染，否则图和源码都看不到。
  for (const { pre, id } of pres) {
    if (!pre.hasAttribute(SOURCE) || pre.hasAttribute(FAILED)) continue;
    const next = pre.nextElementSibling;
    if (!next || !next.matches('div.api-docs-mermaid') || next.dataset.source !== id) unmark(pre);
  }
  for (const { pre, id } of pres) {
    if (!pre.isConnected || pre.hasAttribute(SOURCE)) continue;
    counter += 1;
    try {
      const { svg } = await mermaid.render(`api-docs-mermaid-${counter}`, pre.textContent);
      // 渲染期间换了图源或主题：丢弃结果，DOM 变化已经安排了下一轮扫描。
      if (!pre.isConnected || key(theme(), pre) !== id) continue;
      const div = document.createElement('div');
      div.className = 'api-docs-mermaid';
      div.dataset.source = id;
      div.innerHTML = svg;
      // Mermaid 输出 width="100%"，会随容器无限缩小。按原始宽度显示，放不下时最多缩到 75%，再窄就横向滚动，字不会小到看不清。
      const el = div.querySelector('svg');
      const width = el?.viewBox?.baseVal?.width;
      if (width) {
        el.style.width = `${width}px`;
        el.style.maxWidth = '100%';
        el.style.minWidth = `${Math.round(width * 0.75)}px`;
      }
      pre.after(div);
      pre.setAttribute(SOURCE, id);
    } catch (err) {
      pre.setAttribute(SOURCE, id);
      pre.setAttribute(FAILED, '');
      console.error('mermaid 渲染失败', err);
    }
  }
}

let running = false;
let again = false;
let timer = 0;

async function run() {
  if (running) {
    again = true;
    return;
  }
  running = true;
  try {
    do {
      again = false;
      await scan();
    } while (again);
  } finally {
    running = false;
  }
}

let themeRoot = null;
const themeObserver = new MutationObserver(schedule);

function schedule() {
  // 根节点由 Redoc 创建，可能晚于本脚本；切换明暗只改它的 class，正文不一定有 DOM 变化。
  const root = document.querySelector('div.redoc');
  if (root && root !== themeRoot) {
    themeObserver.disconnect();
    themeObserver.observe(root, { attributes: true, attributeFilter: ['class'] });
    themeRoot = root;
  }
  clearTimeout(timer);
  timer = setTimeout(run, 50);
}

new MutationObserver(schedule).observe(document.body, { childList: true, subtree: true, characterData: true });
// Mermaid 加载完成时 Redoc 往往已渲染完、之后不再有 DOM 变化，只靠 observer 首屏的图不会渲染。
schedule();
