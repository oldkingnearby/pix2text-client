package main

import (
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

const pipIndexURL = "https://pypi.tuna.tsinghua.edu.cn/simple"

var modulePackageNames = map[string]string{
	"bs4":       "beautifulsoup4",
	"cv2":       "opencv-python",
	"fitz":      "PyMuPDF",
	"multipart": "python-multipart",
	"PIL":       "pillow",
	"sklearn":   "scikit-learn",
	"yaml":      "PyYAML",
}

var pix2textDependencyOwners = map[string]bool{
	"cnocr":          true,
	"cnstd":          true,
	"doclayout-yolo": true,
	"fastapi":        true,
	"optimum":        true,
	"pix2text":       true,
	"pymupdf":        true,
	"starlette":      true,
	"torch":          true,
	"torchvision":    true,
	"transformers":   true,
	"uvicorn":        true,
}

type PythonRuntime struct {
	version string
	logf    func(scope, line string)

	// 模块/解释器探测结果缓存：每次成功后短期内复用，避免 GetStatus 触发大量子进程。
	cacheMu         sync.Mutex
	pythonReady     atomic.Bool
	pythonCheckedAt time.Time
	pipReady        atomic.Bool
	pipCheckedAt    time.Time
	p2tReady        atomic.Bool
	p2tCheckedAt    time.Time
}

// readyCacheTTL 是探测结果的复用窗口；超过这个时间就重新探测一次。
const readyCacheTTL = 30 * time.Second

func NewPythonRuntime(version string) *PythonRuntime {
	return &PythonRuntime{version: version}
}

// invalidateReadyCache 在安装/修复后清空缓存，强制下一次状态查询重新探测。
func (r *PythonRuntime) invalidateReadyCache() {
	r.cacheMu.Lock()
	r.pythonCheckedAt = time.Time{}
	r.pipCheckedAt = time.Time{}
	r.p2tCheckedAt = time.Time{}
	r.pythonReady.Store(false)
	r.pipReady.Store(false)
	r.p2tReady.Store(false)
	r.cacheMu.Unlock()
}

func (r *PythonRuntime) SetLogger(logf func(scope, line string)) {
	r.logf = logf
}

func (r *PythonRuntime) log(scope, line string) {
	if r.logf != nil {
		r.logf(scope, line)
	}
}

func (r *PythonRuntime) PythonPath() (string, error) {
	dir, err := r.installDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "python.exe"), nil
}

func (r *PythonRuntime) ScriptsDir() (string, error) {
	dir, err := r.installDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "Scripts"), nil
}

func (r *PythonRuntime) P2TPath() (string, error) {
	scripts, err := r.ScriptsDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(scripts, "p2t.exe"), nil
}

func (r *PythonRuntime) IsPythonReady() bool {
	r.cacheMu.Lock()
	if r.pythonReady.Load() && time.Since(r.pythonCheckedAt) < readyCacheTTL {
		r.cacheMu.Unlock()
		return true
	}
	r.cacheMu.Unlock()

	ok := r.checkPython()
	r.cacheMu.Lock()
	r.pythonReady.Store(ok)
	r.pythonCheckedAt = time.Now()
	r.cacheMu.Unlock()
	return ok
}

func (r *PythonRuntime) checkPython() bool {
	py, err := r.PythonPath()
	if err != nil {
		return false
	}
	if _, err := os.Stat(py); err != nil {
		return false
	}
	out, err := hiddenCommand(py, "--version").CombinedOutput()
	if err != nil {
		return false
	}
	return strings.Contains(string(out), "Python 3.12")
}

func (r *PythonRuntime) IsPipReady() bool {
	r.cacheMu.Lock()
	if r.pipReady.Load() && time.Since(r.pipCheckedAt) < readyCacheTTL {
		r.cacheMu.Unlock()
		return true
	}
	r.cacheMu.Unlock()

	ok := r.checkPip()
	r.cacheMu.Lock()
	r.pipReady.Store(ok)
	r.pipCheckedAt = time.Now()
	r.cacheMu.Unlock()
	return ok
}

func (r *PythonRuntime) checkPip() bool {
	py, err := r.PythonPath()
	if err != nil {
		return false
	}
	return hiddenCommand(py, "-m", "pip", "--version").Run() == nil
}

