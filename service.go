package main

import (
	"context"
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
)

const (
	DefaultPythonVersion = "3.12.10"
	DefaultHotkeyLabel   = "Ctrl+Alt+M"
)

type RuntimeStatus struct {
	AppVersion       string `json:"appVersion"`
	PythonVersion    string `json:"pythonVersion"`
	PythonPath       string `json:"pythonPath"`
	PythonReady      bool   `json:"pythonReady"`
	PipReady         bool   `json:"pipReady"`
	Pix2TextReady    bool   `json:"pix2textReady"`
	Pix2TextStatus   string `json:"pix2textStatus"`
	Pix2TextPort     int    `json:"pix2textPort"`
	Hotkey           string `json:"hotkey"`
	RuntimeRoot      string `json:"runtimeRoot"`
	LastError        string `json:"lastError"`
	ClipboardImageOK bool   `json:"clipboardImageOK"`
	UpdateBaseURL    string `json:"updateBaseUrl"`
}

type OCRResult struct {
	Text         string `json:"text"`
	Raw          string `json:"raw"`
	ImagePath    string `json:"imagePath"`
	ImageDataURL string `json:"imageDataUrl"`
	Error        string `json:"error"`
}

type ConvertResult struct {
	OutputDir string `json:"outputDir"`
	Markdown  string `json:"markdown"`
	Log       string `json:"log"`
	Error     string `json:"error"`
}

type TaskUpdate struct {
	Kind    string `json:"kind"`
	Status  string `json:"status"`
	Message string `json:"message"`
}

type CommandLog struct {
	Time  string `json:"time"`
	Scope string `json:"scope"`
	Line  string `json:"line"`
}

type BatchItem struct {
	PDF       string `json:"pdf"`
	Name      string `json:"name"`
	Status    string `json:"status"`
	OutputDir string `json:"outputDir"`
	Markdown  string `json:"markdown"`
	Error     string `json:"error"`
}

type BatchStatus struct {
	Running    bool        `json:"running"`
	Canceled   bool        `json:"canceled"`
	Items      []BatchItem `json:"items"`
	Current    int         `json:"current"`
	Total      int         `json:"total"`
	Done       int         `json:"done"`
	Failed     int         `json:"failed"`
	Skipped    int         `json:"skipped"`
	Languages  string      `json:"languages"`
	OutputRoot string      `json:"outputRoot"`
	Message    string      `json:"message"`
}

type ClientService struct {
	ctx          context.Context
	runtime      *PythonRuntime
	p2t          *Pix2TextRunner
	window       application.Window
	logWindow    application.Window
	batchWindow  application.Window
	mu           sync.Mutex
	hotkeyStop   func()
	lastError    string
	logs         []CommandLog
	clipMu       sync.Mutex
	clipCachedOK bool
	clipCachedAt time.Time
	batchMu      sync.Mutex
	batchState   BatchStatus
	batchCancel  context.CancelFunc
}

func NewClientService() *ClientService {
	runtime := NewPythonRuntime(DefaultPythonVersion)
	service := &ClientService{
		runtime: runtime,
		p2t:     NewPix2TextRunner(runtime),
	}
	runtime.SetLogger(service.addLog)
	service.p2t.SetLogger(service.addLog)
	return service
}

func (s *ClientService) ServiceStartup(ctx context.Context, options application.ServiceOptions) error {
	s.ctx = ctx
	stop, err := RegisterClipboardHotkey(DefaultHotkeyLabel, func() {
		go s.RecognizeClipboardImage()
	})
	if err != nil {
		s.setError(err)
		return nil
	}
	s.hotkeyStop = stop
	go s.checkForUpdateOnStartup()
	return nil
}

func (s *ClientService) ServiceShutdown() error {
	s.Shutdown()
	return nil
}

func (s *ClientService) Shutdown() {
	s.mu.Lock()
	stop := s.hotkeyStop
	s.hotkeyStop = nil
	s.mu.Unlock()
	if stop != nil {
		stop()
	}
	_ = s.p2t.Stop()
}

