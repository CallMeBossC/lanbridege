package tray

import (
	"bytes"
	"encoding/binary"
	"image"
	_ "image/png"
	"testing"
)

func TestEmbeddedIcons(t *testing.T) {
	pngData := PNGIcon()
	if len(pngData) == 0 {
		t.Fatal("PNGIcon() returned empty data")
	}
	img, format, err := image.Decode(bytes.NewReader(pngData))
	if err != nil {
		t.Fatalf("failed to decode PNGIcon: %v", err)
	}
	if format != "png" || img.Bounds().Dx() < 16 || img.Bounds().Dy() < 16 {
		t.Fatalf("unexpected PNGIcon format=%q bounds=%v", format, img.Bounds())
	}

	tplData := TemplatePNGIcon()
	if len(tplData) == 0 {
		t.Fatal("TemplatePNGIcon() returned empty data")
	}
	tplImg, tplFmt, err := image.Decode(bytes.NewReader(tplData))
	if err != nil {
		t.Fatalf("failed to decode TemplatePNGIcon: %v", err)
	}
	if tplFmt != "png" || tplImg.Bounds().Dx() < 16 || tplImg.Bounds().Dy() < 16 {
		t.Fatalf("unexpected TemplatePNGIcon format=%q bounds=%v", tplFmt, tplImg.Bounds())
	}

	icoData := ICOIcon()
	if len(icoData) < 6 {
		t.Fatalf("ICOIcon() too short: %d bytes", len(icoData))
	}
	if icoData[0] != 0 || icoData[1] != 0 || icoData[2] != 1 || icoData[3] != 0 {
		t.Fatalf("invalid ICO magic header: %x", icoData[:4])
	}
	count := binary.LittleEndian.Uint16(icoData[4:6])
	if count == 0 {
		t.Fatal("ICOIcon() contains zero images")
	}
}
