package main

import (
	"embed"
	"log"
	goruntime "runtime"

	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/menu"
	"github.com/wailsapp/wails/v2/pkg/menu/keys"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
	"github.com/wailsapp/wails/v2/pkg/options/linux"

	"lanbridge/internal/tray"
)

//go:embed all:frontend/dist
var assets embed.FS

func buildAppMenu(app *App) *menu.Menu {
	if goruntime.GOOS != "darwin" {
		return nil
	}
	m := menu.NewMenu()
	appSub := m.AddSubmenu("LANBridge")
	appSub.AddText("显示主窗口", nil, func(_ *menu.CallbackData) {
		app.ShowWindow()
	})
	appSub.AddText("隐藏到托盘", keys.CmdOrCtrl("h"), func(_ *menu.CallbackData) {
		app.HideToTray()
	})
	appSub.AddSeparator()
	appSub.AddText("退出 LANBridge", keys.CmdOrCtrl("q"), func(_ *menu.CallbackData) {
		app.RequestQuit()
	})
	m.Append(menu.EditMenu())
	m.Append(menu.WindowMenu())
	return m
}

func main() {
	app := NewApp()

	err := wails.Run(&options.App{
		Title:             "LANBridge",
		Width:             960,
		Height:            640,
		MinWidth:          800,
		MinHeight:         540,
		HideWindowOnClose: false,
		Menu:              buildAppMenu(app),
		AssetServer: &assetserver.Options{
			Assets: assets,
		},
		SingleInstanceLock: &options.SingleInstanceLock{
			UniqueId: "com.lanbridge.gui.singleinstance",
			OnSecondInstanceLaunch: func(_ options.SecondInstanceData) {
				app.ShowWindow()
			},
		},
		OnStartup:     app.startup,
		OnBeforeClose: app.beforeClose,
		OnShutdown:    app.shutdown,
		Bind: []interface{}{
			app,
		},
		DragAndDrop: &options.DragAndDrop{
			EnableFileDrop:     true,
			DisableWebViewDrop: false,
			CSSDropProperty:    "--wails-drop-target",
			CSSDropValue:       "drop",
		},
		Linux: &linux.Options{
			Icon:             tray.PNGIcon(),
			ProgramName:      "LANBridge",
			WebviewGpuPolicy: linux.WebviewGpuPolicyNever,
		},
	})
	if err != nil {
		log.Fatal(err)
	}
}
