package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
)

const (
	AppVersion            = "0.1.0"
	AutoUpdateIPNSPath    = "/ipns/pix2text-client.oldking.club"
	AutoUpdateGateway     = "https://ipfs.io"
	AutoUpdateManifestURL = AutoUpdateGateway + AutoUpdateIPNSPath + "/latest.json"
)

type UpdateInfo struct {
	CurrentVersion  string `json:"currentVersion"`
	LatestVersion   string `json:"latestVersion"`
	IPNSPath        string `json:"ipnsPath"`
	ManifestURL     string `json:"manifestUrl"`
	ReleaseURL      string `json:"releaseUrl"`
	DownloadURL     string `json:"downloadUrl"`
	SHA256          string `json:"sha256"`
	Notes           string `json:"notes"`
	PublishedAt     string `json:"publishedAt"`
	UpdateAvailable bool   `json:"updateAvailable"`
	Error           string `json:"error"`
}

type updateManifest struct {
	Version        string `json:"version"`
	ReleaseURL     string `json:"release_url"`
	ReleaseURLAlt  string `json:"releaseUrl"`
	DownloadURL    string `json:"download_url"`
	DownloadURLAlt string `json:"downloadUrl"`
	SHA256         string `json:"sha256"`
	Notes          string `json:"notes"`
	PublishedAt    string `json:"published_at"`
	PublishedAtAlt string `json:"publishedAt"`
}

func (s *ClientService) CheckForUpdate() (UpdateInfo, error) {
	return s.checkForUpdate(false)
}

func (s *ClientService) OpenUpdateURL(url string) error {
	if strings.TrimSpace(url) == "" {
		url = AutoUpdateManifestURL
	}
	return application.Get().Browser.OpenURL(url)
}

func (s *ClientService) checkForUpdateOnStartup() {
	time.Sleep(1500 * time.Millisecond)
	_, _ = s.checkForUpdate(true)
}

func (s *ClientService) checkForUpdate(quiet bool) (UpdateInfo, error) {
	info := UpdateInfo{
		CurrentVersion: AppVersion,
		IPNSPath:       AutoUpdateIPNSPath,
		ManifestURL:    AutoUpdateManifestURL,
	}

	s.addLog("自动更新", "> GET "+AutoUpdateManifestURL)

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, AutoUpdateManifestURL, nil)
	if err != nil {
		info.Error = err.Error()
		return info, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "pix2text-client/"+AppVersion)

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		info.Error = err.Error()
		s.addLog("自动更新", err.Error())
		if !quiet {
			s.emit("自动更新", "error", err.Error())
		}
		return info, err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		err := fmt.Errorf("更新清单请求失败: HTTP %d", resp.StatusCode)
		info.Error = err.Error()
		s.addLog("自动更新", err.Error())
		if !quiet {
			s.emit("自动更新", "error", err.Error())
		}
		return info, err
	}

	var manifest updateManifest
	if err := json.NewDecoder(resp.Body).Decode(&manifest); err != nil {
		info.Error = err.Error()
		s.addLog("自动更新", "解析更新清单失败: "+err.Error())
		if !quiet {
			s.emit("自动更新", "error", info.Error)
		}
		return info, err
	}

	info.LatestVersion = strings.TrimSpace(manifest.Version)
	info.ReleaseURL = firstNonEmpty(manifest.ReleaseURL, manifest.ReleaseURLAlt)
	info.DownloadURL = firstNonEmpty(manifest.DownloadURL, manifest.DownloadURLAlt)
	info.SHA256 = strings.TrimSpace(manifest.SHA256)
	info.Notes = strings.TrimSpace(manifest.Notes)
	info.PublishedAt = firstNonEmpty(manifest.PublishedAt, manifest.PublishedAtAlt)
	info.UpdateAvailable = versionGreater(info.LatestVersion, AppVersion)

	if info.LatestVersion == "" {
		err := fmt.Errorf("更新清单缺少 version 字段")
		info.Error = err.Error()
		s.addLog("自动更新", err.Error())
		if !quiet {
			s.emit("自动更新", "error", err.Error())
		}
		return info, err
	}

	if info.UpdateAvailable {
		message := fmt.Sprintf("发现新版本 %s，可从 Release 下载更新", info.LatestVersion)
		s.addLog("自动更新", message)
		s.emit("自动更新", "ready", message)
		return info, nil
	}

	message := fmt.Sprintf("当前已是最新版本 %s", AppVersion)
	s.addLog("自动更新", message)
	if !quiet {
		s.emit("自动更新", "ready", message)
	}
	return info, nil
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func versionGreater(candidate, current string) bool {
	candidateParts := parseVersion(candidate)
	currentParts := parseVersion(current)
	for i := 0; i < len(candidateParts) || i < len(currentParts); i++ {
		candidatePart := versionPart(candidateParts, i)
		currentPart := versionPart(currentParts, i)
		if candidatePart > currentPart {
			return true
		}
		if candidatePart < currentPart {
			return false
		}
	}
	return false
}

func parseVersion(version string) []int {
	version = strings.TrimSpace(strings.TrimPrefix(version, "v"))
	if cut := strings.IndexAny(version, "-+"); cut >= 0 {
		version = version[:cut]
	}
	parts := strings.Split(version, ".")
	out := make([]int, 0, len(parts))
	for _, part := range parts {
		value, err := strconv.Atoi(part)
		if err != nil {
			out = append(out, 0)
			continue
		}
		out = append(out, value)
	}
	return out
}

func versionPart(parts []int, index int) int {
	if index >= len(parts) {
		return 0
	}
	return parts[index]
}
