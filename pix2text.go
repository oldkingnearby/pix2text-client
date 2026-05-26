package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

type Pix2TextRunner struct {
	runtime *PythonRuntime
	mu      sync.Mutex
	cmd     *exec.Cmd
	port    int
	status  string
	logf    func(scope, line string)
}

var ocrHTTPClient = &http.Client{Timeout: 5 * time.Minute}
var readyHTTPClient = &http.Client{Timeout: 800 * time.Millisecond}

type liveLogBuffer struct {
	mu    sync.Mutex
	lines []string
}

func (b *liveLogBuffer) add(line string) {
	b.mu.Lock()
	b.lines = append(b.lines, line)
	b.mu.Unlock()
}

func (b *liveLogBuffer) text() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return strings.Join(b.lines, "\n")
}

func NewPix2TextRunner(runtime *PythonRuntime) *Pix2TextRunner {
	return &Pix2TextRunner{runtime: runtime, status: "Stopped"}
}

func (p *Pix2TextRunner) SetLogger(logf func(scope, line string)) {
	p.logf = logf
}

func (p *Pix2TextRunner) Status() (string, int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.status == "Running" && p.port > 0 && !p.isReady(p.port) {
		p.status = "Stopped"
		p.port = 0
		p.cmd = nil
	}
	return p.status, p.port
}

func (p *Pix2TextRunner) Start(preferredPort int) error {
	p.mu.Lock()
	if p.status == "Running" && p.port > 0 && p.isReady(p.port) {
		p.mu.Unlock()
		return nil
	}
	p.status = "Starting"
	p.mu.Unlock()

	var lastErr error
	for attempt := 1; attempt <= 4; attempt++ {
		if attempt > 1 {
			p.log("Pix2Text服务", fmt.Sprintf("正在第 %d 次重试启动服务", attempt))
		}
		if err := p.runtime.EnsurePix2Text(); err != nil {
			p.setStopped()
			return err
		}
		py, err := p.runtime.PythonPath()
		if err != nil {
			p.setStopped()
			return err
		}
		port, err := findAvailablePort(preferredPort)
		if err != nil {
			p.setStopped()
			return err
		}

		cmd, done, logs, err := p.startServerProcess(py, port)
		if err != nil {
			p.setStopped()
			if module := missingModuleFromText(err.Error()); module != "" {
				if installErr := p.runtime.InstallMissingModule(module); installErr != nil {
					return installErr
				}
				lastErr = err
				continue
			}
			return err
		}

		deadline := time.Now().Add(5 * time.Minute)
		for time.Now().Before(deadline) {
			if p.isReady(port) {
				p.mu.Lock()
				p.cmd = cmd
				p.port = port
				p.status = "Running"
				p.mu.Unlock()
				go func() {
					<-done
					p.setStopped()
				}()
				return nil
			}
			select {
			case err := <-done:
				output := logs.text()
				p.setStopped()
				if err == nil {
					err = fmt.Errorf("Pix2Text 服务已退出")
				}
				lastErr = fmt.Errorf("%w\n%s", err, output)
				if module := missingModuleFromText(output); module != "" {
					if installErr := p.runtime.InstallMissingModule(module); installErr != nil {
						return installErr
					}
					continue
				}
				return fmt.Errorf("Pix2Text 服务启动失败: %w\n%s", err, output)
			default:
			}
			time.Sleep(800 * time.Millisecond)
		}

		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		output := logs.text()
		p.setStopped()
		if module := missingModuleFromText(output); module != "" {
			if installErr := p.runtime.InstallMissingModule(module); installErr != nil {
				return installErr
			}
			lastErr = fmt.Errorf("Pix2Text 服务启动超时\n%s", output)
			continue
		}
		return fmt.Errorf("Pix2Text 服务启动超时\n%s", output)
	}
	p.setStopped()
	if lastErr != nil {
		return lastErr
	}
	return fmt.Errorf("Pix2Text 服务启动失败")
}

func (p *Pix2TextRunner) Stop() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.cmd != nil && p.cmd.Process != nil {
		_ = p.cmd.Process.Kill()
	}
	p.cmd = nil
	p.port = 0
	p.status = "Stopped"
	return nil
}

func (p *Pix2TextRunner) startServerProcess(py string, port int) (*exec.Cmd, <-chan error, *liveLogBuffer, error) {
	args := []string{"-m", "pix2text.cli", "serve", "-l", "en,ch_sim", "-H", "127.0.0.1", "-p", strconv.Itoa(port)}
	p.log("Pix2Text服务", "> "+quoteCommand(py, args))
	cmd := hiddenCommand(py, args...)
	cmd.Dir = appDataDir()
	cmd.Env = append(os.Environ(), "PYTHONUTF8=1", "PYTHONIOENCODING=utf-8")
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, nil, nil, err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return nil, nil, nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, nil, nil, err
	}

	logs := &liveLogBuffer{}
	go p.drainPipe("Pix2Text服务", stdout, logs)
	go p.drainPipe("Pix2Text服务", stderr, logs)
	done := make(chan error, 1)
	go func() {
		done <- cmd.Wait()
	}()
	return cmd, done, logs, nil
}

