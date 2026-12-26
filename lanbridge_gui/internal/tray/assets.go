package tray

import _ "embed"

//go:embed assets/tray_icon.png
var pngIcon []byte

//go:embed assets/tray_icon_template.png
var templatePNGIcon []byte

//go:embed assets/tray_icon.ico
var icoIcon []byte

// PNGIcon returns the color PNG tray icon (used on Linux and as window icon).
func PNGIcon() []byte {
	return pngIcon
}

// TemplatePNGIcon returns the monochrome template PNG icon (used on macOS status bar).
func TemplatePNGIcon() []byte {
	return templatePNGIcon
}

// ICOIcon returns the multi-size Windows ICO tray icon.
func ICOIcon() []byte {
	return icoIcon
}