func (s *ClientService) setMainWindow(window application.Window) {
	s.mu.Lock()
	s.window = window
	s.mu.Unlock()
}

func (s *ClientService) setLogWindow(window application.Window) {
	s.mu.Lock()
	s.logWindow = window
	s.mu.Unlock()
}

func (s *ClientService) setBatchWindow(window application.Window) {
	s.mu.Lock()
	s.batchWindow = window
	s.mu.Unlock()
}

// OpenLogWindow 让前端可以直接拉起命令日志窗口。
func (s *ClientService) OpenLogWindow() {
	s.mu.Lock()
	window := s.logWindow
	s.mu.Unlock()
	if window == nil {
		return
	}
	window.Show().Focus()
}

// OpenBatchWindow 让前端可以直接拉起批量转换窗口。
func (s *ClientService) OpenBatchWindow() {
	s.mu.Lock()
	window := s.batchWindow
	s.mu.Unlock()
	if window == nil {
		return
	}
	window.Show().Focus()
}

func (s *ClientService) GetStatus() RuntimeStatus {
	pyPath, _ := s.runtime.PythonPath()
	p2tStatus, port := s.p2t.Status()
	s.mu.Lock()
	lastError := s.lastError
	s.mu.Unlock()
	return RuntimeStatus{
		AppVersion:       AppVersion,
		PythonVersion:    DefaultPythonVersion,
		PythonPath:       pyPath,
		PythonReady:      s.runtime.IsPythonReady(),
		PipReady:         s.runtime.IsPipReady(),
		Pix2TextReady:    s.runtime.IsPix2TextReadyQuick(),
		Pix2TextStatus:   p2tStatus,
		Pix2TextPort:     port,
		Hotkey:           DefaultHotkeyLabel,
		RuntimeRoot:      filepath.Dir(filepath.Dir(pyPath)),
		LastError:        lastError,
		ClipboardImageOK: s.clipboardImageCached(),
		UpdateBaseURL:    UpdateBaseURL,
	}
}

// clipboardImageCached 在短时间窗口内复用上一次 PowerShell 检测结果，
// 避免前端每次 refreshStatus 都触发 PowerShell 启动。
func (s *ClientService) clipboardImageCached() bool {
	s.clipMu.Lock()
	if time.Since(s.clipCachedAt) < 1500*time.Millisecond {
		ok := s.clipCachedOK
		s.clipMu.Unlock()
		return ok
	}
	s.clipMu.Unlock()

	ok, _ := ClipboardContainsImage()
	s.clipMu.Lock()
	s.clipCachedOK = ok
	s.clipCachedAt = time.Now()
	s.clipMu.Unlock()
	return ok
}

func (s *ClientService) GetLogs() []CommandLog {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]CommandLog, len(s.logs))
	copy(out, s.logs)
	return out
}

func (s *ClientService) ClearLogs() []CommandLog {
	s.mu.Lock()
	s.logs = nil
	s.mu.Unlock()
	return s.GetLogs()
}

func (s *ClientService) EnsureRuntime() (RuntimeStatus, error) {
	if s.runtime.IsPythonReady() {
		s.emit("运行环境", "running", "已检测到 Python，继续校验 pip / Pix2Text...")
	} else {
		s.emit("运行环境", "running", "未检测到 Python，正在下载并安装 Python（首次较慢，详见命令日志）...")
	}
	if err := s.runtime.EnsurePython(); err != nil {
		s.setError(err)
		s.emit("运行环境", "error", err.Error())
		return s.GetStatus(), err
	}
	s.emit("运行环境", "running", "正在初始化 pip...")
	if err := s.runtime.EnsurePip(); err != nil {
		s.setError(err)
		s.emit("运行环境", "error", err.Error())
		return s.GetStatus(), err
	}
	s.emit("运行环境", "running", "正在校验 / 安装 Pix2Text 及依赖...")
	if err := s.runtime.EnsurePix2Text(); err != nil {
		s.setError(err)
		s.emit("运行环境", "error", err.Error())
		return s.GetStatus(), err
	}
	s.emit("运行环境", "ready", "运行环境已就绪")
	return s.GetStatus(), nil
}