func (r *PythonRuntime) IsPix2TextReadyQuick() bool {
	r.cacheMu.Lock()
	if r.p2tReady.Load() && time.Since(r.p2tCheckedAt) < readyCacheTTL {
		r.cacheMu.Unlock()
		return true
	}
	r.cacheMu.Unlock()

	ok := r.checkPix2TextModules()
	r.cacheMu.Lock()
	r.p2tReady.Store(ok)
	r.p2tCheckedAt = time.Now()
	r.cacheMu.Unlock()
	return ok
}

func (r *PythonRuntime) checkPix2TextModules() bool {
	for _, module := range []string{"pix2text", "PIL", "anyio", "fastapi", "multipart", "starlette", "uvicorn"} {
		if !r.IsModuleInstalled(module) {
			return false
		}
	}
	return true
}

func (r *PythonRuntime) IsModuleInstalled(module string) bool {
	py, err := r.PythonPath()
	if err != nil {
		return false
	}
	code := fmt.Sprintf("import importlib.util; raise SystemExit(0 if importlib.util.find_spec(%q) else 1)", module)
	return hiddenCommand(py, "-c", code).Run() == nil
}

func (r *PythonRuntime) EnsurePython() error {
	if r.IsPythonReady() {
		return nil
	}

	dir, err := r.installDir()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dir), 0755); err != nil {
		return err
	}

	r.log("Python安装", "未检测到 Python "+r.version+"，准备下载安装包...")
	installer, err := r.downloadInstaller()
	if err != nil {
		return err
	}

	r.log("Python安装", "正在静默安装 Python 到 "+dir+"（可能需要 1-3 分钟）...")
	args := []string{
		"/quiet",
		"InstallAllUsers=0",
		"PrependPath=0",
		"Include_launcher=0",
		"Include_test=0",
		"Include_pip=1",
		"SimpleInstall=1",
		"TargetDir=" + dir,
	}
	if out, err := r.run("Python安装", installer, args...); err != nil {
		return fmt.Errorf("Python 安装失败: %w\n%s", err, out)
	}

	r.invalidateReadyCache()
	if !r.IsPythonReady() {
		return errors.New("Python 安装完成，但 python.exe 不可用")
	}
	r.log("Python安装", "Python 安装完成")
	return nil
}

func (r *PythonRuntime) EnsurePip() error {
	if !r.IsPythonReady() {
		if err := r.EnsurePython(); err != nil {
			return err
		}
	}
	if r.IsPipReady() {
		return nil
	}
	py, err := r.PythonPath()
	if err != nil {
		return err
	}
	if out, err := r.run("pip", py, "-m", "ensurepip", "--upgrade"); err != nil {
		return fmt.Errorf("pip 初始化失败: %w\n%s", err, out)
	}
	r.invalidateReadyCache()
	if r.IsPipReady() {
		return nil
	}
	return errors.New("pip 初始化完成，但 python -m pip 仍不可用")
}

func (r *PythonRuntime) EnsurePix2Text() error {
	if !r.IsPythonReady() {
		if err := r.EnsurePython(); err != nil {
			return err
		}
	}
	if err := r.EnsurePip(); err != nil {
		return err
	}
	py, err := r.PythonPath()
	if err != nil {
		return err
	}

	if !r.IsPackageInstalled("pix2text") {
		if out, err := r.run("pip", py, "-m", "pip", "install", "--upgrade", "pip", "-i", pipIndexURL); err != nil {
			return fmt.Errorf("pip 升级失败: %w\n%s", err, out)
		}
		if out, err := r.run("pip", py, "-m", "pip", "install", "--upgrade", "pix2text", "-i", pipIndexURL); err != nil {
			return fmt.Errorf("Pix2Text 安装失败: %w\n%s", err, out)
		}
	}

	var lastErr error
	for attempt := 0; attempt < 6; attempt++ {
		if err := r.RepairPix2TextDependencies(); err != nil && r.logf != nil {
			r.logf("依赖修复", "依赖检查未完全通过: "+err.Error())
		}
		if err := r.ValidatePix2Text(); err == nil {
			r.cacheMu.Lock()
			r.p2tReady.Store(true)
			r.p2tCheckedAt = time.Now()
			r.cacheMu.Unlock()
			return nil
		} else {
			lastErr = err
			if module := missingModuleFromText(err.Error()); module != "" {
				if installErr := r.InstallMissingModule(module); installErr != nil {
					return installErr
				}
				continue
			}
		}
		if attempt == 0 {
			if out, err := r.run("pip", py, "-m", "pip", "install", "--upgrade", "pix2text", "-i", pipIndexURL); err != nil {
				return fmt.Errorf("Pix2Text 修复安装失败: %w\n%s", err, out)
			}
			continue
		}
		break
	}
	return lastErr
}