func (p *Pix2TextRunner) RecognizeImage(imagePath string) (raw string, text string, err error) {
	status, port := p.Status()
	if status != "Running" || port == 0 {
		return "", "", fmt.Errorf("pix2text server is not running")
	}

	body := &bytes.Buffer{}
	writer := multipart.NewWriter(body)
	part, err := writer.CreateFormFile("image", filepath.Base(imagePath))
	if err != nil {
		return "", "", err
	}
	file, err := os.Open(imagePath)
	if err != nil {
		return "", "", err
	}
	if _, err = io.Copy(part, file); err != nil {
		file.Close()
		return "", "", err
	}
	file.Close()

	_ = writer.WriteField("file_type", "text_formula")
	_ = writer.WriteField("resized_shape", "768")
	_ = writer.WriteField("return_text", "true")
	_ = writer.WriteField("embed_sep", " $, $ ")
	_ = writer.WriteField("isolated_sep", "\n$$\n,\n$$\n")
	_ = writer.Close()

	req, err := http.NewRequest("POST", fmt.Sprintf("http://127.0.0.1:%d/pix2text", port), body)
	if err != nil {
		return "", "", err
	}
	req.Header.Set("Content-Type", writer.FormDataContentType())
	resp, err := ocrHTTPClient.Do(req)
	if err != nil {
		return "", "", err
	}
	defer resp.Body.Close()
	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", "", err
	}
	raw = string(respBody)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return raw, "", fmt.Errorf("pix2text returned %s", resp.Status)
	}
	return raw, extractText(raw), nil
}

func (p *Pix2TextRunner) ConvertPDF(pdfPath string, outputRoot string, languages string) (ConvertResult, error) {
	return p.ConvertPDFContext(context.Background(), pdfPath, outputRoot, languages)
}

// ConvertPDFContext 与 ConvertPDF 行为一致，但在 ctx 取消时会立刻杀掉 pix2text 子进程。
func (p *Pix2TextRunner) ConvertPDFContext(ctx context.Context, pdfPath string, outputRoot string, languages string) (ConvertResult, error) {
	if err := p.runtime.EnsurePix2Text(); err != nil {
		return ConvertResult{}, err
	}
	py, err := p.runtime.PythonPath()
	if err != nil {
		return ConvertResult{}, err
	}

	absPDF, err := filepath.Abs(pdfPath)
	if err != nil {
		return ConvertResult{}, err
	}
	base := strings.TrimSuffix(filepath.Base(absPDF), filepath.Ext(absPDF))
	var outDir string
	if strings.TrimSpace(outputRoot) == "" {
		outDir = filepath.Join(filepath.Dir(absPDF), base)
	} else {
		outDir = filepath.Join(outputRoot, base)
	}
	if err := os.MkdirAll(outDir, 0755); err != nil {
		return ConvertResult{}, err
	}

	args := []string{"-m", "pix2text.cli", "predict", "-l", normalizeLanguages(languages), "--file-type", "pdf", "-i", absPDF, "-o", outDir, "--log-level", "INFO"}
	logText, err := runCommandWithLogContext(ctx, "PDF转换", p.logf, appDataDir(), py, args...)
	md := filepath.Join(outDir, "output.md")
	if _, statErr := os.Stat(md); statErr == nil {
		named := filepath.Join(outDir, base+".md")
		if content, readErr := os.ReadFile(md); readErr == nil {
			_ = os.WriteFile(named, []byte(cleanPix2TextLatex(string(content))), 0644)
			md = named
		}
	}
	result := ConvertResult{OutputDir: outDir, Markdown: md, Log: logText}
	if err != nil {
		p.log("PDF转换", "退出错误: "+err.Error())
		return result, fmt.Errorf("p2t predict failed: %w\n%s", err, logText)
	}
	return result, nil
}

func normalizeLanguages(languages string) string {
	switch strings.TrimSpace(languages) {
	case "en", "ch_sim", "en,ch_sim":
		return strings.TrimSpace(languages)
	default:
		return "en,ch_sim"
	}
}

func (p *Pix2TextRunner) log(scope, line string) {
	if p.logf != nil {
		p.logf(scope, line)
	}
}

func (p *Pix2TextRunner) setStopped() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.cmd = nil
	p.port = 0
	p.status = "Stopped"
}

func (p *Pix2TextRunner) isReady(port int) bool {
	resp, err := readyHTTPClient.Get(fmt.Sprintf("http://127.0.0.1:%d", port))
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return false
	}
	var payload struct {
		Message string `json:"message"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return false
	}
	return payload.Message == "Welcome to Pix2Text Server!"
}

func findAvailablePort(start int) (int, error) {
	if start <= 0 {
		start = 18898
	}
	for port := start; port < 65535; port++ {
		l, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
		if err == nil {
			_ = l.Close()
			return port, nil
		}
	}
	return 0, fmt.Errorf("no available port")
}

func (p *Pix2TextRunner) drainPipe(scope string, r io.Reader, capture *liveLogBuffer) {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scanner.Scan() {
		line := scanner.Text()
		if capture != nil {
			capture.add(line)
		}
		p.log(scope, line)
	}
}

func extractText(raw string) string {
	var data any
	if err := json.Unmarshal([]byte(raw), &data); err != nil {
		return raw
	}
	if text := findText(data); text != "" {
		return text
	}
	return raw
}

func findText(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case []any:
		var parts []string
		for _, item := range t {
			if s := findText(item); s != "" {
				parts = append(parts, s)
			}
		}
		return strings.Join(parts, "\n")
	case map[string]any:
		for _, key := range []string{"results", "result", "text", "markdown", "data", "value"} {
			if item, ok := t[key]; ok {
				if s := findText(item); s != "" {
					return s
				}
			}
		}
	}
	return ""
}

func cleanOCRText(text string) string {
	return strings.TrimSpace(cleanPix2TextLatex(text))
}

func cleanPix2TextLatex(text string) string {
	replacer := strings.NewReplacer(
		`\boldmath`, ``,
		`\normalfont`, ``,
		`\scriptsize`, ``,
		`\tiny`, ``,
		`\mathbfit`, `\mathbf`,
		`\mathtm`, `\mathtt`,
		`\textle`, `\le`,
	)
	return replacer.Replace(text)
}
