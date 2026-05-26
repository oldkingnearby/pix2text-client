<script>
import {onMount, tick} from "svelte";
import {Events} from "@wailsio/runtime";
import {ClientService} from "../bindings/pix2textclient";

let status = $state({
  appVersion: "0.1.0",
  pythonVersion: "3.12",
  pythonPath: "",
  pythonReady: false,
  pipReady: false,
  pix2textReady: false,
  pix2textStatus: "Stopped",
  pix2textPort: 0,
  hotkey: "Ctrl+Alt+M",
  runtimeRoot: "",
  lastError: "",
  clipboardImageOK: false,
  updateIpnsPath: "",
  updateManifestUrl: "",
});
let task = $state({kind: "就绪", status: "ready", message: "可以开始使用"});
let update = $state({
  currentVersion: "",
  latestVersion: "",
  ipnsPath: "",
  manifestUrl: "",
  releaseUrl: "",
  downloadUrl: "",
  updateAvailable: false,
  error: "",
});
let ocr = $state({text: "", raw: "", imagePath: "", imageDataUrl: "", error: ""});
let convertResult = $state({outputDir: "", markdown: "", log: "", error: ""});
let pdfPath = $state("");
let outputRoot = $state("");
let pdfLanguage = $state("en,ch_sim");
let busy = $state("");
let lastError = $state("");
let logs = $state([]);
let logBox = $state(null);
const isLogWindow = new URLSearchParams(window.location.search).get("view") === "logs";

const runtimeReady = () => status.pythonReady && status.pipReady && status.pix2textReady;
const statusClass = (ready) => ready ? "ok" : "warn";
const taskTone = () => task.status === "error" ? "error" : task.status === "running" ? "running" : "ready";
const serverLabel = () => {
  if (status.pix2textStatus === "Running") return status.pix2textPort ? `运行中:${status.pix2textPort}` : "运行中";
  if (status.pix2textStatus === "Starting") return "启动中";
  return "已停止";
};

onMount(() => {
  refreshStatus();
  ClientService.GetLogs().then((items) => {
    logs = items || [];
  }).catch(() => {});
  Events.On("task:update", (event) => {
    task = event.data;
  });
  Events.On("ocr:result", (event) => {
    ocr = event.data;
    if (ocr.error) {
      lastError = ocr.error;
    }
    refreshStatus();
  });
  Events.On("log:entry", (event) => {
    if (event.data) {
      logs = [...logs, event.data].slice(-300);
    }
  });
});

$effect(() => {
  logs.length;
  if (isLogWindow && logBox) {
    tick().then(() => {
      logBox.scrollTop = logBox.scrollHeight;
    });
  }
});

async function refreshStatus() {
  try {
    status = await ClientService.GetStatus();
    lastError = status.lastError || lastError;
  } catch (error) {
    lastError = messageFrom(error);
  }
}

async function runAction(name, action) {
  busy = name;
  lastError = "";
  try {
    const result = await action();
    await refreshStatus();
    return result;
  } catch (error) {
    lastError = messageFrom(error);
    await refreshStatus();
    return null;
  } finally {
    busy = "";
  }
}

async function ensureRuntime() {
  await runAction("runtime", () => ClientService.EnsureRuntime());
}

async function startServer() {
  await runAction("server", () => ClientService.StartPix2Text());
}

async function checkUpdate() {
  const result = await runAction("update", () => ClientService.CheckForUpdate());
  if (result) {
    update = result;
  }
}

async function openUpdate() {
  const url = update.releaseUrl || update.downloadUrl || status.updateManifestUrl;
  await runAction("openUpdate", () => ClientService.OpenUpdateURL(url));
}

async function recognizeClipboard() {
  const result = await runAction("ocr", () => ClientService.RecognizeClipboardImage());
  if (result) {
    ocr = result;
  }
}

async function pickPDF() {
  const selected = await runAction("pickPDF", () => ClientService.PickPDF());
  if (selected) {
    pdfPath = selected;
  }
}

