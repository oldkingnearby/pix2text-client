package main

import (
	"context"
	"fmt"
	"io"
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
var AppVersion = "0.2.0"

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

	if !info.UpdateAvailable {
		message := fmt.Sprintf("当前已是最新版本 %s", AppVersion)
		if !silent {
			s.emit("自动更新", "ready", message)
		}
		return info, nil
	}

	s.emit("自动更新", "ready", fmt.Sprintf("发现新版本 %s", info.LatestVersion))
	go s.promptUpdate(info.LatestVersion)
	return info, nil
}

func (s *ClientService) promptUpdate(latestVersion string) {
	app := application.Get()
	if app == nil {
		return
	}

	s.showMainWindow()

	dialog := app.Dialog.Question().
		SetTitle("发现新版本").
		SetMessage(fmt.Sprintf("发现新版本 %s（当前 %s），是否立即下载并安装？", latestVersion, AppVersion))

	yesBtn := dialog.AddButton("立即更新")
	noBtn := dialog.AddButton("稍后")
	dialog.SetDefaultButton(yesBtn)
	dialog.SetCancelButton(noBtn)

	var confirmed bool
	yesBtn.OnClick(func() {
		confirmed = true
	})
	dialog.Show()

	if !confirmed {
		return
	}

	if err := s.PerformUpdate(); err != nil {
		s.addLog("自动更新", "更新失败: "+err.Error())
		s.emit("自动更新", "error", err.Error())
		if app := application.Get(); app != nil {
			app.Dialog.Error().
				SetTitle("更新失败").
				SetMessage("更新失败: " + err.Error()).
				Show()
		}
	}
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
		return err
	}
	req.Header.Set("User-Agent", "pix2text-client/"+AppVersion)

	downloadClient := &http.Client{Timeout: 30 * time.Minute}
	resp, err := downloadClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("下载安装包失败: HTTP %d", resp.StatusCode)
	}

	out, err := os.CreateTemp(os.TempDir(), "pix2text-update-*.exe")
	if err != nil {
		return err
	}
	tempPath := out.Name()
	s.addLog("自动更新", "保存到 "+tempPath)
	if _, err := io.Copy(out, resp.Body); err != nil {
		out.Close()
		os.Remove(tempPath)
		return err
	}
	if err := out.Close(); err != nil {
		os.Remove(tempPath)
		return err
	}

	batPath := filepath.Join(os.TempDir(), "run_pix2text_installer.bat")
	script := fmt.Sprintf("@echo off\r\ntimeout /t 3 /nobreak > NUL\r\nstart \"\" \"%s\" /S\r\n(goto) 2>nul & del \"%s\"\r\n", tempPath, batPath)
	if err := os.WriteFile(batPath, []byte(script), 0644); err != nil {
		return err
	}

	s.addLog("自动更新", "启动安装脚本，准备退出应用...")
	cmd := exec.Command("cmd", "/C", batPath)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
	if err := cmd.Start(); err != nil {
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