func (r *PythonRuntime) ValidatePix2Text() error {
	py, err := r.PythonPath()
	if err != nil {
		return err
	}
	code := strings.Join([]string{
		"from PIL import Image",
		"from pix2text import Pix2Text",
		"from pix2text.serve import start_server",
		"import anyio, fastapi, starlette, uvicorn",
		"print('Pix2Text import ok')",
	}, "; ")
	out, err := r.run("Pix2Text校验", py, "-c", code)
	if err != nil {
		return fmt.Errorf("Pix2Text 校验失败: %w\n%s", err, out)
	}
	return nil
}

func (r *PythonRuntime) RepairPix2TextDependencies() error {
	py, err := r.PythonPath()
	if err != nil {
		return err
	}
	out, checkErr := r.run("依赖检查", py, "-m", "pip", "check")
	missing := missingPackagesFromPipCheck(out)
	if len(missing) == 0 {
		return checkErr
	}
	packages := make([]string, 0, len(missing))
	for pkg := range missing {
		packages = append(packages, pkg)
	}
	sort.Strings(packages)
	args := append([]string{"-m", "pip", "install", "--upgrade"}, packages...)
	args = append(args, "-i", pipIndexURL)
	if out, err := r.run("依赖修复", py, args...); err != nil {
		return fmt.Errorf("依赖安装失败: %w\n%s", err, out)
	}
	return nil
}

func (r *PythonRuntime) InstallMissingModule(module string) error {
	module = strings.TrimSpace(module)
	if module == "" {
		return nil
	}
	py, err := r.PythonPath()
	if err != nil {
		return err
	}
	pkg := packageNameForModule(module)
	if out, err := r.run("依赖修复", py, "-m", "pip", "install", "--upgrade", pkg, "-i", pipIndexURL); err != nil {
		return fmt.Errorf("安装缺失模块 %s 失败: %w\n%s", module, err, out)
	}
	r.invalidateReadyCache()
	return nil
}

func (r *PythonRuntime) IsPackageInstalled(pkg string) bool {
	if !r.IsPipReady() {
		return false
	}
	py, err := r.PythonPath()
	if err != nil {
		return false
	}
	cmd := hiddenCommand(py, "-m", "pip", "show", pkg)
	return cmd.Run() == nil
}

func (r *PythonRuntime) installDir() (string, error) {
	localAppData := os.Getenv("LOCALAPPDATA")
	if localAppData == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		localAppData = filepath.Join(home, "AppData", "Local")
	}
	return filepath.Join(localAppData, "Programs", "Python", "Python312"), nil
}

func (r *PythonRuntime) downloadInstaller() (string, error) {
	cacheDir := filepath.Join(os.TempDir(), "pix2text-client")
	if err := os.MkdirAll(cacheDir, 0755); err != nil {
		return "", err
	}
	fileName := fmt.Sprintf("python-%s-amd64.exe", r.version)
	dst := filepath.Join(cacheDir, fileName)
	if st, err := os.Stat(dst); err == nil && st.Size() > 0 {
		r.log("Python安装", fmt.Sprintf("复用已缓存的安装包: %s (%.1f MB)", dst, float64(st.Size())/1048576))
		return dst, nil
	}

	// 只用华为云镜像。python.org 在国内常不通，曾经导致首次安装卡住没反馈；
	// 单镜像出问题时用户自己重试就行，再加 fallback 反而拖时间。
	url := fmt.Sprintf("https://mirrors.huaweicloud.com/python/%s/%s", r.version, fileName)
	r.log("Python安装", "正在下载: "+url)
	if err := r.downloadFile(url, dst); err != nil {
		r.log("Python安装", "下载失败: "+err.Error())
		return "", fmt.Errorf("从华为云镜像下载 Python 失败: %w", err)
	}
	return dst, nil
}