func (s *ClientService) StartPix2Text() (RuntimeStatus, error) {
	if status, port := s.p2t.Status(); status == "Running" && port > 0 {
		s.emit("服务", "ready", fmt.Sprintf("Pix2Text 服务运行中:%d", port))
		return s.GetStatus(), nil
	}
	s.emit("服务", "running", "正在启动 Pix2Text 服务...")
	if err := s.p2t.Start(18898); err != nil {
		s.setError(err)
		s.emit("服务", "error", err.Error())
		return s.GetStatus(), err
	}
	s.emit("服务", "ready", "Pix2Text 服务已启动")
	return s.GetStatus(), nil
}

func (s *ClientService) StopPix2Text() (RuntimeStatus, error) {
	err := s.p2t.Stop()
	if err != nil {
		s.setError(err)
	}
	return s.GetStatus(), err
}

func (s *ClientService) RecognizeClipboardImage() (OCRResult, error) {
	s.emit("公式识别", "running", "正在读取剪贴板图片...")
	s.showMainWindow()
	if _, err := s.StartPix2Text(); err != nil {
		result := OCRResult{Error: err.Error()}
		s.emitOCR(result)
		return result, err
	}

	imagePath, err := SaveClipboardImageToTemp()
	if err != nil {
		result := OCRResult{Error: err.Error()}
		s.setError(err)
		s.emitOCR(result)
		return result, err
	}

	s.emit("公式识别", "running", "正在识别公式...")
	raw, text, err := s.p2t.RecognizeImage(imagePath)
	result := OCRResult{
		Text:         cleanOCRText(text),
		Raw:          raw,
		ImagePath:    imagePath,
		ImageDataURL: imageDataURL(imagePath),
	}
	if err != nil {
		result.Error = err.Error()
		s.setError(err)
	}
	if result.Text != "" {
		if app := application.Get(); app != nil {
			app.Clipboard.SetText(result.Text)
		}
	}
	s.emitOCR(result)
	if err != nil {
		return result, err
	}
	s.emit("公式识别", "ready", "识别结果已复制到剪贴板")
	return result, nil
}

func (s *ClientService) ConvertPDF(pdfPath string, outputRoot string, languages string) (ConvertResult, error) {
	if pdfPath == "" {
		err := fmt.Errorf("请选择 PDF 文件")
		return ConvertResult{Error: err.Error()}, err
	}
	s.emit("PDF 转换", "running", "正在转换 PDF...")
	if _, err := s.EnsureRuntime(); err != nil {
		return ConvertResult{Error: err.Error()}, err
	}
	result, err := s.p2t.ConvertPDF(pdfPath, outputRoot, languages)
	if err != nil {
		result.Error = err.Error()
		s.setError(err)
		s.emit("PDF 转换", "error", err.Error())
		return result, err
	}
	s.emit("PDF 转换", "ready", "PDF 转换完成")
	return result, nil
}

func (s *ClientService) PickPDF() (string, error) {
	out, err := application.Get().Dialog.OpenFile().
		SetTitle("选择 PDF 文件").
		AddFilter("PDF", "*.pdf").
		PromptForSingleSelection()
	return out, ignoreDialogCancel(err)
}

// PickPDFs 弹出多选对话框，让用户一次性挑多个 PDF。
func (s *ClientService) PickPDFs() ([]string, error) {
	out, err := application.Get().Dialog.OpenFile().
		SetTitle("选择 PDF 文件（可多选）").
		AddFilter("PDF", "*.pdf").
		PromptForMultipleSelection()
	return out, ignoreDialogCancel(err)
}

func (s *ClientService) PickOutputFolder() (string, error) {
	out, err := application.Get().Dialog.OpenFile().
		CanChooseDirectories(true).
		CanChooseFiles(false).
		SetTitle("选择输出文件夹").
		PromptForSingleSelection()
	return out, ignoreDialogCancel(err)
}

