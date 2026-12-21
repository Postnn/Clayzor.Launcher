package main

import (
	"bytes"
	_ "embed"
	"image"
	"image/png"
)

// Растровая версия web/mark.svg для системного трея Windows.
//
//go:embed tray.png
var trayPNG []byte

var launcherMark = func() image.Image {
	img, err := png.Decode(bytes.NewReader(trayPNG))
	if err != nil {
		panic(err)
	}
	return img
}()
