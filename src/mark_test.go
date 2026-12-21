package main

import (
	"net/http/httptest"
	"strings"
	"testing"
)

func TestLauncherMark(t *testing.T) {
	d := dispatcher{host: "localhost"}
	w := httptest.NewRecorder()
	d.handler().ServeHTTP(w, httptest.NewRequest("GET", "http://localhost/mark.svg", nil))
	if w.Code != 200 || !strings.HasPrefix(w.Header().Get("Content-Type"), "image/svg+xml") || !strings.Contains(w.Body.String(), `rx="14"`) {
		t.Fatal("не получен векторный значок панели")
	}
	_, _, _, corner := launcherMark.At(0, 0).RGBA()
	if corner != 0 || launcherMark.Bounds().Dx() != 32 || launcherMark.Bounds().Dy() != 32 {
		t.Fatal("ожидался значок 32×32 с прозрачными углами")
	}
	r, g, b, a := launcherMark.At(2, 16).RGBA()
	if a == 0 || b <= r || b <= g {
		t.Fatal("ожидался фиолетовый фон значка")
	}
	h := makeIcon()
	if h == 0 {
		t.Fatal("не удалось создать значок Windows")
	}
	ucall("DestroyIcon", h)
}