// ignoreDialogCancel 把"用户取消对话框"这种正常情况转成 nil error，
// 避免前端把它当成需要展示的错误。
func ignoreDialogCancel(err error) error {
	if err == nil {
		return nil
	}
	msg := strings.ToLower(err.Error())
	if strings.Contains(msg, "cancel") {
		return nil
	}
	return err
}

func (s *ClientService) emit(kind, status, message string) {
	app := application.Get()
	if app == nil {
		return
	}
	app.Event.Emit("task:update", TaskUpdate{Kind: kind, Status: status, Message: message})
}

func (s *ClientService) emitOCR(result OCRResult) {
	app := application.Get()
	if app == nil {
		return
	}
	app.Event.Emit("ocr:result", result)
}

func (s *ClientService) addLog(scope, line string) {
	entry := CommandLog{
		Time:  time.Now().Format(time.RFC3339),
		Scope: scope,
		Line:  line,
	}
	s.mu.Lock()
	s.logs = append(s.logs, entry)
	if len(s.logs) > 800 {
		s.logs = s.logs[len(s.logs)-800:]
	}
	s.mu.Unlock()
	app := application.Get()
	if app != nil {
		app.Event.Emit("log:entry", entry)
	}
}

func (s *ClientService) setError(err error) {
	if err == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lastError = err.Error()
}

func (s *ClientService) showMainWindow() {
	s.mu.Lock()
	window := s.window
	s.mu.Unlock()
	if window == nil {
		return
	}
	window.Show().Focus()
}

func imageDataURL(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(data)
}

// GetBatchStatus 返回当前批量任务的快照，供前端打开窗口时初始化状态。
func (s *ClientService) GetBatchStatus() BatchStatus {
	s.batchMu.Lock()
	defer s.batchMu.Unlock()
	return s.cloneBatchStateLocked()
}