async function pickOutputFolder() {
  const selected = await runAction("pickFolder", () => ClientService.PickOutputFolder());
  if (selected) {
    outputRoot = selected;
  }
}

async function convertPDF() {
  const result = await runAction("pdf", () => ClientService.ConvertPDF(pdfPath.trim(), outputRoot.trim(), pdfLanguage));
  if (result) {
    convertResult = result;
  }
}

function clearOutputFolder() {
  outputRoot = "";
}

async function clearLogs() {
  try {
    logs = await ClientService.ClearLogs();
  } catch {
    logs = [];
  }
}

function formatLog(entry) {
  const time = entry.time ? new Date(entry.time).toLocaleTimeString("zh-CN", {hour12: false}) : "--:--:--";
  return `[${time}] [${entry.scope || "命令"}] ${entry.line || ""}`;
}

function messageFrom(error) {
  if (!error) return "";
  if (typeof error === "string") return error;
  const message = error.message || JSON.stringify(error);
  return message === "{}" ? "" : message;
}
</script>

{#if isLogWindow}
  <main class="log-app">
    <section class="log-shell">
      <div class="log-header">
        <div>
          <h1>命令日志</h1>
          <p>安装、启动、转换时的命令和输出会显示在这里</p>
        </div>
        <button class="secondary" onclick={clearLogs} disabled={!logs.length}>清空</button>
      </div>
      <pre bind:this={logBox}>{logs.length ? logs.map(formatLog).join("\n") : "暂无命令输出"}</pre>
    </section>
  </main>
{:else}
<main class="app">
  <section class="header">
    <div class="brand">
      <h1>Pix2Text 助手</h1>
      <p>v{status.appVersion || "0.1.0"} · Python {status.pythonVersion} · 快捷键 {status.hotkey}</p>
    </div>

    <div class="status-strip">
      <span class={statusClass(status.pythonReady)}>Python</span>
      <span class={statusClass(status.pipReady)}>pip</span>
      <span class={statusClass(status.pix2textReady)}>Pix2Text</span>
      <span class={status.pix2textStatus === "Running" ? "ok" : "warn"}>{serverLabel()}</span>
    </div>
  </section>

  <section class="actions">
    <button onclick={ensureRuntime} disabled={!!busy}>
      {busy === "runtime" ? "正在修复..." : runtimeReady() ? "检查运行环境" : "安装/修复运行环境"}
    </button>
    <button onclick={startServer} disabled={!!busy}>{busy === "server" ? "正在启动..." : "启动识别服务"}</button>
    <button onclick={checkUpdate} disabled={!!busy}>{busy === "update" ? "正在检查..." : "检查更新"}</button>
    {#if update.updateAvailable}
      <button class="secondary" onclick={openUpdate} disabled={!!busy}>{busy === "openUpdate" ? "正在打开..." : "打开下载页"}</button>
    {/if}
    <button class="primary" onclick={recognizeClipboard} disabled={!!busy}>
      {busy === "ocr" ? "正在识别..." : "识别剪贴板图片"}
    </button>
  </section>

  <section class={`notice ${taskTone()}`}>
    <span>{task.kind}</span>
    <strong>{task.message}</strong>
  </section>

  {#if lastError}
    <section class="error-box">{lastError}</section>
  {/if}

  <section class="workspace">
    <section class="panel ocr-panel">
      <div class="panel-title">
        <div>
          <h2>公式识别</h2>
          <p>{status.clipboardImageOK ? "剪贴板中有图片" : "剪贴板中没有图片"}</p>
        </div>
        <button class="small primary" onclick={recognizeClipboard} disabled={!!busy}>
          {busy === "ocr" ? "识别中" : "立即识别"}
        </button>
      </div>

      <div class="ocr-grid">
        <div class="preview">
          {#if ocr.imageDataUrl}
            <img src={ocr.imageDataUrl} alt="剪贴板图片" />
          {:else}
            <div class="empty">等待剪贴板图片</div>
          {/if}
        </div>
        <textarea readonly spellcheck="false" bind:value={ocr.text} placeholder="识别出的 Markdown/LaTeX 会显示在这里"></textarea>
      </div>

      {#if ocr.imagePath}
        <div class="path-line">{ocr.imagePath}</div>
      {/if}
    </section>

    <section class="panel pdf-panel">
      <div class="panel-title">
        <div>
          <h2>PDF 转 Markdown</h2>
          <p>{convertResult.markdown ? "转换完成" : "等待文件"}</p>
        </div>
      </div>

      <div class="pdf-fields">
        <label>
          <span>PDF 文件</span>
          <div class="field-row">
            <input bind:value={pdfPath} placeholder="选择或粘贴 PDF 路径" />
            <button onclick={pickPDF} disabled={!!busy}>选择</button>
          </div>
        </label>

        <label>
          <span>输出目录</span>
          <div class="field-row">
            <input bind:value={outputRoot} placeholder="留空时输出到原 PDF 所在目录" />
            <button onclick={pickOutputFolder} disabled={!!busy}>选择</button>
            <button class="secondary" onclick={clearOutputFolder} disabled={!!busy || !outputRoot}>清空</button>
          </div>
        </label>

        <label>
          <span>语言</span>
          <select bind:value={pdfLanguage} disabled={!!busy}>
            <option value="en,ch_sim">中英文</option>
            <option value="en">英文</option>
            <option value="ch_sim">中文</option>
          </select>
        </label>

        <button class="primary convert" onclick={convertPDF} disabled={!!busy || !pdfPath.trim()}>
          {busy === "pdf" ? "正在转换..." : "转换 PDF"}
        </button>
      </div>

      {#if convertResult.markdown}
        <div class="result">
          <span>Markdown 文件</span>
          <strong>{convertResult.markdown}</strong>
        </div>
      {/if}
      {#if convertResult.outputDir}
        <div class="result">
          <span>结果目录</span>
          <strong>{convertResult.outputDir}</strong>
        </div>
      {/if}
    </section>
  </section>

  <section class="runtime-path">
    <span>运行环境</span>
    <strong>{status.runtimeRoot || status.pythonPath}</strong>
  </section>
</main>
{/if}

<style>
  :global(*) {
    box-sizing: border-box;
  }

  :global(:root) {
    color-scheme: light;
    user-select: auto;
    -webkit-user-select: auto;
  }

  :global(html),
  :global(body) {
    margin: 0;
    min-width: 900px;
    min-height: 640px;
    width: 100%;
    height: 100%;
    overflow: hidden;
    color: #17212f;
    background: #f4f7fb;
    font-family: Inter, "Segoe UI", "Microsoft YaHei UI", "Microsoft YaHei", sans-serif;
    text-align: left;
  }

  :global(#app) {
    width: 100vw;
    height: 100vh;
    max-width: none;
    margin: 0;
    padding: 0;
    text-align: left;
  }

  button,
  input,
  select,
  textarea {
    font: inherit;
  }

  .app {
    display: grid;
    grid-template-areas:
      "header"
      "actions"
      "notice"
      "error"
      "workspace"
      "runtime";
    grid-template-rows: auto auto auto auto minmax(0, 1fr) auto;
    gap: 14px;
    height: 100vh;
    padding: 18px 22px;
  }

  .header,
  .actions,
  .notice,
  .error-box,
  .workspace,
  .runtime-path {
    width: min(1380px, 100%);
    margin: 0 auto;
  }

  .header {
    grid-area: header;
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 18px;
    min-height: 58px;
  }

  h1,
  h2,
  p {
    margin: 0;
  }

  h1 {
    font-size: 26px;
    line-height: 34px;
    font-weight: 750;
    letter-spacing: 0;
  }

  h2 {
    font-size: 17px;
    line-height: 24px;
    font-weight: 720;
    letter-spacing: 0;
  }

  p,
  label span,
  .path-line,
  .result span,
  .runtime-path span {
    color: #66758a;
    font-size: 13px;
    line-height: 20px;
  }

  .brand {
    display: grid;
    gap: 3px;
  }

  .status-strip,
  .actions,
  .field-row {
    display: flex;
    align-items: center;
    gap: 10px;
    flex-wrap: wrap;
  }

  .status-strip span {
    min-width: 78px;
    height: 34px;
    padding: 0 11px;
    display: inline-flex;
    align-items: center;
    justify-content: center;
    border: 1px solid #d8e0eb;
    border-radius: 8px;
    font-size: 12px;
    font-weight: 700;
    white-space: nowrap;
    background: #ffffff;
  }

  .ok {
    color: #0b6b52;
    border-color: #a9e3d0 !important;
    background: #eafaf4 !important;
  }

  .warn {
    color: #94620d;
    border-color: #f0d6a1 !important;
    background: #fff8e8 !important;
  }

  .actions {
    grid-area: actions;
    min-height: 42px;
  }

  .actions button {
    min-width: 124px;
  }

  .actions .primary {
    min-width: 148px;
  }

  button {
    min-width: 92px;
    height: 38px;
    padding: 0 14px;
    border: 1px solid #c9d4e3;
    border-radius: 8px;
    color: #1c2a3a;
    background: #ffffff;
    cursor: pointer;
    white-space: nowrap;
    transition: background 120ms ease, border-color 120ms ease, transform 120ms ease;
  }

  button:hover:not(:disabled) {
    border-color: #91a7bf;
    background: #f8fbff;
  }

  button:active:not(:disabled) {
    transform: translateY(1px);
  }

  button:disabled {
    cursor: default;
    opacity: 0.55;
  }

  .primary {
    color: #ffffff;
    border-color: #1976a3;
    background: #1976a3;
    font-weight: 700;
  }

  .primary:hover:not(:disabled) {
    border-color: #155f82;
    background: #155f82;
  }

  .secondary {
    color: #526176;
    background: #f7f9fc;
  }

  .small {
    min-width: 78px;
    height: 34px;
  }

  .notice,
  .error-box {
    display: flex;
    align-items: center;
    gap: 12px;
    min-height: 42px;
    padding: 10px 12px;
    border: 1px solid #d8e0eb;
    border-radius: 8px;
    background: #ffffff;
  }

  .notice {
    grid-area: notice;
  }

  .error-box {
    grid-area: error;
  }

  .notice span {
    min-width: 68px;
    color: #697a90;
    font-size: 12px;
    font-weight: 700;
  }

  .notice strong {
    min-width: 0;
    color: #27364a;
    font-size: 13px;
    line-height: 20px;
    word-break: break-word;
  }

  .notice.running {
    border-color: #90cbe4;
    background: #f0f9fd;
  }

  .notice.error,
  .error-box {
    color: #9e2424;
    border-color: #efb2b2;
    background: #fff5f5;
  }

  .workspace {
    grid-area: workspace;
    display: grid;
    grid-template-rows: minmax(0, 1fr) auto;
    gap: 14px;
    min-height: 0;
  }

  .panel {
    min-width: 0;
    min-height: 0;
    border: 1px solid #d8e0eb;
    border-radius: 8px;
    background: #ffffff;
    overflow: hidden;
  }

  .panel-title {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 12px;
    min-height: 62px;
    padding: 12px 14px;
    border-bottom: 1px solid #e3e9f2;
  }

  .ocr-panel {
    display: grid;
    grid-template-rows: auto 1fr auto;
  }

  .ocr-grid {
    display: grid;
    grid-template-columns: minmax(260px, 0.9fr) minmax(320px, 1.1fr);
    gap: 12px;
    min-height: 0;
    padding: 12px;
  }

  .preview,
  textarea {
    min-height: 0;
    height: 100%;
    border: 1px solid #d8e0eb;
    border-radius: 8px;
    background: #f8fafc;
  }

  .preview {
    display: grid;
    place-items: center;
    overflow: auto;
  }

  .preview img {
    max-width: 100%;
    max-height: 100%;
    object-fit: contain;
  }

  .empty {
    color: #7a8ba2;
    font-size: 14px;
  }

  textarea {
    width: 100%;
    resize: none;
    padding: 12px;
    color: #17212f;
    line-height: 20px;
    outline: none;
  }

  textarea::placeholder,
  input::placeholder {
    color: #8a96a6;
  }

  .path-line {
    padding: 0 12px 12px;
    word-break: break-all;
  }

  .pdf-panel {
    display: grid;
    grid-template-rows: auto auto auto;
    min-height: 0;
    padding-bottom: 0;
  }

  label {
    display: grid;
    gap: 7px;
    padding: 13px 14px 0;
  }

  .pdf-fields {
    display: grid;
    grid-template-columns: minmax(260px, 1.25fr) minmax(260px, 1.25fr) minmax(120px, 0.45fr) auto;
    gap: 12px;
    align-items: end;
    padding: 12px 14px 14px;
  }

  .pdf-fields label {
    min-width: 0;
    padding: 0;
  }

  input,
  select {
    min-width: 0;
    flex: 1 1 220px;
    height: 38px;
    padding: 0 11px;
    border: 1px solid #d8e0eb;
    border-radius: 8px;
    color: #17212f;
    background: #ffffff;
    outline: none;
  }

  input:focus,
  select:focus,
  textarea:focus {
    border-color: #1976a3;
    box-shadow: 0 0 0 3px rgba(25, 118, 163, 0.12);
  }

  .convert {
    width: auto;
    margin: 0;
    align-self: end;
  }

  .result {
    display: grid;
    gap: 5px;
    margin: 12px 14px 0;
    padding: 10px;
    border: 1px solid #d8e0eb;
    border-radius: 8px;
    background: #f8fafc;
  }

  .result strong,
  .runtime-path strong {
    min-width: 0;
    color: #24344a;
    font-size: 13px;
    line-height: 20px;
    word-break: break-all;
  }

  .runtime-path {
    grid-area: runtime;
    display: flex;
    align-items: center;
    gap: 10px;
    min-height: 28px;
  }

  .log-app {
    position: fixed;
    inset: 0;
    width: 100vw;
    height: 100vh;
    padding: 0;
    background: #f4f7fb;
  }

  .log-shell {
    display: grid;
    grid-template-rows: auto minmax(0, 1fr);
    width: 100%;
    height: 100%;
    border: 0;
    border-radius: 0;
    background: #ffffff;
    overflow: hidden;
  }

  .log-header {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 16px;
    min-height: 76px;
    padding: 14px 22px;
    border-bottom: 1px solid #e3e9f2;
  }

  .log-header h1 {
    font-size: 22px;
    line-height: 30px;
  }

  .log-shell pre {
    min-height: 0;
    margin: 0;
    padding: 14px 18px;
    overflow: auto;
    color: #dbe8ff;
    background: #111a26;
    font: 12px/19px Consolas, "Cascadia Mono", "Microsoft YaHei UI", monospace;
    text-align: left;
    white-space: pre-wrap;
    word-break: break-word;
    user-select: text;
    -webkit-user-select: text;
    cursor: text;
  }

  @media (max-width: 760px) {
    :global(body) {
      min-width: 0;
      overflow: hidden;
    }

    .app {
      height: 100vh;
      min-height: 0;
    }

    .header,
    .workspace,
    .ocr-grid,
    .pdf-fields {
      grid-template-columns: 1fr;
    }

    .header {
      display: grid;
    }

    .preview,
    textarea {
      min-height: 260px;
    }
  }
</style>
