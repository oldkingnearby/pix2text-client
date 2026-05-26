package main

import (
	"embed"
	"log"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
)

//go:embed all:frontend/dist
var assets embed.FS

//go:embed build/appicon.png
var appIcon []byte

func init() {
	application.RegisterEvent[OCRResult]("ocr:result")
	application.RegisterEvent[TaskUpdate]("task:update")
	application.RegisterEvent[CommandLog]("log:entry")
	application.RegisterEvent[BatchStatus]("batch:update")
	application.RegisterEvent[UpdateInfo]("update:info")
}

func main() {
	service := NewClientService()

	app := application.New(application.Options{
		Name:        "pix2text-client",
		Description: "Windows client for Pix2Text OCR and PDF to Markdown",
		Services: []application.Service{
			application.NewService(service),
		},
		Assets: application.AssetOptions{
			Handler: application.AssetFileServerFS(assets),
		},
		Mac: application.MacOptions{
			ApplicationShouldTerminateAfterLastWindowClosed: false,
		},
	})
	app.SetIcon(appIcon)

	window := app.Window.NewWithOptions(application.WebviewWindowOptions{
		Name:             "main",
		Title:            "Pix2Text 助手",
		Width:            1120,
		Height:           760,
		MinWidth:         860,
		MinHeight:        560,
		BackgroundColour: application.NewRGB(18, 24, 34),
		URL:              "/",
		Windows: application.WindowsWindow{
			BackdropType: application.Mica,
		},
	})

	logWindow := app.Window.NewWithOptions(application.WebviewWindowOptions{
		Name:             "logs",
		Title:            "Pix2Text 命令日志",
		Width:            920,
		Height:           560,
		MinWidth:         720,
		MinHeight:        420,
		Hidden:           true,
		BackgroundColour: application.NewRGB(18, 24, 34),
		URL:              "/?view=logs",
		Windows: application.WindowsWindow{
			BackdropType: application.Mica,
		},
	})
	logWindow.RegisterHook(events.Common.WindowClosing, func(event *application.WindowEvent) {
		event.Cancel()
		logWindow.Hide()
	})

	batchWindow := app.Window.NewWithOptions(application.WebviewWindowOptions{
		Name:             "batch",
		Title:            "Pix2Text 批量转换",
		Width:            980,
		Height:           640,
		MinWidth:         780,
		MinHeight:        480,
		Hidden:           true,
		BackgroundColour: application.NewRGB(18, 24, 34),
		URL:              "/?view=batch",
		Windows: application.WindowsWindow{
			BackdropType: application.Mica,
		},
	})
	batchWindow.RegisterHook(events.Common.WindowClosing, func(event *application.WindowEvent) {
		event.Cancel()
		batchWindow.Hide()
	})

	menu := application.NewMenu()
	menu.Add("识别剪贴板图片").OnClick(func(*application.Context) {
		go service.RecognizeClipboardImage()
	})
	menu.Add("显示主窗口").OnClick(func(*application.Context) {
		window.Show().Focus()
	})
	menu.Add("打开批量转换").OnClick(func(*application.Context) {
		batchWindow.Show().Focus()
	})
	menu.Add("打开命令日志").OnClick(func(*application.Context) {
		logWindow.Show().Focus()
	})
	menu.Add("检查更新").OnClick(func(*application.Context) {
		window.Show().Focus()
		go service.CheckForUpdate()
	})
	menu.AddSeparator()
	menu.Add("退出").OnClick(func(*application.Context) {
		service.Shutdown()
		application.Get().Quit()
	})

	tray := app.SystemTray.New()
	tray.SetTooltip("Pix2Text 助手")
	tray.SetIcon(appIcon)
	tray.SetMenu(menu)
	tray.AttachWindow(window)

	service.setMainWindow(window)
	service.setLogWindow(logWindow)
	service.setBatchWindow(batchWindow)

	if err := app.Run(); err != nil {
		log.Fatal(err)
	}
}