// StartBatchConvert 启动一个批量转换任务。如果已有任务在运行则报错。
func (s *ClientService) StartBatchConvert(pdfs []string, outputRoot string, languages string) (BatchStatus, error) {
	cleaned := make([]string, 0, len(pdfs))
	for _, p := range pdfs {
		p = strings.TrimSpace(p)
		if p != "" {
			cleaned = append(cleaned, p)
		}
	}
	if len(cleaned) == 0 {
		err := fmt.Errorf("请至少选择一个 PDF 文件")
		return s.GetBatchStatus(), err
	}

	s.batchMu.Lock()
	if s.batchState.Running {
		state := s.cloneBatchStateLocked()
		s.batchMu.Unlock()
		return state, fmt.Errorf("已经有批量任务在运行")
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.batchCancel = cancel
	items := make([]BatchItem, len(cleaned))
	for i, p := range cleaned {
		items[i] = BatchItem{
			PDF:    p,
			Name:   filepath.Base(p),
			Status: "pending",
		}
	}
	s.batchState = BatchStatus{
		Running:    true,
		Items:      items,
		Current:    0,
		Total:      len(items),
		Languages:  languages,
		OutputRoot: outputRoot,
		Message:    "等待开始...",
	}
	state := s.cloneBatchStateLocked()
	s.batchMu.Unlock()

	s.emitBatch(state)
	go s.runBatch(ctx, outputRoot, languages)
	return state, nil
}

// CancelBatch 中断正在运行的批量任务。已经完成的条目不受影响。
func (s *ClientService) CancelBatch() BatchStatus {
	s.batchMu.Lock()
	cancel := s.batchCancel
	if s.batchState.Running {
		s.batchState.Canceled = true
		s.batchState.Message = "正在中断..."
	}
	state := s.cloneBatchStateLocked()
	s.batchMu.Unlock()
	if cancel != nil {
		cancel()
	}
	s.emitBatch(state)
	return state
}

func (s *ClientService) runBatch(ctx context.Context, outputRoot string, languages string) {
	defer func() {
		s.batchMu.Lock()
		s.batchState.Running = false
		s.batchCancel = nil
		if s.batchState.Canceled {
			s.batchState.Message = fmt.Sprintf("批量任务已中断（完成 %d / 失败 %d / 跳过 %d，共 %d 个）",
				s.batchState.Done, s.batchState.Failed, s.batchState.Skipped, s.batchState.Total)
		} else {
			s.batchState.Message = fmt.Sprintf("批量任务完成（成功 %d / 失败 %d，共 %d 个）",
				s.batchState.Done, s.batchState.Failed, s.batchState.Total)
		}
		state := s.cloneBatchStateLocked()
		s.batchMu.Unlock()
		s.emitBatch(state)
		s.addLog("批量转换", state.Message)
	}()

	s.batchMu.Lock()
	s.batchState.Message = "正在检查运行环境..."
	state := s.cloneBatchStateLocked()
	s.batchMu.Unlock()
	s.emitBatch(state)

	if err := s.runtime.EnsurePix2Text(); err != nil {
		s.batchMu.Lock()
		s.batchState.Message = "运行环境准备失败: " + err.Error()
		// 把所有 pending 标记为 error
		for i := range s.batchState.Items {
			if s.batchState.Items[i].Status == "pending" {
				s.batchState.Items[i].Status = "error"
				s.batchState.Items[i].Error = err.Error()
				s.batchState.Failed++
			}
		}
		state := s.cloneBatchStateLocked()
		s.batchMu.Unlock()
		s.emitBatch(state)
		return
	}

	for i := 0; ; i++ {
		s.batchMu.Lock()
		if i >= len(s.batchState.Items) {
			s.batchMu.Unlock()
			return
		}
		canceled := s.batchState.Canceled
		pdf := s.batchState.Items[i].PDF
		if canceled {
			// 把剩余 pending 项标记为跳过
			for j := i; j < len(s.batchState.Items); j++ {
				if s.batchState.Items[j].Status == "pending" {
					s.batchState.Items[j].Status = "skipped"
					s.batchState.Skipped++
				}
			}
			state := s.cloneBatchStateLocked()
			s.batchMu.Unlock()
			s.emitBatch(state)
			return
		}
		s.batchState.Current = i
		s.batchState.Items[i].Status = "running"
		s.batchState.Message = fmt.Sprintf("(%d/%d) 正在转换 %s", i+1, len(s.batchState.Items), filepath.Base(pdf))
		state := s.cloneBatchStateLocked()
		s.batchMu.Unlock()
		s.emitBatch(state)
		s.addLog("批量转换", state.Message)

		result, err := s.p2t.ConvertPDFContext(ctx, pdf, outputRoot, languages)

		s.batchMu.Lock()
		// ctx.Err() != nil 说明是用户中断导致的失败
		if ctx.Err() != nil {
			s.batchState.Items[i].Status = "canceled"
			s.batchState.Items[i].Error = "用户中断"
			s.batchState.Items[i].OutputDir = result.OutputDir
			s.batchState.Items[i].Markdown = result.Markdown
			s.batchState.Skipped++
			// 剩余的也标记跳过
			for j := i + 1; j < len(s.batchState.Items); j++ {
				if s.batchState.Items[j].Status == "pending" {
					s.batchState.Items[j].Status = "skipped"
					s.batchState.Skipped++
				}
			}
			state := s.cloneBatchStateLocked()
			s.batchMu.Unlock()
			s.emitBatch(state)
			return
		}
		s.batchState.Items[i].OutputDir = result.OutputDir
		s.batchState.Items[i].Markdown = result.Markdown
		if err != nil {
			s.batchState.Items[i].Status = "error"
			s.batchState.Items[i].Error = err.Error()
			s.batchState.Failed++
		} else {
			s.batchState.Items[i].Status = "done"
			s.batchState.Done++
		}
		state = s.cloneBatchStateLocked()
		s.batchMu.Unlock()
		s.emitBatch(state)
	}
}

func (s *ClientService) cloneBatchStateLocked() BatchStatus {
	items := make([]BatchItem, len(s.batchState.Items))
	copy(items, s.batchState.Items)
	state := s.batchState
	state.Items = items
	return state
}

func (s *ClientService) emitBatch(state BatchStatus) {
	app := application.Get()
	if app == nil {
		return
	}
	app.Event.Emit("batch:update", state)
}
