package tray

// Callbacks holds handlers invoked when the user interacts with the system tray.
type Callbacks struct {
	OnShowWindow       func()
	OnHideWindow       func()
	OnOpenSaveDir      func()
	OnRefreshNetwork   func()
	OnToggleAutoAccept func(enabled bool)
	OnQuit             func()
}

const (
	actionShow             = 1
	actionHide             = 2
	actionOpenSaveDir      = 3
	actionRefresh          = 4
	actionToggleAutoAccept = 5
	actionQuit             = 6
)

func safeGo(fn func()) {
	if fn == nil {
		return
	}
	go fn()
}