// installerHTTPClient 是下载安装包时用的 HTTP 客户端。
// 连接 / TLS / Header 都用短超时，让不通的镜像能快速 fallback；
// 总超时 5 分钟给慢网留余地（~30MB 的安装包在 100KB/s 下也够）。
var installerHTTPClient = &http.Client{
	Timeout: 5 * time.Minute,
	Transport: &http.Transport{
		DialContext: (&net.Dialer{
			Timeout:   10 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 20 * time.Second,
		IdleConnTimeout:       30 * time.Second,
	},
}

func (r *PythonRuntime) downloadFile(url string, dst string) error {
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	// huaweicloud 镜像看到 Go 默认 UA "Go-http-client/1.1" 会直接返回 HTTP 418，
	// 必须伪装成浏览器才放行。
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36")
	resp, err := installerHTTPClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("HTTP %s", resp.Status)
	}
	tmp := dst + ".tmp"
	out, err := os.Create(tmp)
	if err != nil {
		return err
	}
	progress := &downloadProgress{
		total:   resp.ContentLength,
		logf:    r.logf,
		scope:   "Python安装",
		started: time.Now(),
		lastLog: time.Now(),
	}
	if _, err = io.Copy(io.MultiWriter(out, progress), resp.Body); err != nil {
		out.Close()
		os.Remove(tmp)
		return err
	}
	if err = out.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, dst); err != nil {
		return err
	}
	r.log("Python安装", fmt.Sprintf("下载完成: %.1f MB，用时 %s", float64(progress.written)/1048576, time.Since(progress.started).Round(time.Second)))
	return nil
}

// downloadProgress 是个 io.Writer，每隔几秒往日志写一行下载进度。
type downloadProgress struct {
	written int64
	total   int64
	logf    func(scope, line string)
	scope   string
	started time.Time
	lastLog time.Time
}

func (p *downloadProgress) Write(b []byte) (int, error) {
	n := len(b)
	p.written += int64(n)
	if p.logf != nil && time.Since(p.lastLog) >= 2*time.Second {
		elapsed := time.Since(p.started).Seconds()
		speed := float64(p.written) / 1048576 / max(elapsed, 0.001)
		if p.total > 0 {
			pct := float64(p.written) * 100 / float64(p.total)
			p.logf(p.scope, fmt.Sprintf("已下载 %.1f / %.1f MB (%.0f%%) - %.2f MB/s",
				float64(p.written)/1048576, float64(p.total)/1048576, pct, speed))
		} else {
			p.logf(p.scope, fmt.Sprintf("已下载 %.1f MB - %.2f MB/s",
				float64(p.written)/1048576, speed))
		}
		p.lastLog = time.Now()
	}
	return n, nil
}

func (r *PythonRuntime) run(scope string, name string, args ...string) (string, error) {
	return runCommandWithLog(scope, r.logf, "", name, args...)
}

func missingModuleFromText(text string) string {
	patterns := []*regexp.Regexp{
		regexp.MustCompile(`No module named ['"]([^'"]+)['"]`),
		regexp.MustCompile(`ModuleNotFoundError:\s*No module named ['"]([^'"]+)['"]`),
		regexp.MustCompile(`(?i)pip install\s+([a-z0-9_.-]+)`),
		regexp.MustCompile(`(?i)requires ['"]([a-z0-9_.-]+)['"] to be installed`),
	}
	for _, pattern := range patterns {
		if match := pattern.FindStringSubmatch(text); len(match) > 1 {
			return strings.Split(match[1], ".")[0]
		}
	}
	return ""
}

func missingPackagesFromPipCheck(text string) map[string]bool {
	pattern := regexp.MustCompile(`(?im)^([a-z0-9_.-]+)\s+[^\r\n]*?\srequires\s+([a-z0-9_.-]+),\s+which is not installed\.`)
	missing := map[string]bool{}
	for _, match := range pattern.FindAllStringSubmatch(text, -1) {
		owner := strings.ToLower(match[1])
		if pix2textDependencyOwners[owner] {
			missing[packageNameForModule(match[2])] = true
		}
	}
	return missing
}

func packageNameForModule(module string) string {
	module = strings.TrimSpace(module)
	module = strings.Split(module, ".")[0]
	if pkg, ok := modulePackageNames[module]; ok {
		return pkg
	}
	if pkg, ok := modulePackageNames[strings.ToLower(module)]; ok {
		return pkg
	}
	return module
}

func hiddenCommand(name string, args ...string) *exec.Cmd {
	cmd := exec.Command(name, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
	return cmd
}
