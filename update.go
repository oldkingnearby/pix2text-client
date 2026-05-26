package main

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
)

const (
	UpdateBaseURL   = "https://hk.oldking.club/ipns/pix2text-client.oldking.club"
	UpdateInstaller = "pix2text-client-amd64-installer.exe"
)

// AppVersion 是应用版本号。发版前请同步更新 build/config.yml 中的 info.version。
// 也可以在构建时通过 -ldflags "-X main.AppVersion=x.y.z" 覆盖。
var AppVersion = "0.2.2"

var updateClient = &http.Client{Timeout: 30 * time.Second}

type UpdateInfo struct {
	CurrentVersion  string `json:"currentVersion"`
	LatestVersion   string `json:"latestVersion"`
	BaseURL         string `json:"baseUrl"`
	VersionURL      string `json:"versionUrl"`
	UpdateAvailable bool   `json:"updateAvailable"`
	Error           string `json:"error"`
}

func (s *ClientService) CheckForUpdate() (UpdateInfo, error) {
	return s.checkForUpdate(false)
}

func (s *ClientService) checkForUpdateOnStartup() {
	time.Sleep(30 * time.Second)
	_, _ = s.checkForUpdate(true)
}

func (s *ClientService) checkForUpdate(silent bool) (UpdateInfo, error) {
	versionURL := UpdateBaseURL + "/version.txt"
	info := UpdateInfo{
		CurrentVersion: AppVersion,
		BaseURL:        UpdateBaseURL,
		VersionURL:     versionURL,
	}

	s.addLog("自动更新", "> GET "+versionURL)

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, versionURL, nil)
	if err != nil {
		info.Error = err.Error()
		return info, err
	}
	req.Header.Set("User-Agent", "pix2text-client/"+AppVersion)
	req.Header.Set("Cache-Control", "no-cache")

	resp, err := updateClient.Do(req)
	if err != nil {
		info.Error = err.Error()
		s.addLog("自动更新", "请求失败: "+err.Error())
		if !silent {
			s.emit("自动更新", "error", err.Error())
		}
		return info, err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		err := fmt.Errorf("更新版本请求失败: HTTP %d", resp.StatusCode)
		info.Error = err.Error()
		s.addLog("自动更新", err.Error())
		if !silent {
			s.emit("自动更新", "error", err.Error())
		}
		return info, err
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, 256))
	if err != nil {
		info.Error = err.Error()
		s.addLog("自动更新", "读取版本号失败: "+err.Error())
		if !silent {
			s.emit("自动更新", "error", err.Error())
		}
		return info, err
	}

	// 防御性处理：远端 version.txt 如果被某些工具写成 UTF-8 with BOM，
	// 单纯 TrimSpace 不会去掉 BOM，会导致版本永远不等于本地。
	info.LatestVersion = strings.TrimSpace(strings.TrimPrefix(string(body), "\ufeff"))
	if info.LatestVersion == "" {
		err := fmt.Errorf("远端 version.txt 为空")
		info.Error = err.Error()
		s.addLog("自动更新", err.Error())
		if !silent {
			s.emit("自动更新", "error", err.Error())
		}
		return info, err
	}

	info.UpdateAvailable = info.LatestVersion != AppVersion
	s.addLog("自动更新", fmt.Sprintf("远端版本 %s，当前 %s", info.LatestVersion, AppVersion))

	// 不论是否有新版本，都把最新 UpdateInfo 推给前端，
	// 让主界面的"立即更新"横幅在自动检查时也能显示。
	s.emitUpdateInfo(info)

	if !info.UpdateAvailable {
		message := fmt.Sprintf("当前已是最新版本 %s", AppVersion)
		if !silent {
			s.emit("自动更新", "ready", message)
		}
		return info, nil
	}

	// 不用 Wails 系统对话框：v3 alpha 在 Windows 下用的是原生 MB_YESNO，
	// 按钮文字是系统固定的英文 Yes/No，自定义 label 既显示不出来、回调也匹配不上。
	// 改成 emit 一个高亮事件，主界面挂个"立即更新"按钮，用户点了直接调 PerformUpdate。
	s.emit("自动更新", "available", fmt.Sprintf("发现新版本 %s（当前 %s），点击「立即更新」开始下载", info.LatestVersion, AppVersion))
	s.showMainWindow()
	return info, nil
}

