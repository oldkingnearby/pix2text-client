package main

import (
	"context"
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
)

const (
	DefaultPythonVersion = "3.12.10"
	DefaultHotkeyLabel   = "Ctrl+Alt+M"
)

type RuntimeStatus struct {
	AppVersion        string `json:"appVersion"`
	PythonVersion     string `json:"pythonVersion"`
	PythonPath        string `json:"pythonPath"`
	PythonReady       bool   `json:"pythonReady"`
	PipReady          bool   `json:"pipReady"`
	Pix2TextReady     bool   `json:"pix2textReady"`
	Pix2TextStatus    string `json:"pix2textStatus"`
	Pix2TextPort      int    `json:"pix2textPort"`
	Hotkey            string `json:"hotkey"`
	RuntimeRoot       string `json:"runtimeRoot"`
	LastError         string `json:"lastError"`
	ClipboardImageOK  bool   `json:"clipboardImageOK"`
	UpdateIPNSPath    string `json:"updateIpnsPath"`
	UpdateManifestURL string `json:"updateManifestUrl"`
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

type ClientService struct {
	ctx        context.Context
	runtime    *PythonRuntime
	p2t        *Pix2TextRunner
	window     application.Window
	mu         sync.Mutex
	hotkeyStop func()
	lastError  string
	logs       []CommandLog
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
	s.window = window
}

func (s *ClientService) GetStatus() RuntimeStatus {
	pyPath, _ := s.runtime.PythonPath()
	p2tStatus, port := s.p2t.Status()
	clipboardOK, _ := ClipboardContainsImage()
	return RuntimeStatus{
		AppVersion:        AppVersion,
		PythonVersion:     DefaultPythonVersion,
		PythonPath:        pyPath,
		PythonReady:       s.runtime.IsPythonReady(),
		PipReady:          s.runtime.IsPipReady(),
		Pix2TextReady:     s.runtime.IsPix2TextReadyQuick(),
		Pix2TextStatus:    p2tStatus,
		Pix2TextPort:      port,
		Hotkey:            DefaultHotkeyLabel,
		RuntimeRoot:       filepath.Dir(filepath.Dir(pyPath)),
		LastError:         s.lastError,
		ClipboardImageOK:  clipboardOK,
		UpdateIPNSPath:    AutoUpdateIPNSPath,
		UpdateManifestURL: AutoUpdateManifestURL,
	}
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
	s.emit("运行环境", "running", "正在检查 Python...")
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
	s.emit("运行环境", "running", "正在检查 Pix2Text...")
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
		application.Get().Clipboard.SetText(result.Text)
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
	return application.Get().Dialog.OpenFile().
		SetTitle("选择 PDF 文件").
		AddFilter("PDF", "*.pdf").
		PromptForSingleSelection()
}

func (s *ClientService) PickOutputFolder() (string, error) {
	return application.Get().Dialog.OpenFile().
		CanChooseDirectories(true).
		CanChooseFiles(false).
		SetTitle("选择输出文件夹").
		PromptForSingleSelection()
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
	if s.window == nil {
		return
	}
	s.window.Show().Focus()
}

func imageDataURL(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(data)
}
