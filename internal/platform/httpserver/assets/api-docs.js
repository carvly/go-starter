// 把 Redoc 输出的 mermaid 代码块渲染成图。Redoc v3 把 ```mermaid 输出为 <code data-language="mermaid">，外面包着带复制按钮的
// 代码块，只做高亮；正文是虚拟化的，切换 tag 或滚动时代码块会卸载、重新挂载，甚至复用同一节点换内容。
// Mermaid 加载失败时整个模块不执行，代码块和文字步骤照常可读。
//
// 脚本运行在 /docs 里一个隐藏的同源 iframe 中（srcdoc，继承页面的 CSP），通过 page 读写文档页的 DOM。Mermaid 画图要反复量
// 文字尺寸，量尺寸的临时元素挂在它自己的 document 下：挂在文档页时，Redoc 样式里的 :has() 让每次插入都重算正文上千个
// 元素的样式，一张图要卡一两秒；iframe 的文档只有这几个临时元素。
import mermaid from 'https://cdn.jsdelivr.net/npm/mermaid@12.4.1/dist/mermaid.esm.min.mjs';

const CODE = 'code[data-language="mermaid"]';
const BLOCK = '[data-component-name="CodeBlock/CodeBlock"]';
const SOURCE = 'data-api-docs-source';
const FAILED = 'data-api-docs-failed';
const page = window.parent.document;

const style = page.createElement('style');
style.textContent =
  `[${SOURCE}]:not([${FAILED}]){display:none!important}` +
  '.api-docs-mermaid{overflow-x:auto;margin:16px 0;padding:16px;background:#f8f9fb;border-radius:4px}' +
  '.redoc.dark .api-docs-mermaid{background:rgba(255,255,255,.04)}' +
  '.api-docs-mermaid svg{display:block;height:auto}';
page.head.appendChild(style);

// 隐藏和插图都以整个代码块（含复制按钮）为单位；结构变了找不到外层时退回 <pre>。
function blockOf(code) {
  return code.closest(BLOCK) ?? code.closest('pre');
}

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
  return page.querySelector('div.redoc')?.classList.contains('dark') ? 'dark' : 'default';
}

// 标记记录图源和主题：React 复用节点换了图源，或切换了明暗，都按未处理重新渲染。
function key(current, code) {
  return hash(`${current}\n${code.textContent}`);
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
      // Mermaid 12 默认外观改成了 neo；场景图沿用 classic，与 Redoc 的版式一致。
      look: 'classic',
      suppressErrorRendering: true,
      sequence: { wrap: true, width: 130, actorMargin: 10 },
    });
    initialized = current;
  }
  const items = [...page.querySelectorAll(CODE)]
    .map((code) => ({ code, block: blockOf(code), id: key(current, code) }))
    .filter(({ block }) => block);
  const unmark = (block) => {
    block.removeAttribute(SOURCE);
    block.removeAttribute(FAILED);
  };
  // 标记作废的代码块重新渲染，旧图在下面按孤儿清掉。
  for (const { block, id } of items) {
    if (block.hasAttribute(SOURCE) && block.getAttribute(SOURCE) !== id) unmark(block);
  }
  // React 只卸载了代码块而没卸载父节点时，旧图会留下；重新挂载后不清掉就会出现两张。
  for (const div of page.querySelectorAll('div.api-docs-mermaid')) {
    const prev = div.previousElementSibling;
    if (!prev || prev.hasAttribute(FAILED) || prev.getAttribute(SOURCE) !== div.dataset.source) {
      div.remove();
    }
  }
  // 已渲染的代码块一直隐藏：它后面的图不见了（被当作孤儿清掉，或被 React 移走）就重新渲染，否则图和源码都看不到。
  for (const { block, id } of items) {
    if (!block.hasAttribute(SOURCE) || block.hasAttribute(FAILED)) continue;
    const next = block.nextElementSibling;
    if (!next || !next.matches('div.api-docs-mermaid') || next.dataset.source !== id) unmark(block);
  }
  for (const { code, block, id } of items) {
    if (!block.isConnected || block.hasAttribute(SOURCE)) continue;
    counter += 1;
    try {
      const { svg } = await mermaid.render(`api-docs-mermaid-${counter}`, code.textContent);
      // 渲染期间换了图源或主题：丢弃结果，DOM 变化已经安排了下一轮扫描。
      if (!block.isConnected || key(theme(), code) !== id) continue;
      const div = page.createElement('div');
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
      block.after(div);
      block.setAttribute(SOURCE, id);
    } catch (err) {
      block.setAttribute(SOURCE, id);
      block.setAttribute(FAILED, '');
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
  const root = page.querySelector('div.redoc');
  if (root && root !== themeRoot) {
    themeObserver.disconnect();
    themeObserver.observe(root, { attributes: true, attributeFilter: ['class'] });
    themeRoot = root;
  }
  clearTimeout(timer);
  timer = setTimeout(run, 50);
}

new MutationObserver(schedule).observe(page.body, { childList: true, subtree: true, characterData: true });
// Mermaid 加载完成时 Redoc 往往已渲染完、之后不再有 DOM 变化，只靠 observer 首屏的图不会渲染。
schedule();