func (s *ClientService) emitUpdateInfo(info UpdateInfo) {
	app := application.Get()
	if app == nil {
		return
	}
	app.Event.Emit("update:info", info)
}

// PerformUpdate 下载最新安装包并通过延时脚本静默运行，然后退出当前应用。
func (s *ClientService) PerformUpdate() error {
	downloadURL := UpdateBaseURL + "/" + UpdateInstaller
	s.addLog("自动更新", "> GET "+downloadURL)
	s.emit("自动更新", "running", "正在下载安装包...")

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, downloadURL, nil)
	if err != nil {
		s.emit("自动更新", "error", err.Error())
		return err
	}
	req.Header.Set("User-Agent", "pix2text-client/"+AppVersion)

	downloadClient := &http.Client{
		Timeout: 30 * time.Minute,
		Transport: &http.Transport{
			DialContext:           (&net.Dialer{Timeout: 15 * time.Second}).DialContext,
			TLSHandshakeTimeout:   15 * time.Second,
			ResponseHeaderTimeout: 30 * time.Second,
		},
	}
	resp, err := downloadClient.Do(req)
	if err != nil {
		s.addLog("自动更新", "连接失败: "+err.Error())
		s.emit("自动更新", "error", err.Error())
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		err := fmt.Errorf("下载安装包失败: HTTP %d", resp.StatusCode)
		s.addLog("自动更新", err.Error())
		s.emit("自动更新", "error", err.Error())
		return err
	}

	out, err := os.CreateTemp(os.TempDir(), "pix2text-update-*.exe")
	if err != nil {
		s.emit("自动更新", "error", err.Error())
		return err
	}
	tempPath := out.Name()
	s.addLog("自动更新", fmt.Sprintf("保存到 %s（共 %.1f MB）", tempPath, float64(resp.ContentLength)/1048576))

	progress := &downloadProgress{
		total:   resp.ContentLength,
		logf:    s.addLog,
		scope:   "自动更新",
		started: time.Now(),
		lastLog: time.Now(),
	}
	if _, err := io.Copy(io.MultiWriter(out, progress), resp.Body); err != nil {
		out.Close()
		os.Remove(tempPath)
		s.addLog("自动更新", "下载中断: "+err.Error())
		s.emit("自动更新", "error", err.Error())
		return err
	}
	if err := out.Close(); err != nil {
		os.Remove(tempPath)
		s.emit("自动更新", "error", err.Error())
		return err
	}
	s.addLog("自动更新", fmt.Sprintf("下载完成: %.1f MB，用时 %s",
		float64(progress.written)/1048576, time.Since(progress.started).Round(time.Second)))

	batPath := filepath.Join(os.TempDir(), "run_pix2text_installer.bat")
	script := fmt.Sprintf("@echo off\r\ntimeout /t 3 /nobreak > NUL\r\nstart \"\" \"%s\" /S\r\n(goto) 2>nul & del \"%s\"\r\n", tempPath, batPath)
	if err := os.WriteFile(batPath, []byte(script), 0644); err != nil {
		s.emit("自动更新", "error", err.Error())
		return err
	}

	s.addLog("自动更新", "启动安装脚本，3 秒后开始静默安装，本应用即将退出")
	s.emit("自动更新", "running", "下载完成，3 秒后开始安装并自动重启应用...")
	cmd := exec.Command("cmd", "/C", batPath)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
	if err := cmd.Start(); err != nil {
		s.emit("自动更新", "error", err.Error())
		return err
	}

	go func() {
		time.Sleep(500 * time.Millisecond)
		s.Shutdown()
		if app := application.Get(); app != nil {
			app.Quit()
		}
	}()
	return nil
}
