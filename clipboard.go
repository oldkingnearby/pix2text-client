package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func appDataDir() string {
	local := os.Getenv("LOCALAPPDATA")
	if local == "" {
		home, _ := os.UserHomeDir()
		local = filepath.Join(home, "AppData", "Local")
	}
	dir := filepath.Join(local, "Pix2TextClient")
	_ = os.MkdirAll(dir, 0755)
	return dir
}

func ClipboardContainsImage() (bool, error) {
	script := `Add-Type -AssemblyName System.Windows.Forms; if ([Windows.Forms.Clipboard]::ContainsImage()) { 'true' } else { 'false' }`
	out, err := powershellSTA(script)
	if err != nil {
		return false, err
	}
	return strings.Contains(strings.ToLower(out), "true"), nil
}

func SaveClipboardImageToTemp() (string, error) {
	dir := filepath.Join(appDataDir(), "clipboard")
	if err := os.MkdirAll(dir, 0755); err != nil {
		return "", err
	}
	outPath := filepath.Join(dir, fmt.Sprintf("clipboard_%d.png", time.Now().UnixNano()))
	escaped := strings.ReplaceAll(outPath, "'", "''")
	script := fmt.Sprintf(`
$ErrorActionPreference = 'Stop'
Add-Type -AssemblyName System.Windows.Forms
Add-Type -AssemblyName System.Drawing
if (-not [Windows.Forms.Clipboard]::ContainsImage()) {
  throw 'Clipboard does not contain an image.'
}
$img = [Windows.Forms.Clipboard]::GetImage()
$img.Save('%s', [Drawing.Imaging.ImageFormat]::Png)
$img.Dispose()
`, escaped)
	if out, err := powershellSTA(script); err != nil {
		return "", fmt.Errorf("%w\n%s", err, out)
	}
	return outPath, nil
}

func powershellSTA(script string) (string, error) {
	cmd := hiddenCommand("powershell.exe", "-NoProfile", "-STA", "-ExecutionPolicy", "Bypass", "-Command", script)
	out, err := cmd.CombinedOutput()
	return string(out), err
}
